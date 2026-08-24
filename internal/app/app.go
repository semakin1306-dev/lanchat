// Package app связывает буфер обмена, сеть и ленту сообщений.
// Здесь же живёт единственное правило автосинка: молча перезаписывать
// системный буфер имеет право только сообщение, которое само из буфера
// и родилось (Auto=true). Набранное руками в чате буфер не трогает.
package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"os"
	"sync"
	"time"
	"unicode/utf8"

	"lanchat/internal/clip"
	"lanchat/internal/config"
	"lanchat/internal/discovery"
	"lanchat/internal/hub"
	"lanchat/internal/netapi"
)

// clipPollInterval: на Windows тик почти бесплатный (сверяется счётчик
// изменений), на Linux каждый тик — это запуск wl-paste/xclip. 800 мс —
// компромисс между «не отстаёт от Ctrl+C» и «не плодит процессы».
const clipPollInterval = 800 * time.Millisecond

type App struct {
	Cfg    *config.Config
	Hub    *hub.Hub
	Client *netapi.Client

	PeerPort int
	UIPort   int

	// QuitFunc завершает программу штатно. Ставится из main: пакет app не
	// может импортировать tray, потому что tray импортирует app.
	QuitFunc func()

	ctx    context.Context
	cancel context.CancelFunc

	mu sync.Mutex
	// lastApplied — нормализованный текст, который мы сами только что
	// положили в буфер. Без этой отметки прилетевший от соседа текст тут же
	// уехал бы обратно. Хранится именно нормализованным: wl-paste срезает
	// хвостовой перевод строки, а буфер Windows его сохраняет — сравнение
	// «как есть» считало один и тот же текст разным и зацикливалось.
	lastApplied string
	// autoSends — отметки времени последних авто-отправок. Предохранитель:
	// если петля всё же возникнет, она упрётся в лимит, а не зальёт сеть.
	autoSends []time.Time
	// lastImage* защищают от двойной отправки одной картинки: наблюдатель
	// замечает её в буфере сам, а пользователь в ту же секунду может нажать
	// «Отправить буфер» — до этой отметки сосед получал два одинаковых файла.
	lastImageKey string
	lastImageAt  time.Time
}

const (
	autoSendLimit  = 12
	autoSendWindow = 15 * time.Second
	// imageDedupWindow — в пределах этого окна одна и та же картинка
	// повторно не отправляется.
	imageDedupWindow = 20 * time.Second
)

func New() (*App, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, fmt.Errorf("не удалось прочитать настройки: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	a := &App{
		Cfg:    cfg,
		Hub:    hub.New(cfg.Get().ID, config.Dir()),
		Client: netapi.NewClient(cfg),
		ctx:    ctx,
		cancel: cancel,
	}
	return a, nil
}

// Start поднимает сетевую часть и слежение за буфером.
func (a *App) Start() error {
	srv := netapi.NewServer(a.Cfg, a.Hub, a.onIncoming)
	port, err := srv.Listen()
	if err != nil {
		return err
	}
	a.PeerPort = port

	// LANCHAT_NO_DISCOVERY изолирует узел от локальной сети. Нужно для
	// прогона тестов: без него сквозной тест находит настоящих соседей и
	// рассылает им тестовые сообщения — ровно это и случилось 2026-08-24,
	// когда на реальный ноутбук уехали «маркер-до-мусора» и тестовый снимок.
	if os.Getenv("LANCHAT_NO_DISCOVERY") != "" {
		log.Print("поиск соседей выключен переменной LANCHAT_NO_DISCOVERY")
	} else {
		discovery.Run(a.Cfg, a.Hub, port)
	}

	log.Print(clip.Describe())
	// Наблюдатель спрашивает про автосинк на каждом сигнале: пока он
	// выключен, буфер не трогается вовсе. Под Wayland это единственный
	// способ полностью прекратить обращения к композитору.
	go clip.Watch(a.ctx, clipPollInterval, a.Cfg.AutoSyncValue, a.onClipboardChanged)
	go a.reportClipboardActivity()
	return nil
}

// reportClipboardActivity пишет в журнал, сколько раз запускались внешние
// утилиты буфера.
//
// Это не отладочный шум, а измерение той самой величины, которая трижды
// ломала работу в GNOME. Ожидаемое поведение: при простое строки НЕТ
// вовсе — значит по таймеру никто буфер не трогает. Строка с большим
// числом при простое означает, что подписка отвалилась и включился опрос.
func (a *App) reportClipboardActivity() {
	const every = 5 * time.Minute
	t := time.NewTicker(every)
	defer t.Stop()

	last := clip.ToolInvocations()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-t.C:
		}
		n := clip.ToolInvocations()
		if n != last {
			log.Printf("буфер обмена: %d обращений к внешним утилитам за %s",
				n-last, every)
		}
		last = n
	}
}

func (a *App) Stop() { a.cancel() }

// RequestQuit завершает программу штатно, дав трею убрать свою иконку.
// Возвращает false, если завершение запросить нечем.
func (a *App) RequestQuit() bool {
	if a.QuitFunc == nil {
		return false
	}
	log.Print("получен запрос на выход")
	// В отдельной горутине: вызов приходит из HTTP-обработчика, и тому надо
	// успеть ответить до того, как процесс закончится.
	go a.QuitFunc()
	return true
}

// ---------- исходящее ----------

func newID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic("lanchat: нет источника случайности: " + err.Error())
	}
	return hex.EncodeToString(b)
}

func (a *App) newMsg(kind string) hub.Msg {
	c := a.Cfg.Get()
	return hub.Msg{
		ID: newID(), FromID: c.ID, From: c.Name,
		Kind: kind, TS: time.Now().UnixMilli(),
	}
}

// SendText кладёт текст в ленту и рассылает соседям.
// auto=true помечает сообщение как «это буфер», а не «это реплика в чате».
// Возвращает число узлов, до которых доставили.
func (a *App) SendText(text string, auto bool) (hub.Msg, int) {
	m := a.newMsg("text")
	m.Text, m.Auto = text, auto
	a.Hub.Add(m)
	return m, a.Client.Broadcast(a.Hub.Peers(), m, "")
}

// SendClipboard берёт то, что сейчас в буфере, и отправляет вручную —
// это работает независимо от того, включён автосинк или нет.
// Картинка уезжает файлом, текст — сообщением.
func (a *App) SendClipboard() (hub.Msg, int, error) {
	if clip.HasText() {
		text, err := clip.Read()
		if err != nil {
			return hub.Msg{}, 0, err
		}
		if text == "" {
			return hub.Msg{}, 0, fmt.Errorf("в буфере обмена нет текста")
		}
		if !plausibleText(text) {
			return hub.Msg{}, 0, fmt.Errorf("в буфере не текст, а двоичные данные")
		}
		m, n := a.SendText(text, true)
		return m, n, nil
	}

	data, ext, err := clip.ReadImage()
	if err != nil {
		return hub.Msg{}, 0, err
	}
	if len(data) == 0 {
		return hub.Msg{}, 0, fmt.Errorf("в буфере обмена нет ни текста, ни картинки")
	}
	if !a.claimImage(data) {
		return hub.Msg{}, 0, fmt.Errorf("эта картинка уже отправлена — автосинк успел раньше")
	}
	if ext == "" {
		ext = ".png"
	}
	name := "снимок-" + time.Now().Format("20060102-150405") + ext
	return a.SendFile(name, int64(len(data)), bytes.NewReader(data))
}

// SendFile принимает поток (drag-n-drop из окна чата), складывает его во
// временный файл и раздаёт узлам. Временная копия удаляется всегда —
// у отправителя оригинал уже есть.
func (a *App) SendFile(name string, size int64, src io.Reader) (hub.Msg, int, error) {
	tmp, err := os.CreateTemp("", "lanchat-*")
	if err != nil {
		return hub.Msg{}, 0, err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	n, err := io.Copy(tmp, src)
	closeErr := tmp.Close()
	if err != nil {
		return hub.Msg{}, 0, err
	}
	if closeErr != nil {
		return hub.Msg{}, 0, closeErr
	}

	m := a.newMsg("file")
	m.FileName, m.FileSize = netapi.SafeName(name), n
	a.Hub.Add(m)

	delivered := a.Client.Broadcast(a.Hub.Peers(), m, tmpPath)
	return m, delivered, nil
}

// ---------- входящее ----------

func (a *App) onIncoming(m hub.Msg) {
	if a.Cfg.BeepValue() {
		clip.Beep()
	}
	// Правило автосинка: только текст, только помеченный как буферный,
	// только если тумблер включён.
	if m.Kind != "text" || !m.Auto || !a.Cfg.AutoSyncValue() {
		return
	}
	// Тот же фильтр, что и на отправке. Свой узел двоичное уже не пошлёт, но
	// сосед может быть старой версии — и тогда мусор в буфере запустил бы
	// петлю с этой стороны. Сообщение при этом остаётся в ленте: пусть будет
	// видно, что прилетело.
	if !plausibleText(m.Text) {
		log.Printf("входящее сообщение не похоже на текст (%d байт), в буфер не кладу", len(m.Text))
		return
	}
	a.applyToClipboard(m.Text)
}

// applyToClipboard кладёт текст в системный буфер.
//
// Отметка lastApplied ставится СИНХРОННО (иначе наблюдатель успеет счесть
// нашу же запись новым копированием), а сама запись уходит в горутину:
// системный буфер — разделяемый ресурс, его может держать другое
// приложение, и HTTP-обработчику приёма нечего этого ждать. Раньше
// /peer/msg из-за этого отваливался по таймауту.
func (a *App) applyToClipboard(text string) {
	a.mu.Lock()
	a.lastApplied = clip.CompareKey(text)
	a.mu.Unlock()

	go func() {
		start := time.Now()
		err := clip.Write(text)
		if d := time.Since(start); d > 300*time.Millisecond {
			log.Printf("буфер обмена: запись заняла %s — буфер держит другое приложение", d)
		}
		if err != nil {
			log.Printf("буфер обмена: не удалось записать: %v", err)
		}
	}()
}

// ApplyMessage кладёт текст выбранного сообщения в буфер (клик в окне чата).
func (a *App) ApplyMessage(id string) error {
	m, ok := a.Hub.Find(id)
	if !ok {
		return fmt.Errorf("сообщение не найдено")
	}
	if m.Kind != "text" {
		return fmt.Errorf("это файл, а не текст")
	}
	a.applyToClipboard(m.Text)
	return nil
}

func (a *App) onClipboardChanged(item clip.Item) {
	if !a.Cfg.AutoSyncValue() {
		return
	}
	switch item.Kind {
	case clip.KindText:
		a.onClipboardText(item.Text)
	case clip.KindImage:
		a.onClipboardImage(item)
	}
}

func (a *App) onClipboardText(text string) {
	a.mu.Lock()
	applied := a.lastApplied
	a.mu.Unlock()

	if clip.CompareKey(text) == applied {
		return // это наша же запись, вернувшаяся через наблюдателя
	}
	if len(text) > a.Cfg.Get().MaxClipBytes {
		log.Printf("буфер обмена: %d байт — больше лимита, не отправляю", len(text))
		return
	}
	// Последний рубеж: если в «текст» всё-таки просочились двоичные данные,
	// отправлять их нельзя. На другой стороне они мутируют при записи в
	// буфер, вернутся уже другими и породят бесконечную петлю.
	if !plausibleText(text) {
		log.Printf("буфер обмена: содержимое не похоже на текст (%d байт), пропускаю", len(text))
		return
	}
	if !a.allowAutoSend() {
		log.Printf("буфер обмена: больше %d авто-отправок за %s — пауза, "+
			"чтобы не разгонять петлю", autoSendLimit, autoSendWindow)
		return
	}
	a.SendText(text, true)
}

// onClipboardImage отправляет скриншот файлом, а не текстом.
//
// Обратная запись картинки в буфер соседа сознательно не делается: это
// разный код на Wayland, X11 и Windows, а результат тот же — файл, который
// открывается двойным кликом. Зато иероглифов больше не будет.
func (a *App) onClipboardImage(item clip.Item) {
	if !a.allowAutoSend() || !a.claimImage(item.Image) {
		return
	}
	ext := item.Ext
	if ext == "" {
		ext = ".png"
	}
	name := "снимок-" + time.Now().Format("20060102-150405") + ext
	if _, n, err := a.SendFile(name, int64(len(item.Image)), bytes.NewReader(item.Image)); err != nil {
		log.Printf("картинка из буфера: %v", err)
	} else {
		log.Printf("картинка из буфера отправлена как %s на %d узл(ов)", name, n)
	}
}

// plausibleText отсекает двоичные данные, притворяющиеся строкой.
func plausibleText(s string) bool {
	if s == "" || !utf8.ValidString(s) {
		return false
	}
	runes := 0
	ctrl := 0
	for _, r := range s {
		runes++
		switch r {
		case '\n', '\r', '\t':
		default:
			if r < 0x20 || r == 0xFFFD {
				ctrl++
			}
		}
	}
	// Больше 5% управляющих символов или символов замены — это не текст,
	// который человек копировал, чтобы вставить.
	return ctrl*20 <= runes
}

// claimImage возвращает true, если эту картинку ещё не отправляли только
// что. Ключ — хеш содержимого, а не имя: имя генерится из времени и у двух
// отправок одной картинки будет разным.
func (a *App) claimImage(data []byte) bool {
	sum := sha256.Sum256(data)
	key := hex.EncodeToString(sum[:8])

	a.mu.Lock()
	defer a.mu.Unlock()
	if key == a.lastImageKey && time.Since(a.lastImageAt) < imageDedupWindow {
		return false
	}
	a.lastImageKey, a.lastImageAt = key, time.Now()
	return true
}

func (a *App) allowAutoSend() bool {
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()

	kept := a.autoSends[:0]
	for _, t := range a.autoSends {
		if now.Sub(t) < autoSendWindow {
			kept = append(kept, t)
		}
	}
	a.autoSends = kept
	if len(a.autoSends) >= autoSendLimit {
		return false
	}
	a.autoSends = append(a.autoSends, now)
	return true
}

// ---------- состояние для UI и трея ----------

func (a *App) SetAutoSync(v bool) {
	a.Cfg.SetAutoSync(v)
	a.Hub.Broadcast(hub.Event{Type: "state", State: a.State()})
}

type StateView struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Secret      string     `json:"secret"`
	AutoSync    bool       `json:"auto_sync"`
	Beep        bool       `json:"beep"`
	DownloadDir string     `json:"download_dir"`
	PeerPort    int        `json:"peer_port"`
	Peers       []hub.Peer `json:"peers"`
}

func (a *App) State() StateView {
	c := a.Cfg.Get()
	return StateView{
		ID: c.ID, Name: c.Name, Secret: c.Secret,
		AutoSync: c.AutoSync, Beep: c.Beep,
		DownloadDir: c.DownloadDir, PeerPort: a.PeerPort,
		Peers: a.Hub.Peers(),
	}
}

func (a *App) OnlineCount() int { return len(a.Hub.OnlinePeers()) }
