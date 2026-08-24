// Package clip читает и пишет системный буфер обмена.
//
// Windows — прямые вызовы user32.dll, без cgo.
// Linux — внешние утилиты wl-copy/wl-paste (Wayland) либо xclip/xsel (X11).
//
// Ключевое правило: перед чтением ВСЕГДА выясняется, что в буфере лежит.
// Байты картинки, прочитанные как текст, — это не «испорченная строка», это
// топливо для бесконечной петли: невалидный UTF-8 при записи на другой
// стороне мутирует, читается обратно уже другим и уезжает назад. Именно так
// скриншот превращался в иероглифы, а окно чата мигало без остановки.
package clip

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

// Kind различает содержимое буфера. Пустая строка — «ничего интересного».
const (
	KindText  = "text"
	KindImage = "image"
)

// Item — снимок буфера обмена на момент изменения.
type Item struct {
	Kind  string
	Text  string
	Image []byte // готовый PNG/JPEG, не сырой DIB
	Ext   string // расширение для картинки, например ".png"
}

// imageRecheck — как часто перечитывать картинку там, где нет дешёвого
// счётчика изменений (Linux). Гонять мегабайтный PNG через pipe каждые
// полсекунды незачем: скриншот в буфере лежит статично.
const imageRecheck = 2 * time.Second

// Watch следит за буфером и зовёт fn на каждое изменение, пока enabled()
// возвращает true.
//
// Как узнаётся об изменении — решает платформа (changeEvents):
// Windows сверяет GetClipboardSequenceNumber, Wayland подписывается через
// wl-paste --watch, X11 опрашивает цель TIMESTAMP.
//
// enabled — не оптимизация, а выключатель. Обращение к буферу под Linux
// означает запуск внешней утилиты, а это новый клиент композитора: GNOME на
// таком подключении сбрасывает захват ввода и закрывает открытое меню.
// Пока автосинк выключен, наблюдатель обязан не трогать буфер вообще —
// иначе у пользователя нет способа прекратить помехи.
func Watch(ctx context.Context, interval time.Duration, enabled func() bool, fn func(Item)) {
	// Источник сигналов выбирает платформа. Под Wayland это подписка
	// wl-paste --watch: опрос там недопустим, потому что каждый запуск
	// wl-paste — новое подключение клиента к композитору, и GNOME Shell на
	// каждом пересчитывает раскладку дока. Панель приложений начинала
	// заметно дёргаться на пару пикселей.
	changes := changeEvents(ctx, interval)
	on := func() bool { return enabled == nil || enabled() }

	var (
		primed        bool
		lastText      string
		lastImage     string
		lastImageRead time.Time
		lastSeq       uint32
		haveSeq       bool
	)

	// prime берёт текущее содержимое буфера за точку отсчёта, ничего не
	// отправляя. Вызывается при старте и после каждого включения автосинка:
	// иначе включение задним числом рассылало бы то, что человек скопировал
	// ещё до него.
	prime := func() {
		if s, err := Read(); err == nil {
			lastText = compareKey(s)
		}
		lastSeq, haveSeq = seq()
		lastImage, lastImageRead = "", time.Now()
		if !hasText() {
			if data, _, err := readImage(); err == nil && len(data) > 0 {
				sum := sha256.Sum256(data)
				lastImage = hex.EncodeToString(sum[:8])
			}
		}
		primed = true
	}

	if on() {
		prime()
	}

	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-changes:
			if !ok {
				return
			}
		}

		if !on() {
			primed = false
			continue // автосинк выключен — буфер не трогаем вообще
		}
		if !primed {
			prime()
			continue
		}

		cur := lastSeq
		if haveSeq {
			s, ok := seq()
			if !ok || s == lastSeq {
				continue
			}
			cur = s
		}

		// Текст имеет приоритет: копируя кусок веб-страницы, приложение
		// кладёт в буфер и текст, и картинку — нужен текст.
		//
		// handled=false означает «прочитать не удалось, но содержимое
		// изменилось». Счётчик тогда НЕ сдвигается, и попытка повторится на
		// следующем сигнале: буфер — разделяемый ресурс, соседнее приложение
		// законно держит его доли секунды. Раньше счётчик сдвигался заранее,
		// и такое изменение терялось навсегда — скопированное молча не
		// уезжало, воспроизвести это потом было почти невозможно.
		handled := true

		switch {
		case hasText():
			text, err := Read()
			switch {
			case err != nil:
				handled = false
			case text == "":
				// В буфере не текст и не ошибка — ждать нечего.
			default:
				if key := compareKey(text); key != lastText {
					lastText = key
					fn(Item{Kind: KindText, Text: text})
				}
			}

		case !haveSeq && time.Since(lastImageRead) < imageRecheck:
			// Картинку перечитываем не чаще, чем нужно: там, где счётчика
			// изменений нет, каждое чтение тянет через pipe весь файл.
			handled = false

		default:
			lastImageRead = time.Now()
			data, ext, err := readImage()
			switch {
			case err != nil:
				handled = false
			case len(data) == 0:
				// Картинки нет — тоже законное состояние.
			default:
				sum := sha256.Sum256(data)
				if key := hex.EncodeToString(sum[:8]); key != lastImage {
					lastImage = key
					fn(Item{Kind: KindImage, Image: data, Ext: ext})
				}
			}
		}

		if handled {
			lastSeq = cur
		}
	}
}

// CompareKey нормализует текст для сравнения «то же самое или новое».
//
// Хвостовой перевод строки — источник ложных срабатываний: wl-paste его
// срезает, буфер Windows сохраняет, и один и тот же текст выглядел для
// двух узлов разным. Так рождалась петля на совершенно валидном тексте.
func CompareKey(s string) string { return compareKey(s) }

func compareKey(s string) string {
	return strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n\r\t ")
}

// HasText сообщает, лежит ли в буфере именно текст. Нужен всем, кто хочет
// прочитать буфер: слепой Read на картинке вернёт двоичные данные.
func HasText() bool { return hasText() }

// ReadImage отдаёт картинку из буфера и расширение файла для неё.
// Пустой результат без ошибки означает «картинки нет».
func ReadImage() ([]byte, string, error) { return readImage() }
