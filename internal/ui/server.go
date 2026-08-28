// Package ui — окно чата. HTTP-сервер намеренно слушает только 127.0.0.1:
// снаружи доступен лишь peer-API с подписью, а страница управления узлом
// не должна быть открыта всей локальной сети.
package ui

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lanchat/internal/app"
	"lanchat/internal/hub"
	"lanchat/internal/platform"
)

//go:embed web/index.html
var indexHTML []byte

type Server struct {
	a    *app.App
	port int
}

// RequestOpen просит УЖЕ РАБОТАЮЩИЙ узел показать окно чата.
//
// Решение принимает он, а не новый процесс: только он знает, открыто ли
// окно (по числу подписчиков на поток событий). Иначе каждый щелчок по
// ярлыку плодил бы ещё одну копию окна.
func RequestOpen(port int) (bool, error) {
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Post(fmt.Sprintf("http://127.0.0.1:%d/api/open", port),
		"application/json", strings.NewReader("{}"))
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	var body struct {
		Opened bool `json:"opened"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return false, err
	}
	return body.Opened, nil
}

// Start занимает порт на localhost и отдаёт реально занятый номер.
func Start(a *app.App) (int, error) {
	s := &Server{a: a}
	base := a.Cfg.Get().UIPort

	var ln net.Listener
	var err error
	port := 0
	for i := 0; i < 20; i++ {
		port = base + i
		ln, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			break
		}
	}
	if ln == nil {
		return 0, fmt.Errorf("не удалось занять локальный порт: %w", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/ping", s.handlePing)
	mux.HandleFunc("/api/state", s.handleState)
	mux.HandleFunc("/api/events", s.handleEvents)
	mux.HandleFunc("/api/send", s.handleSend)
	mux.HandleFunc("/api/send-clip", s.handleSendClip)
	mux.HandleFunc("/api/send-file", s.handleSendFile)
	mux.HandleFunc("/api/copy", s.handleCopy)
	mux.HandleFunc("/api/settings", s.handleSettings)
	mux.HandleFunc("/api/reveal", s.handleReveal)
	mux.HandleFunc("/api/file", s.handleFile)
	mux.HandleFunc("/api/open-downloads", s.handleOpenDownloads)
	mux.HandleFunc("/api/clear", s.handleClear)
	mux.HandleFunc("/api/autostart", s.handleAutostart)
	mux.HandleFunc("/api/quit", s.handleQuit)
	mux.HandleFunc("/api/open", s.handleOpen)

	s.port = port
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln)
	return port, nil
}

// Probe проверяет, не занят ли порт уже нашим же экземпляром.
// Второй запуск тогда не поднимает узел, а просто открывает окно.
func Probe(port int) bool {
	c := &http.Client{Timeout: 700 * time.Millisecond}
	resp, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/api/ping", port))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var body struct {
		App string `json:"app"`
	}
	if json.NewDecoder(resp.Body).Decode(&body) != nil {
		return false
	}
	return body.App == "lanchat"
}

// ---------- ответы ----------

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(indexHTML)
}

func (s *Server) handlePing(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"app": "lanchat",
		"id":  s.a.Cfg.Get().ID,
	})
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"state":     s.a.State(),
		"history":   s.a.Hub.History(),
		"autostart": platform.AutostartEnabled(),
	})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "поток не поддерживается")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ch, cancel := s.a.Hub.Subscribe()
	defer cancel()

	send := func(e hub.Event) bool {
		data, err := json.Marshal(e)
		if err != nil {
			return true
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	send(hub.Event{Type: "peers", Peers: s.a.Hub.Peers()})

	keepalive := time.NewTicker(20 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case e, ok := <-ch:
			if !ok || !send(e) {
				return
			}
		case <-keepalive.C:
			// Комментарий SSE: держит соединение живым через прокси и NAT.
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) handleSend(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text string `json:"text"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&body) != nil || body.Text == "" {
		writeErr(w, http.StatusBadRequest, "пустое сообщение")
		return
	}
	_, delivered := s.a.SendText(body.Text, false)
	writeJSON(w, http.StatusOK, map[string]any{"delivered": delivered})
}

func (s *Server) handleSendClip(w http.ResponseWriter, r *http.Request) {
	_, delivered, err := s.a.SendClipboard()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"delivered": delivered})
}

func (s *Server) handleSendFile(w http.ResponseWriter, r *http.Request) {
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "ожидается загрузка файла")
		return
	}
	sent := 0
	delivered := 0
	for {
		part, err := mr.NextPart()
		if err != nil {
			break
		}
		if part.FormName() != "file" || part.FileName() == "" {
			part.Close()
			continue
		}
		// Поток идёт напрямую во временный файл: тащить гигабайт в память
		// незачем, а размер узнаём по факту записи.
		_, n, err := s.a.SendFile(part.FileName(), 0, part)
		part.Close()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		sent++
		delivered = n
	}
	if sent == 0 {
		writeErr(w, http.StatusBadRequest, "файл не найден в запросе")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": sent, "delivered": delivered})
}

func (s *Server) handleCopy(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID string `json:"id"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		writeErr(w, http.StatusBadRequest, "нет id")
		return
	}
	if err := s.a.ApplyMessage(body.ID); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name        string `json:"name"`
		Secret      string `json:"secret"`
		DownloadDir string `json:"download_dir"`
		AutoSync    bool   `json:"auto_sync"`
		Beep        bool   `json:"beep"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		writeErr(w, http.StatusBadRequest, "битые настройки")
		return
	}
	s.a.Cfg.Update(body.Name, body.Secret, body.DownloadDir, body.AutoSync, body.Beep)
	s.a.Hub.Broadcast(hub.Event{Type: "state", State: s.a.State()})
	writeJSON(w, http.StatusOK, map[string]any{"state": s.a.State()})
}

func (s *Server) handleReveal(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID string `json:"id"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		writeErr(w, http.StatusBadRequest, "нет id")
		return
	}
	m, ok := s.a.Hub.Find(body.ID)
	if !ok || m.Path == "" {
		writeErr(w, http.StatusBadRequest, "у этого сообщения нет локального файла")
		return
	}
	platform.Reveal(m.Path)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleFile отдаёт принятый файл окну чата — нужен, чтобы показать
// превью скриншота, а не строчку «файл принят».
//
// Путь берётся ИЗ ЛЕНТЫ по id сообщения, а не из запроса: иначе это был бы
// обычный обход файловой системы через параметр.
func (s *Server) handleFile(w http.ResponseWriter, r *http.Request) {
	m, ok := s.a.Hub.Find(r.URL.Query().Get("id"))
	if !ok || m.Kind != "file" || m.Path == "" {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(m.Path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, filepath.Base(m.Path), st.ModTime(), f)
}

func (s *Server) handleOpenDownloads(w http.ResponseWriter, r *http.Request) {
	platform.OpenFolder(s.a.Cfg.DownloadDirValue())
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleClear(w http.ResponseWriter, r *http.Request) {
	s.a.Hub.Clear()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleOpen показывает окно чата, если его ещё нет.
//
// Открытое окно держит поток событий, поэтому его наличие видно по числу
// подписчиков. Второе окно не открывается: пользователь щёлкнул по ярлыку,
// чтобы попасть в чат, а не чтобы получить копию.
//
// Исключение — окно, единственное по построению (клиент на GTK под Linux):
// повторный запуск там не создаёт копию, а поднимает открытое. Пропуская
// проверку, мы чиним щелчок по ярлыку, когда окно просто оказалось за
// другими окнами; без такого окна это привело бы ко второй копии, поэтому
// решает платформа, а не эта функция.
func (s *Server) handleOpen(w http.ResponseWriter, r *http.Request) {
	if n := s.a.Hub.Subscribers(); n > 0 && !platform.ReopenIsSafe() {
		writeJSON(w, http.StatusOK, map[string]any{
			"opened": false,
			"reason": fmt.Sprintf("окно уже открыто (%d)", n),
		})
		return
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/", s.port)
	if err := platform.OpenChat(url); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"opened": true})
}

// handleQuit завершает узел штатно.
//
// Слушаем только 127.0.0.1, так что остановить узел из сети нельзя. Нужен
// двум сторонам: под Linux трея нет и «Выход» в окне — единственный способ
// остановить узел, не вспоминая имя systemd-юнита; установщику под Windows —
// чтобы не снимать процесс принудительно и не оставлять иконку-призрака.
func (s *Server) handleQuit(w http.ResponseWriter, r *http.Request) {
	if !s.a.RequestQuit() {
		writeErr(w, http.StatusInternalServerError, "завершение недоступно")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAutostart(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{"on": platform.AutostartEnabled()})
		return
	}
	var body struct {
		On bool `json:"on"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		writeErr(w, http.StatusBadRequest, "нет значения")
		return
	}
	if err := platform.SetAutostart(body.On); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"on": platform.AutostartEnabled()})
}
