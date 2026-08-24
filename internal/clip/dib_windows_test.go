//go:build windows

package clip

import (
	"encoding/binary"
	"image/color"
	"testing"
)

// buildDIB собирает CF_DIB вручную: 40-байтный BITMAPINFOHEADER, BI_RGB,
// строки снизу вверх — именно так буфер обмена отдаёт скриншот.
func buildDIB(w, h, bpp int, rows [][]byte) []byte {
	hdr := make([]byte, 40)
	le := binary.LittleEndian
	le.PutUint32(hdr[0:], 40)
	le.PutUint32(hdr[4:], uint32(int32(w)))
	le.PutUint32(hdr[8:], uint32(int32(h))) // положительная = снизу вверх
	le.PutUint16(hdr[12:], 1)
	le.PutUint16(hdr[14:], uint16(bpp))
	le.PutUint32(hdr[16:], 0) // BI_RGB

	stride := ((w*bpp + 31) / 32) * 4
	out := hdr
	for _, r := range rows {
		line := make([]byte, stride)
		copy(line, r)
		out = append(out, line...)
	}
	return out
}

func TestDibToImage32bppЗануленнаяАльфа(t *testing.T) {
	// Скриншоты через GDI приходят с alpha=0 на всём кадре. Без поправки
	// картинка была бы полностью прозрачной — и «пришла пустая».
	bottom := []byte{0, 0, 0xFF, 0 /*красный*/, 0, 0xFF, 0, 0 /*зелёный*/}
	top := []byte{0xFF, 0, 0, 0 /*синий*/, 0xFF, 0xFF, 0xFF, 0 /*белый*/}

	img, err := dibToImage(buildDIB(2, 2, 32, [][]byte{bottom, top}))
	if err != nil {
		t.Fatalf("dibToImage: %v", err)
	}

	want := map[[2]int]color.RGBA{
		{0, 0}: {0, 0, 0xFF, 0xFF},          // верхний левый — синий
		{1, 0}: {0xFF, 0xFF, 0xFF, 0xFF},    // верхний правый — белый
		{0, 1}: {0xFF, 0, 0, 0xFF},          // нижний левый — красный
		{1, 1}: {0, 0xFF, 0, 0xFF},          // нижний правый — зелёный
	}
	for at, exp := range want {
		r, g, b, a := img.At(at[0], at[1]).RGBA()
		got := color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), uint8(a >> 8)}
		if got != exp {
			t.Errorf("пиксель (%d,%d): получено %v, ожидалось %v", at[0], at[1], got, exp)
		}
	}
}

func TestDibToImage24bpp(t *testing.T) {
	// 24bpp: альфы в данных нет вообще, все пиксели обязаны быть непрозрачными.
	bottom := []byte{0, 0, 0xFF, 0, 0xFF, 0}
	top := []byte{0xFF, 0, 0, 0x20, 0x30, 0x40}

	img, err := dibToImage(buildDIB(2, 2, 24, [][]byte{bottom, top}))
	if err != nil {
		t.Fatalf("dibToImage: %v", err)
	}
	if _, _, _, a := img.At(0, 0).RGBA(); a>>8 != 0xFF {
		t.Errorf("24bpp должен быть непрозрачным, альфа = %d", a>>8)
	}
	r, g, b, _ := img.At(1, 1).RGBA()
	if (r>>8) != 0 || (g>>8) != 0xFF || (b>>8) != 0 {
		t.Errorf("нижний правый: получено RGB(%d,%d,%d), ожидался зелёный", r>>8, g>>8, b>>8)
	}
}

func TestDibToImageОтклоняетМусор(t *testing.T) {
	cases := map[string][]byte{
		"пустой":              {},
		"обрезанный заголовок": make([]byte, 20),
		"нет пикселей":        buildDIB(2, 2, 32, nil),
	}
	for name, data := range cases {
		if _, err := dibToImage(data); err == nil {
			t.Errorf("%s: ожидалась ошибка, получено nil", name)
		}
	}

	// 8 бит на пиксель с палитрой не поддерживаем сознательно:
	// лучше не отправить, чем отправить кашу.
	if _, err := dibToImage(buildDIB(2, 2, 8, [][]byte{{1, 2}, {3, 4}})); err == nil {
		t.Error("8bpp: ожидался отказ")
	}
}

func TestCompareKeyСрезаетХвост(t *testing.T) {
	// Ровно этот случай и был петлёй: wl-paste срезает хвостовой перевод
	// строки, буфер Windows его сохраняет — один и тот же текст выглядел
	// для двух узлов разным и бесконечно ездил туда-обратно.
	same := []string{"ssh recca-vps", "ssh recca-vps\n", "ssh recca-vps\r\n", "ssh recca-vps  "}
	first := CompareKey(same[0])
	for _, s := range same[1:] {
		if CompareKey(s) != first {
			t.Errorf("CompareKey(%q) = %q, ожидалось %q", s, CompareKey(s), first)
		}
	}
	if CompareKey("один") == CompareKey("два") {
		t.Error("разный текст не должен давать одинаковый ключ")
	}
	// Внутренние переводы строк — часть содержимого, их трогать нельзя.
	if CompareKey("a\nb") != "a\nb" {
		t.Errorf("внутренний перевод строки потерян: %q", CompareKey("a\nb"))
	}
}
