//go:build windows

package clip

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/png"
	"runtime"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procOpenClipboard           = user32.NewProc("OpenClipboard")
	procCloseClipboard          = user32.NewProc("CloseClipboard")
	procEmptyClipboard          = user32.NewProc("EmptyClipboard")
	procGetClipboardData        = user32.NewProc("GetClipboardData")
	procSetClipboardData        = user32.NewProc("SetClipboardData")
	procIsClipboardFormatAvail  = user32.NewProc("IsClipboardFormatAvailable")
	procGetClipboardSequenceNum = user32.NewProc("GetClipboardSequenceNumber")
	procRegisterClipboardFormat = user32.NewProc("RegisterClipboardFormatW")
	procMessageBeep             = user32.NewProc("MessageBeep")

	procGlobalAlloc  = kernel32.NewProc("GlobalAlloc")
	procGlobalFree   = kernel32.NewProc("GlobalFree")
	procGlobalLock   = kernel32.NewProc("GlobalLock")
	procGlobalUnlock = kernel32.NewProc("GlobalUnlock")
	procGlobalSize   = kernel32.NewProc("GlobalSize")
)

const (
	cfUnicodeText = 13
	cfDIB         = 8
	cfDIBV5       = 17
	gmemMoveable  = 0x0002
)

// openClipboard берёт буфер с повторами: соседнее приложение может держать
// его открытым доли секунды, и первая же попытка законно провалится.
func openClipboard() error {
	for i := 0; i < 12; i++ {
		r, _, _ := procOpenClipboard.Call(0)
		if r != 0 {
			return nil
		}
		time.Sleep(15 * time.Millisecond)
	}
	return errors.New("буфер обмена занят другим приложением")
}

// withClipboard выполняет fn при открытом буфере обмена.
//
// LockOSThread здесь не перестраховка, а обязательное условие. Буфер обмена
// Windows принадлежит ПОТОКУ, который его открыл: OpenClipboard связывает
// буфер с текущим потоком, и закрыть его может только он же. Go вправе
// перенести горутину на другой поток на любой точке вытеснения — тогда
// CloseClipboard уходит «не туда», буфер остаётся открытым НАВСЕГДА, и
// следующие обращения (наши и чужие, вплоть до Ctrl+C в любом приложении)
// начинают ждать. Так и выглядел таймаут на /peer/msg.
func withClipboard(fn func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := openClipboard(); err != nil {
		return err
	}
	// Закрытие зарегистрировано после UnlockOSThread — значит выполнится
	// раньше него, на том же потоке, который буфер открыл.
	defer procCloseClipboard.Call()

	return fn()
}

// hasText не открывает буфер: IsClipboardFormatAvailable этого не требует,
// а значит и привязка к потоку не нужна.
func hasText() bool {
	r, _, _ := procIsClipboardFormatAvail.Call(cfUnicodeText)
	return r != 0
}

func Read() (string, error) {
	if !hasText() {
		return "", nil // в буфере не текст — это не ошибка
	}
	var out string
	err := withClipboard(func() error {
		h, _, _ := procGetClipboardData.Call(cfUnicodeText)
		if h == 0 {
			return nil
		}
		p, _, _ := procGlobalLock.Call(h)
		if p == 0 {
			return errors.New("не удалось заблокировать память буфера")
		}
		defer procGlobalUnlock.Call(h)
		out = utf16PtrToString(p)
		return nil
	})
	return out, err
}

func Write(s string) error {
	utf, err := syscall.UTF16FromString(s)
	if err != nil {
		return err
	}
	return withClipboard(func() error {
		if r, _, e := procEmptyClipboard.Call(); r == 0 {
			return errors.New("EmptyClipboard: " + e.Error())
		}

		size := uintptr(len(utf) * 2)
		h, _, e := procGlobalAlloc.Call(gmemMoveable, size)
		if h == 0 {
			return errors.New("GlobalAlloc: " + e.Error())
		}
		p, _, _ := procGlobalLock.Call(h)
		if p == 0 {
			procGlobalFree.Call(h)
			return errors.New("не удалось заблокировать выделенную память")
		}
		// go vet помечает uintptr→unsafe.Pointer как «possible misuse». Здесь
		// это корректно: GlobalLock отдаёт указатель на память, выделенную
		// ядром, — сборщик мусора Go её не двигает и не освобождает.
		dst := unsafe.Slice((*uint16)(unsafe.Pointer(p)), len(utf))
		copy(dst, utf)
		procGlobalUnlock.Call(h)

		if r, _, e := procSetClipboardData.Call(cfUnicodeText, h); r == 0 {
			procGlobalFree.Call(h)
			return errors.New("SetClipboardData: " + e.Error())
		}
		// После успешного SetClipboardData память принадлежит системе —
		// освобождать её нельзя.
		return nil
	})
}

func seq() (uint32, bool) {
	r, _, _ := procGetClipboardSequenceNum.Call()
	return uint32(r), true
}

// changeEvents под Windows — обычный тикер: сам тик ничего не стоит, а
// изменение отсекается сравнением GetClipboardSequenceNumber. Буфер
// открывается только когда счётчик реально сдвинулся.
func changeEvents(ctx context.Context, interval time.Duration) <-chan struct{} {
	out := make(chan struct{}, 1)
	go func() {
		defer close(out)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				select {
				case out <- struct{}{}:
				default:
				}
			}
		}
	}()
	return out
}

// Beep — короткий системный звук на входящее сообщение.
func Beep() { procMessageBeep.Call(0) }

// ToolInvocations под Windows всегда 0: внешние утилиты не запускаются,
// работа с буфером идёт вызовами user32.
func ToolInvocations() uint64 { return 0 }

// Describe — парная к Linux-версии: там режим слежения зависит от сессии и
// установленных утилит, здесь он всегда один.
func Describe() string {
	return "буфер обмена: Windows API, счётчик изменений в ядре"
}

// readImage достаёт картинку из буфера в виде PNG.
//
// Сначала пробуется зарегистрированный формат "PNG": браузеры и «Ножницы»
// кладут туда готовый файл, и его можно взять как есть. Если его нет —
// разбирается CF_DIB, который есть практически всегда.
func readImage() ([]byte, string, error) {
	var out []byte
	var ext string

	err := withClipboard(func() error {
		if f := registeredFormat("PNG"); f != 0 {
			if b := formatBytes(f); len(b) > 8 && bytes.HasPrefix(b, []byte("\x89PNG")) {
				out, ext = b, ".png"
				return nil
			}
		}
		for _, f := range []uintptr{cfDIBV5, cfDIB} {
			b := formatBytes(f)
			if len(b) < 40 {
				continue
			}
			img, err := dibToImage(b)
			if err != nil {
				continue
			}
			var buf bytes.Buffer
			if err := png.Encode(&buf, img); err != nil {
				continue
			}
			out, ext = buf.Bytes(), ".png"
			return nil
		}
		return nil
	})
	return out, ext, err
}

func registeredFormat(name string) uintptr {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0
	}
	r, _, _ := procRegisterClipboardFormat.Call(uintptr(unsafe.Pointer(p)))
	return r
}

// formatBytes копирует содержимое формата из буфера в память Go.
// Вызывать только при открытом буфере.
func formatBytes(format uintptr) []byte {
	if r, _, _ := procIsClipboardFormatAvail.Call(format); r == 0 {
		return nil
	}
	h, _, _ := procGetClipboardData.Call(format)
	if h == 0 {
		return nil
	}
	n, _, _ := procGlobalSize.Call(h)
	if n == 0 || n > 256<<20 {
		return nil
	}
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		return nil
	}
	defer procGlobalUnlock.Call(h)

	// Та же оговорка про unsafe.Pointer, что и в Write.
	src := unsafe.Slice((*byte)(unsafe.Pointer(p)), int(n))
	out := make([]byte, int(n))
	copy(out, src)
	return out
}

// dibToImage разбирает CF_DIB / CF_DIBV5 в картинку.
//
// Поддерживаются 24 и 32 бита на пиксель без сжатия — это всё, во что
// складывают скриншоты. Экзотику (палитра, RLE) сознательно не трогаем:
// лучше не отправить, чем отправить кашу.
func dibToImage(b []byte) (image.Image, error) {
	// Длину проверяем ДО чтения полей: заголовок разбирается по фиксированным
	// смещениям, и на коротком буфере это паника, а не ошибка.
	if len(b) < 40 {
		return nil, errors.New("буфер короче заголовка DIB")
	}
	le := binary.LittleEndian
	hdrSize := le.Uint32(b[0:4])
	if hdrSize < 40 || int(hdrSize) > len(b) {
		return nil, errors.New("неизвестный заголовок DIB")
	}
	width := int(int32(le.Uint32(b[4:8])))
	rawHeight := int(int32(le.Uint32(b[8:12])))
	bitCount := int(le.Uint16(b[14:16]))
	compression := le.Uint32(b[16:20])
	clrUsed := int(le.Uint32(b[32:36]))

	if width <= 0 || rawHeight == 0 || width > 1<<15 {
		return nil, errors.New("неправдоподобные размеры DIB")
	}
	if bitCount != 24 && bitCount != 32 {
		return nil, errors.New("поддерживаются только 24 и 32 бита на пиксель")
	}
	const biRGB, biBitfields = 0, 3
	if compression != biRGB && compression != biBitfields {
		return nil, errors.New("сжатый DIB не поддерживается")
	}

	offset := int(hdrSize) + clrUsed*4
	// У BITMAPINFOHEADER (40 байт) маски BI_BITFIELDS лежат сразу после
	// заголовка; у V4/V5 они уже внутри него.
	if compression == biBitfields && hdrSize == 40 {
		offset += 12
	}
	if offset >= len(b) {
		return nil, errors.New("в DIB нет пикселей")
	}

	height := rawHeight
	bottomUp := true
	if height < 0 {
		height, bottomUp = -height, false
	}

	stride := ((width*bitCount + 31) / 32) * 4
	if offset+stride*height > len(b) {
		return nil, errors.New("DIB короче, чем обещает заголовок")
	}

	img := image.NewRGBA(image.Rect(0, 0, width, height))
	anyAlpha := false
	for y := 0; y < height; y++ {
		row := y
		if bottomUp {
			row = height - 1 - y
		}
		line := b[offset+row*stride:]
		for x := 0; x < width; x++ {
			i := x * (bitCount / 8)
			c := color.RGBA{R: line[i+2], G: line[i+1], B: line[i], A: 0xFF}
			if bitCount == 32 {
				if line[i+3] != 0 {
					anyAlpha = true
				}
				c.A = line[i+3]
			}
			img.SetRGBA(x, y, c)
		}
	}

	// Скриншоты через GDI часто приходят с нулевой альфой на всём кадре.
	// Без этой поправки картинка была бы полностью прозрачной.
	if bitCount == 32 && !anyAlpha {
		for i := 3; i < len(img.Pix); i += 4 {
			img.Pix[i] = 0xFF
		}
	}
	return img, nil
}

func utf16PtrToString(p uintptr) string {
	const maxChars = 8 << 20 // 8M символов — предохранитель от битого указателя
	buf := make([]uint16, 0, 64)
	for i := 0; i < maxChars; i++ {
		// Та же оговорка, что и в Write: p — адрес в памяти ядра, стабильный
		// на время, пока буфер открыт и заблокирован GlobalLock.
		ch := *(*uint16)(unsafe.Pointer(p + uintptr(i*2)))
		if ch == 0 {
			break
		}
		buf = append(buf, ch)
	}
	return string(utf16.Decode(buf))
}
