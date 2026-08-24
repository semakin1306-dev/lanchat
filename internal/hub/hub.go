// Package hub — общая память процесса: лента сообщений, список живых узлов
// и рассылка событий в открытые окна чата (SSE).
package hub

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

const (
	historyLimit = 300
	seenTTL      = 10 * time.Minute
	peerTTL      = 12 * time.Second
)

type Msg struct {
	ID     string `json:"id"`
	FromID string `json:"from_id"`
	From   string `json:"from"`
	Kind   string `json:"kind"` // "text" | "file"
	Text   string `json:"text,omitempty"`

	FileName string `json:"file_name,omitempty"`
	FileSize int64  `json:"file_size,omitempty"`
	// Path — локальный путь принятого/отправленного файла. Наружу по сети
	// не уходит (у соседа он всё равно другой), только в своё окно.
	Path string `json:"path,omitempty"`

	// Pending — файл ещё принимается. Сообщение появляется в ленте СРАЗУ,
	// а не по завершении: десятимегабайтный файл идёт по Wi-Fi около минуты,
	// и без этого получатель смотрит в окно, где не происходит ничего, и
	// делает вывод, что файл не пришёл.
	Pending bool `json:"pending,omitempty"`
	// Received — сколько байт уже принято, для индикатора.
	Received int64 `json:"received,omitempty"`
	// Failed — передача оборвалась.
	Failed bool `json:"failed,omitempty"`

	TS int64 `json:"ts"`
	// Auto=true — сообщение родилось из автосинка буфера, а не набрано руками.
	// Только такие имеют право молча перезаписать чужой буфер.
	Auto bool `json:"auto,omitempty"`
	// Mine проставляется на чтении, сравнением FromID с собственным ID.
	Mine bool `json:"mine,omitempty"`
}

type Peer struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Addr     string    `json:"addr"` // host:port peer-API
	LastSeen time.Time `json:"-"`
	Online   bool      `json:"online"`
}

type Event struct {
	Type  string `json:"type"` // "msg" | "peers" | "state"
	Msg   *Msg   `json:"msg,omitempty"`
	Peers []Peer `json:"peers,omitempty"`
	State any    `json:"state,omitempty"`
}

type Hub struct {
	selfID   string
	histPath string

	mu    sync.RWMutex
	msgs  []Msg
	seen  map[string]time.Time
	peers map[string]*Peer
	subs  map[chan Event]struct{}

	saveOnce chan struct{}
}

func New(selfID, stateDir string) *Hub {
	h := &Hub{
		selfID:   selfID,
		histPath: filepath.Join(stateDir, "history.json"),
		seen:     map[string]time.Time{},
		peers:    map[string]*Peer{},
		subs:     map[chan Event]struct{}{},
		saveOnce: make(chan struct{}, 1),
	}
	h.loadHistory()
	go h.saveLoop()
	go h.pruneLoop()
	return h
}

// ---------- сообщения ----------

// Add кладёт сообщение в ленту. Возвращает false, если такой ID уже видели —
// это защита от дублей при повторной доставке.
func (h *Hub) Add(m Msg) bool {
	h.mu.Lock()
	if _, dup := h.seen[m.ID]; dup {
		h.mu.Unlock()
		return false
	}
	h.seen[m.ID] = time.Now()
	if m.TS == 0 {
		m.TS = time.Now().UnixMilli()
	}
	h.msgs = append(h.msgs, m)
	if len(h.msgs) > historyLimit {
		h.msgs = h.msgs[len(h.msgs)-historyLimit:]
	}
	h.mu.Unlock()

	out := m
	out.Mine = m.FromID == h.selfID
	h.publish(Event{Type: "msg", Msg: &out})
	h.requestSave()
	return true
}

// Update заменяет сообщение с тем же ID и рассылает обновление в открытые
// окна. Нужен для файла, который сначала показывается как «принимается»,
// а потом становится принятым.
//
// Проверку на дубли (seen) намеренно обходит: это не новое сообщение, а
// новое состояние уже существующего.
func (h *Hub) Update(m Msg) {
	h.mu.Lock()
	found := false
	for i := range h.msgs {
		if h.msgs[i].ID == m.ID {
			if m.TS == 0 {
				m.TS = h.msgs[i].TS // время создания не переписываем
			}
			h.msgs[i] = m
			found = true
			break
		}
	}
	h.mu.Unlock()

	if !found {
		h.Add(m)
		return
	}
	out := m
	out.Mine = m.FromID == h.selfID
	h.publish(Event{Type: "msg", Msg: &out})
	h.requestSave()
}

func (h *Hub) History() []Msg {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]Msg, len(h.msgs))
	for i, m := range h.msgs {
		m.Mine = m.FromID == h.selfID
		out[i] = m
	}
	return out
}

func (h *Hub) Find(id string) (Msg, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for i := len(h.msgs) - 1; i >= 0; i-- {
		if h.msgs[i].ID == id {
			return h.msgs[i], true
		}
	}
	return Msg{}, false
}

// LastText возвращает последний текст в ленте — им пользуется трей
// («забрать последнее в буфер») и AHA-проверка при старте.
func (h *Hub) LastText() (Msg, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for i := len(h.msgs) - 1; i >= 0; i-- {
		if h.msgs[i].Kind == "text" {
			return h.msgs[i], true
		}
	}
	return Msg{}, false
}

func (h *Hub) Clear() {
	h.mu.Lock()
	h.msgs = nil
	h.mu.Unlock()
	h.requestSave()
	h.publish(Event{Type: "state"})
}

// ---------- узлы ----------

// SeePeer отмечает узел живым. Возвращает true, если состав сети изменился.
func (h *Hub) SeePeer(id, name, addr string) bool {
	if id == h.selfID {
		return false
	}
	h.mu.Lock()
	p, ok := h.peers[id]
	changed := !ok || p.Name != name || p.Addr != addr || !p.Online
	if !ok {
		p = &Peer{ID: id}
		h.peers[id] = p
	}
	p.Name, p.Addr, p.LastSeen, p.Online = name, addr, time.Now(), true
	h.mu.Unlock()

	if changed {
		h.publish(Event{Type: "peers", Peers: h.Peers()})
	}
	return changed
}

func (h *Hub) Peers() []Peer {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]Peer, 0, len(h.peers))
	for _, p := range h.peers {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (h *Hub) OnlinePeers() []Peer {
	all := h.Peers()
	out := all[:0]
	for _, p := range all {
		if p.Online {
			out = append(out, p)
		}
	}
	return out
}

// ---------- подписки (SSE) ----------

func (h *Hub) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 32)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		if _, ok := h.subs[ch]; ok {
			delete(h.subs, ch)
			close(ch)
		}
		h.mu.Unlock()
	}
}

// Subscribers — сколько окон чата сейчас открыто. По этому числу решается,
// открывать ли новое окно: щелчок по ярлыку не должен плодить копии.
func (h *Hub) Subscribers() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subs)
}

func (h *Hub) publish(e Event) {
	h.mu.RLock()
	subs := make([]chan Event, 0, len(h.subs))
	for ch := range h.subs {
		subs = append(subs, ch)
	}
	h.mu.RUnlock()

	for _, ch := range subs {
		select {
		case ch <- e:
		default: // окно не успевает читать — теряем событие, а не блокируем узел
		}
	}
}

// Broadcast — публичная обёртка для событий состояния (тумблеры, настройки).
func (h *Hub) Broadcast(e Event) { h.publish(e) }

// ---------- обслуживание ----------

func (h *Hub) pruneLoop() {
	t := time.NewTicker(4 * time.Second)
	defer t.Stop()
	for range t.C {
		now := time.Now()
		h.mu.Lock()
		changed := false
		for _, p := range h.peers {
			if p.Online && now.Sub(p.LastSeen) > peerTTL {
				p.Online, changed = false, true
			}
		}
		for id, ts := range h.seen {
			if now.Sub(ts) > seenTTL {
				delete(h.seen, id)
			}
		}
		h.mu.Unlock()
		if changed {
			h.publish(Event{Type: "peers", Peers: h.Peers()})
		}
	}
}

func (h *Hub) requestSave() {
	select {
	case h.saveOnce <- struct{}{}:
	default:
	}
}

func (h *Hub) saveLoop() {
	for range h.saveOnce {
		time.Sleep(700 * time.Millisecond) // склеиваем всплеск записей
		h.mu.RLock()
		data, err := json.Marshal(h.msgs)
		h.mu.RUnlock()
		if err != nil {
			continue
		}
		tmp := h.histPath + ".tmp"
		if os.WriteFile(tmp, data, 0o600) == nil {
			_ = os.Rename(tmp, h.histPath)
		}
	}
}

func (h *Hub) loadHistory() {
	data, err := os.ReadFile(h.histPath)
	if err != nil {
		return
	}
	var msgs []Msg
	if json.Unmarshal(data, &msgs) != nil {
		return
	}
	if len(msgs) > historyLimit {
		msgs = msgs[len(msgs)-historyLimit:]
	}
	h.msgs = msgs
	for _, m := range msgs {
		h.seen[m.ID] = time.Now()
	}
}
