// Команда genicon рисует иконку трея и кладёт её в internal/tray/tray.ico.
//
// Иконка генерируется кодом, а не лежит бинарным блобом в репозитории:
// её видно в diff'е, её можно поправить парой чисел, и она не требует
// внешнего редактора. Формат — классический DIB (не PNG-in-ICO), потому
// что LoadImage его понимает во всех версиях Windows без оговорок.
//
// Запуск: go run ./tools/genicon
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
)

// Цвет — тот же тёплый красный, что и в окне чата.
var bubble = color.RGBA{R: 0xDE, G: 0x1B, B: 0x00, A: 0xFF}

const ss = 4 // кратность суперсэмплинга для сглаживания

func main() {
	// Трей Windows — .ico с несколькими размерами.
	ico := filepath.Join("internal", "tray", "tray.ico")
	sizes := []int{16, 32, 48}
	images := make([]*image.RGBA, 0, len(sizes))
	for _, s := range sizes {
		images = append(images, downsample(draw(s*ss), s))
	}
	data, err := encodeICO(images)
	if err != nil {
		fail(err)
	}
	writeFile(ico, data)
	fmt.Printf("готово: %s (%d байт, размеры %v)\n", ico, len(data), sizes)

	// Меню приложений Linux — PNG в hicolor. Без него GNOME рисует
	// шестерёнку вместо иконки.
	pngPath := filepath.Join("internal", "platform", "lanchat.png")
	var buf bytes.Buffer
	if err := png.Encode(&buf, downsample(draw(256*ss), 256)); err != nil {
		fail(err)
	}
	writeFile(pngPath, buf.Bytes())
	fmt.Printf("готово: %s (%d байт, 256×256)\n", pngPath, buf.Len())
}

func writeFile(path string, data []byte) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		fail(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "genicon:", err)
	os.Exit(1)
}

// draw рисует речевое облачко в квадрате n×n.
func draw(n int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, n, n))
	f := func(v float64) float64 { return v * float64(n) }

	// Тело облачка.
	x0, y0, x1, y1 := f(.06), f(.10), f(.94), f(.70)
	r := f(.20)
	// Хвостик вниз-влево.
	tri := [3][2]float64{{f(.26), f(.62)}, {f(.30), f(.94)}, {f(.56), f(.62)}}
	// Три точки «сообщения».
	dotR := f(.075)
	dots := [3][2]float64{{f(.30), f(.40)}, {f(.50), f(.40)}, {f(.70), f(.40)}}

	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			px, py := float64(x)+.5, float64(y)+.5
			in := inRoundRect(px, py, x0, y0, x1, y1, r) || inTriangle(px, py, tri)
			if !in {
				continue
			}
			c := bubble
			for _, d := range dots {
				if (px-d[0])*(px-d[0])+(py-d[1])*(py-d[1]) <= dotR*dotR {
					c = color.RGBA{0xFF, 0xFF, 0xFF, 0xFF}
					break
				}
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func inRoundRect(px, py, x0, y0, x1, y1, r float64) bool {
	if px < x0 || px > x1 || py < y0 || py > y1 {
		return false
	}
	cx := clamp(px, x0+r, x1-r)
	cy := clamp(py, y0+r, y1-r)
	dx, dy := px-cx, py-cy
	return dx*dx+dy*dy <= r*r
}

func clamp(v, lo, hi float64) float64 {
	if lo > hi {
		return (lo + hi) / 2
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func inTriangle(px, py float64, t [3][2]float64) bool {
	sign := func(ax, ay, bx, by, cx, cy float64) float64 {
		return (ax-cx)*(by-cy) - (bx-cx)*(ay-cy)
	}
	d1 := sign(px, py, t[0][0], t[0][1], t[1][0], t[1][1])
	d2 := sign(px, py, t[1][0], t[1][1], t[2][0], t[2][1])
	d3 := sign(px, py, t[2][0], t[2][1], t[0][0], t[0][1])
	hasNeg := d1 < 0 || d2 < 0 || d3 < 0
	hasPos := d1 > 0 || d2 > 0 || d3 > 0
	return !(hasNeg && hasPos)
}

// downsample усредняет блоки ss×ss — это и есть сглаживание краёв.
func downsample(src *image.RGBA, size int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var r, g, b, a int
			for dy := 0; dy < ss; dy++ {
				for dx := 0; dx < ss; dx++ {
					c := src.RGBAAt(x*ss+dx, y*ss+dy)
					r += int(c.R)
					g += int(c.G)
					b += int(c.B)
					a += int(c.A)
				}
			}
			n := ss * ss
			dst.SetRGBA(x, y, color.RGBA{
				R: uint8(r / n), G: uint8(g / n), B: uint8(b / n), A: uint8(a / n),
			})
		}
	}
	return dst
}

func encodeICO(images []*image.RGBA) ([]byte, error) {
	var body bytes.Buffer
	type entry struct {
		w, h   int
		size   int
		offset int
	}
	entries := make([]entry, 0, len(images))

	headerLen := 6 + 16*len(images)
	for _, img := range images {
		w := img.Bounds().Dx()
		h := img.Bounds().Dy()
		start := body.Len()
		if err := writeDIB(&body, img); err != nil {
			return nil, err
		}
		entries = append(entries, entry{
			w: w, h: h,
			size:   body.Len() - start,
			offset: headerLen + start,
		})
	}

	var out bytes.Buffer
	binary.Write(&out, binary.LittleEndian, uint16(0))             // reserved
	binary.Write(&out, binary.LittleEndian, uint16(1))             // type: icon
	binary.Write(&out, binary.LittleEndian, uint16(len(images)))   // count
	for _, e := range entries {
		out.WriteByte(byte(e.w % 256)) // 256 кодируется нулём
		out.WriteByte(byte(e.h % 256))
		out.WriteByte(0) // палитра не используется
		out.WriteByte(0) // reserved
		binary.Write(&out, binary.LittleEndian, uint16(1))  // planes
		binary.Write(&out, binary.LittleEndian, uint16(32)) // bpp
		binary.Write(&out, binary.LittleEndian, uint32(e.size))
		binary.Write(&out, binary.LittleEndian, uint32(e.offset))
	}
	out.Write(body.Bytes())
	return out.Bytes(), nil
}

// writeDIB пишет BITMAPINFOHEADER + пиксели BGRA снизу вверх + пустую
// AND-маску (прозрачность несёт альфа-канал, маска нужна для формата).
func writeDIB(buf *bytes.Buffer, img *image.RGBA) error {
	w := img.Bounds().Dx()
	h := img.Bounds().Dy()

	hdr := []any{
		uint32(40), int32(w), int32(h * 2), uint16(1), uint16(32),
		uint32(0), uint32(0), int32(0), int32(0), uint32(0), uint32(0),
	}
	for _, v := range hdr {
		if err := binary.Write(buf, binary.LittleEndian, v); err != nil {
			return err
		}
	}

	for y := h - 1; y >= 0; y-- {
		for x := 0; x < w; x++ {
			c := img.RGBAAt(x, y)
			buf.Write([]byte{c.B, c.G, c.R, c.A})
		}
	}

	maskRow := ((w + 31) / 32) * 4
	buf.Write(make([]byte, maskRow*h))
	return nil
}
