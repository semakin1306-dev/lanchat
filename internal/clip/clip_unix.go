//go:build !windows

package clip

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// backend — набор команд для конкретного окружения. typesCmd отвечает на
// главный вопрос: что вообще лежит в буфере. Без него мы читали PNG как
// текст и рассылали иероглифы.
type backend struct {
	name     string
	readCmd  []string
	writeCmd []string
	typesCmd []string
	// watchCmd — подписка на изменения (только wl-clipboard). Долгоживущий
	// процесс вместо опроса: под Wayland опрос дёргает панель GNOME.
	watchCmd []string
	// timestampCmd — дешёвый детектор изменений для X11 (цель TIMESTAMP).
	timestampCmd []string
	readTypeF    func(mime string) []string // команда чтения конкретного типа
	available    bool
}

var (
	detectOnce sync.Once
	active     backend
)

func detect() backend {
	detectOnce.Do(func() {
		if runtime.GOOS == "darwin" {
			// macOS: pbcopy/pbpaste есть в системе всегда, ставить нечего.
			//
			// typesCmd и readTypeF намеренно nil. Перечисление типов на
			// macOS делается только через osascript, а вытащить оттуда
			// сырые байты картинки можно лишь через временный файл и
			// многострочный AppleScript. Проверить это на живом Mac
			// возможности нет, а непроверенный разбор двоичных данных на
			// этом проекте уже один раз кончился иероглифами и петлёй.
			// Поэтому на macOS синхронизируется ТЕКСТ; картинки и любые
			// файлы отправляются перетаскиванием в окно чата.
			//
			// Отсутствие typesCmd безопасно: pbpaste отдаёт текстовое
			// представление буфера, а для картинки — пустоту, не байты.
			active = backend{
				name:      "pbcopy/pbpaste",
				readCmd:   []string{"pbpaste"},
				writeCmd:  []string{"pbcopy"},
				available: true,
			}
			return
		}

		wayland := os.Getenv("WAYLAND_DISPLAY") != ""

		wl := backend{name: "wl-clipboard",
			readCmd:  []string{"wl-paste", "--no-newline"},
			writeCmd: []string{"wl-copy"},
			typesCmd: []string{"wl-paste", "--list-types"},
			// echo игнорирует stdin и печатает пустую строку — нам нужен
			// сам факт изменения, а содержимое мы прочитаем отдельно.
			watchCmd: []string{"wl-paste", "--watch", "echo", ""},
			readTypeF: func(mime string) []string {
				return []string{"wl-paste", "--type", mime}
			}}
		xclip := backend{name: "xclip",
			readCmd:      []string{"xclip", "-selection", "clipboard", "-o"},
			writeCmd:     []string{"xclip", "-selection", "clipboard", "-i"},
			typesCmd:     []string{"xclip", "-selection", "clipboard", "-t", "TARGETS", "-o"},
			timestampCmd: []string{"xclip", "-selection", "clipboard", "-t", "TIMESTAMP", "-o"},
			readTypeF: func(mime string) []string {
				return []string{"xclip", "-selection", "clipboard", "-t", mime, "-o"}
			}}
		// xsel не умеет перечислять типы. Он остаётся последним запасным
		// вариантом и работает только с текстом — картинки через него
		// не читаются вовсе, вместо того чтобы читаться неправильно.
		xsel := backend{name: "xsel",
			readCmd:  []string{"xsel", "--clipboard", "--output"},
			writeCmd: []string{"xsel", "--clipboard", "--input"}}

		// Под X11 wl-paste может быть установлен, но работать не будет —
		// порядок проб зависит от сессии, а не от того, что просто нашлось.
		candidates := []backend{wl, xclip, xsel}
		if !wayland {
			candidates = []backend{xclip, xsel, wl}
		}

		for _, c := range candidates {
			if _, err := exec.LookPath(c.readCmd[0]); err == nil {
				c.available = true
				active = c
				return
			}
		}
	})
	return active
}

// Describe объясняет, как именно узел следит за буфером. Строка уходит в
// журнал: без неё «дёргается панель» пришлось бы диагностировать угадыванием.
func Describe() string {
	b := detect()
	if !b.available {
		return "буфер обмена: утилита не найдена — синхронизация буфера не работает"
	}
	if runtime.GOOS == "darwin" {
		return fmt.Sprintf("буфер обмена: %s (macOS), опрос каждые %s, только текст — "+
			"картинки отправляйте перетаскиванием в окно", b.name, minPollInterval)
	}
	session := "X11"
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		session = "Wayland"
	}
	if b.watchCmd != nil {
		if _, err := exec.LookPath(b.watchCmd[0]); err == nil {
			return fmt.Sprintf("буфер обмена: %s (%s), подписка на изменения — "+
				"обращений по таймеру нет", b.name, session)
		}
	}
	return fmt.Sprintf("буфер обмена: %s (%s), опрос каждые %s",
		b.name, session, minPollInterval)
}

// ErrNoTool говорит, чего именно не хватает — это первое, что спросит
// пользователь, у которого «буфер не синхронизируется».
var ErrNoTool = errors.New("не найдено средство работы с буфером: " +
	"поставьте wl-clipboard (Wayland) или xclip (X11) — " +
	"sudo apt install wl-clipboard xclip")

// toolCalls считает запуски внешних утилит. Именно их частота трижды
// оказывалась причиной помех в GNOME (дёрганье дока, закрывающиеся меню),
// и каждый раз это приходилось диагностировать на ощупь. Теперь счётчик
// уходит в журнал: при простое он обязан стоять на месте.
var toolCalls atomic.Uint64

// ToolInvocations — сколько раз запускались wl-paste/wl-copy/xclip.
func ToolInvocations() uint64 { return toolCalls.Load() }

func run(args []string, timeout time.Duration) ([]byte, error) {
	toolCalls.Add(1)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Stdout = &out
	err := cmd.Run()
	return out.Bytes(), err
}

// clipboardTypes перечисляет MIME-типы в буфере. Пустой список означает
// «неизвестно» — либо буфер пуст, либо бэкенд не умеет их показывать.
func clipboardTypes() []string {
	b := detect()
	if !b.available || b.typesCmd == nil {
		return nil
	}
	out, err := run(b.typesCmd, 2*time.Second)
	if err != nil {
		return nil
	}
	var types []string
	for _, line := range strings.Split(string(out), "\n") {
		// xclip разделяет цели пробелами, wl-paste — переводами строк.
		for _, t := range strings.Fields(line) {
			types = append(types, strings.TrimSuffix(strings.TrimSpace(t), ","))
		}
	}
	return types
}

var textTypes = []string{
	"text/plain", "text/plain;charset=utf-8", "TEXT", "STRING", "UTF8_STRING",
}

func hasText() bool {
	b := detect()
	if !b.available {
		return false
	}
	types := clipboardTypes()
	if len(types) == 0 {
		// Типы недоступны (xsel). Считаем текстом — единственное, что
		// такой бэкенд вообще умеет отдать.
		return b.typesCmd == nil
	}
	for _, t := range types {
		for _, want := range textTypes {
			if strings.EqualFold(t, want) {
				return true
			}
		}
	}
	return false
}

func Read() (string, error) {
	b := detect()
	if !b.available {
		return "", ErrNoTool
	}
	out, err := run(b.readCmd, 3*time.Second)
	if err != nil {
		// Пустой буфер: wl-paste и xclip выходят с ненулевым кодом.
		// Это состояние, а не поломка.
		return "", nil
	}
	return strings.TrimRight(string(out), "\n"), nil
}

func Write(s string) error {
	b := detect()
	if !b.available {
		return ErrNoTool
	}
	toolCalls.Add(1)
	cmd := exec.Command(b.writeCmd[0], b.writeCmd[1:]...)
	cmd.Stdin = strings.NewReader(s)
	// Stdout/Stderr намеренно nil (= /dev/null): xclip держит selection и не
	// закрывает stdout, унаследованная труба подвесила бы Run() навсегда.
	return cmd.Run()
}

// readImage забирает картинку из буфера в исходном формате: перекодировать
// незачем, PNG со скриншота и так PNG.
func readImage() ([]byte, string, error) {
	b := detect()
	if !b.available || b.readTypeF == nil {
		return nil, "", nil
	}
	mime := ""
	for _, t := range clipboardTypes() {
		if strings.HasPrefix(strings.ToLower(t), "image/") {
			mime = t
			break
		}
	}
	if mime == "" {
		return nil, "", nil
	}

	out, err := run(b.readTypeF(mime), 15*time.Second)
	if err != nil || len(out) == 0 {
		return nil, "", err
	}
	return out, extForMIME(mime), nil
}

func extForMIME(mime string) string {
	sub := strings.ToLower(mime)
	if i := strings.IndexByte(sub, '/'); i >= 0 {
		sub = sub[i+1:]
	}
	if i := strings.IndexByte(sub, ';'); i >= 0 {
		sub = sub[:i]
	}
	switch sub {
	case "jpeg", "jpg":
		return ".jpg"
	case "png", "gif", "webp", "bmp", "tiff":
		return "." + sub
	case "svg+xml":
		return ".svg"
	default:
		return ".bin"
	}
}

// seq под X11 читает цель TIMESTAMP выделения — она меняется при смене
// владельца буфера. Это позволяет НЕ вытягивать содержимое на каждом тике:
// вместо двух запусков xclip остаётся один, и тот с крошечным ответом.
//
// Под Wayland такой цели нет, но там работает подписка (changeEvents), и
// счётчик не нужен вовсе.
func seq() (uint32, bool) {
	b := detect()
	if !b.available || b.timestampCmd == nil {
		return 0, false
	}
	out, err := run(b.timestampCmd, 2*time.Second)
	if err != nil {
		return 0, false // приложение-владелец не поддерживает TIMESTAMP
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 32)
	if err != nil {
		return 0, false
	}
	return uint32(v), true
}

// minPollInterval — под Linux каждый тик означает запуск внешней утилиты,
// то есть нового клиента X/Wayland. Чаще опрашивать нельзя: на подключении
// клиента GNOME Shell пересчитывает раскладку панели и сбрасывает захват
// ввода — док дёргается, а открытое меню закрывается само.
const minPollInterval = 2 * time.Second

// watchAlive — работает ли подписка на изменения. Пока работает, тикер не
// делает НИ ОДНОГО обращения к буферу: именно обращения по таймеру и были
// источником помех в GNOME.
var watchAlive atomic.Bool

// changeEvents отдаёт канал сигналов «буфер изменился».
//
// Под Wayland это подписка wl-paste --watch: один долгоживущий процесс,
// сообщающий только о настоящих изменениях. Внешние утилиты тогда
// запускаются лишь когда человек действительно что-то скопировал.
// Тикер остаётся только страховкой на случай, если подписка отвалится, —
// и молчит, пока она жива.
func changeEvents(ctx context.Context, interval time.Duration) <-chan struct{} {
	out := make(chan struct{}, 4)
	b := detect()

	native := false
	if b.watchCmd != nil {
		if _, err := exec.LookPath(b.watchCmd[0]); err == nil {
			native = true
			go nativeWatch(ctx, b.watchCmd, out)
		}
	}

	tick := interval
	if tick < minPollInterval {
		tick = minPollInterval
	}
	if native {
		// Не опрос, а проверка живости подписки: сигнал уходит только
		// если она упала.
		tick = 5 * time.Second
	}

	go func() {
		t := time.NewTicker(tick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if native && watchAlive.Load() {
					continue
				}
				select {
				case out <- struct{}{}:
				default:
				}
			}
		}
	}()
	return out
}

// nativeWatch держит `wl-paste --watch echo` и превращает каждую строку его
// вывода в сигнал. wl-paste запускает echo на КАЖДОЕ изменение буфера —
// значит внешние процессы появляются только когда человек что-то скопировал,
// а не дважды в секунду просто так.
func nativeWatch(ctx context.Context, args []string, out chan<- struct{}) {
	for ctx.Err() == nil {
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		pipe, err := cmd.StdoutPipe()
		if err != nil {
			return
		}
		if err := cmd.Start(); err != nil {
			log.Printf("буфер обмена: подписка недоступна (%v), остаётся опрос", err)
			return // watchAlive остаётся false — включается страховочный тикер
		}
		watchAlive.Store(true)

		sc := bufio.NewScanner(pipe)
		for sc.Scan() {
			select {
			case out <- struct{}{}:
			default:
			}
		}
		cmd.Wait()
		watchAlive.Store(false)

		// wl-paste --watch сам завершаться не должен. Если завершился —
		// поднимаем заново, но не в горячем цикле: страховочный тикер в
		// changeEvents всё это время продолжает работать.
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

// Beep под Linux не делаем: терминального BEL может не быть слышно,
// а тянуть звуковой стек ради писка — лишняя зависимость.
func Beep() {}
