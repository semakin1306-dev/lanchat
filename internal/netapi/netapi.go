// Package netapi — обмен между узлами: HTTP-сервер на LAN-интерфейсе и
// клиент к соседям.
//
// Код сети (secret) по проводу не ходит. В каждом запросе — заголовок
// "<unix-ts>.<hex hmac_sha256(secret, ts)>"; чужой узел без того же кода
// подпись не соберёт, а окно приёма в 2 минуты обрубает переигрывание.
package netapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"lanchat/internal/config"
	"lanchat/internal/hub"
)

const (
	authHeaderName = "X-LanChat-Auth"
	metaHeaderName = "X-LanChat-Meta"
	authWindow     = 2 * time.Minute
)

// Fingerprint — публичный отпечаток кода сети. Ходит в UDP-анонсах, чтобы
// узлы с разными кодами даже не пытались друг с другом разговаривать.
func Fingerprint(secret string) string {
	sum := sha256.Sum256([]byte("lanchat-net|" + secret))
	return hex.EncodeToString(sum[:8])
}

func sign(secret, payload string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

func authValue(secret string) string {
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	return ts + "." + sign(secret, ts)
}

func authOK(secret, header string) bool {
	ts, mac, found := strings.Cut(header, ".")
	if !found {
		return false
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return false
	}
	if d := time.Since(time.Unix(sec, 0)); d > authWindow || d < -authWindow {
		return false
	}
	return hmac.Equal([]byte(mac), []byte(sign(secret, ts)))
}

// ---------- клиент ----------

type Client struct {
	cfg *config.Config
	hc  *http.Client
}

func NewClient(cfg *config.Config) *Client {
	return &Client{
		cfg: cfg,
		// Долгий таймаут — большой файл по Wi-Fi едет минутами.
		hc: &http.Client{Timeout: 30 * time.Minute},
	}
}

func (c *Client) do(req *http.Request) error {
	req.Header.Set(authHeaderName, authValue(c.cfg.SecretValue()))
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("узел ответил %s", resp.Status)
	}
	return nil
}

func (c *Client) SendMsg(addr string, m hub.Msg) error {
	m.Path = "" // локальный путь соседу бесполезен
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+"/peer/msg", strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.do(req)
}

func (c *Client) SendFile(addr string, m hub.Msg, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	meta := m
	meta.Path = ""
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return err
	}

	req, err := http.NewRequest(http.MethodPost, "http://"+addr+"/peer/file", f)
	if err != nil {
		return err
	}
	req.ContentLength = m.FileSize
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set(metaHeaderName, base64.StdEncoding.EncodeToString(metaJSON))
	return c.do(req)
}

// Broadcast рассылает сообщение всем узлам параллельно и возвращает число
// доставок. Недоступный сосед не должен задерживать остальных.
func (c *Client) Broadcast(peers []hub.Peer, m hub.Msg, filePath string) int {
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for _, p := range peers {
		if !p.Online || p.Addr == "" {
			continue
		}
		wg.Add(1)
		go func(addr string) {
			defer wg.Done()
			var err error
			if m.Kind == "file" {
				err = c.SendFile(addr, m, filePath)
			} else {
				err = c.SendMsg(addr, m)
			}
			if err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}(p.Addr)
	}
	wg.Wait()
	return ok
}

// ---------- сервер ----------

type Server struct {
	cfg *config.Config
	h   *hub.Hub
	// OnIncoming зовётся после того, как сообщение легло в ленту, — там
	// решается, трогать ли системный буфер.
	OnIncoming func(hub.Msg)
}

func NewServer(cfg *config.Config, h *hub.Hub, onIncoming func(hub.Msg)) *Server {
	return &Server{cfg: cfg, h: h, OnIncoming: onIncoming}
}

// Listen поднимает peer-API на всех интерфейсах. Возвращает реальный порт:
// если желаемый занят, берётся следующий свободный.
func (s *Server) Listen() (int, error) {
	base := s.cfg.Get().PeerPort
	var ln net.Listener
	var err error
	port := 0
	for i := 0; i < 20; i++ {
		port = base + i
		ln, err = net.Listen("tcp", fmt.Sprintf(":%d", port))
		if err == nil {
			break
		}
	}
	if ln == nil {
		return 0, fmt.Errorf("не удалось занять порт для обмена: %w", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/peer/ping", s.guard(s.handlePing))
	mux.HandleFunc("/peer/msg", s.guard(s.handleMsg))
	mux.HandleFunc("/peer/file", s.guard(s.handleFile))

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln)
	return port, nil
}

func (s *Server) guard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !authOK(s.cfg.SecretValue(), r.Header.Get(authHeaderName)) {
			http.Error(w, "неверный код сети", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func (s *Server) handlePing(w http.ResponseWriter, r *http.Request) {
	c := s.cfg.Get()
	json.NewEncoder(w).Encode(map[string]string{"id": c.ID, "name": c.Name})
}

func (s *Server) handleMsg(w http.ResponseWriter, r *http.Request) {
	var m hub.Msg
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(&m); err != nil {
		http.Error(w, "битое сообщение", http.StatusBadRequest)
		return
	}
	if m.ID == "" || m.Kind == "" {
		http.Error(w, "нет id или kind", http.StatusBadRequest)
		return
	}
	m.Path = ""
	if s.h.Add(m) && s.OnIncoming != nil {
		s.OnIncoming(m)
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleFile(w http.ResponseWriter, r *http.Request) {
	raw, err := base64.StdEncoding.DecodeString(r.Header.Get(metaHeaderName))
	if err != nil {
		http.Error(w, "нет описания файла", http.StatusBadRequest)
		return
	}
	var m hub.Msg
	if err := json.Unmarshal(raw, &m); err != nil || m.ID == "" {
		http.Error(w, "битое описание файла", http.StatusBadRequest)
		return
	}

	dir := s.cfg.DownloadDirValue()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		http.Error(w, "нет каталога для приёма", http.StatusInternalServerError)
		return
	}
	path := uniquePath(dir, SafeName(m.FileName))
	// В ленту пишем ИМЯ С ДИСКА, а не присланное. Иначе в окне значилось бы
	// «..\..\..\захвачено.txt», хотя на диске лежит «захвачено.txt», —
	// и «открыть папку» вело бы искать несуществующее имя.
	m.FileName = filepath.Base(path)
	m.Kind, m.Pending = "file", true
	if r.ContentLength > 0 {
		m.FileSize = r.ContentLength
	}

	// Сообщение показываем ДО начала приёма: иначе десять мегабайт по Wi-Fi
	// идут около минуты, и в окне получателя всё это время пусто.
	fresh := s.h.Add(m)

	f, err := os.Create(path)
	if err != nil {
		s.markFailed(fresh, m)
		http.Error(w, "не удалось создать файл", http.StatusInternalServerError)
		return
	}

	src := &progressReader{r: r.Body, report: func(n int64) {
		p := m
		p.Received = n
		s.h.Update(p)
	}}
	n, err := io.Copy(f, src)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		os.Remove(path) // недокачанный файл в Downloads хуже, чем его отсутствие
		s.markFailed(fresh, m)
		http.Error(w, "обрыв при приёме файла", http.StatusInternalServerError)
		return
	}

	m.FileSize, m.Path = n, path
	m.Pending, m.Received = false, n
	s.h.Update(m)
	if fresh && s.OnIncoming != nil {
		s.OnIncoming(m)
	}
	w.WriteHeader(http.StatusOK)
}

// markFailed превращает «принимается» в «обрыв»: висящий вечно индикатор
// хуже честного сообщения о неудаче.
func (s *Server) markFailed(fresh bool, m hub.Msg) {
	if !fresh {
		return
	}
	m.Pending, m.Failed = false, true
	s.h.Update(m)
}

// progressReader сообщает о ходе приёма, но не чаще раза в 600 мс: цель —
// живой индикатор, а не поток событий на каждый пакет.
type progressReader struct {
	r      io.Reader
	n      int64
	last   time.Time
	report func(int64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.n += int64(n)
	if p.report != nil && time.Since(p.last) > 600*time.Millisecond {
		p.last = time.Now()
		p.report(p.n)
	}
	return n, err
}

// SafeName оставляет от присланного имени только базовую часть без путей —
// сосед не должен уметь писать за пределы каталога приёма.
func SafeName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = filepath.Base(name)
	name = strings.TrimSpace(name)
	name = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"|?*`, r) || r < 32 {
			return '_'
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." {
		name = "file"
	}
	if len(name) > 180 {
		name = name[:180]
	}
	return name
}

func uniquePath(dir, name string) string {
	path := filepath.Join(dir, name)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return path
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; i < 1000; i++ {
		p := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
			return p
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s-%d%s", stem, time.Now().UnixNano(), ext))
}
