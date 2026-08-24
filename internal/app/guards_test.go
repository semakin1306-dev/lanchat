package app

import (
	"strings"
	"testing"
	"time"
)

func TestPlausibleTextПропускаетЖивойТекст(t *testing.T) {
	good := []string{
		"привет",
		"https://recca.ru/店?a=1",
		"ssh recca-vps \"cd /var/www/recca && ./deploy.sh\"",
		"{\n  \"key\": \"value\"\n}",
		"строка\tс\tтабами\nи переводами\r\n",
		strings.Repeat("длинный текст ", 5000),
		"🙂 эмодзи тоже текст",
	}
	for _, s := range good {
		if !plausibleText(s) {
			t.Errorf("отвергнут живой текст: %.40q", s)
		}
	}
}

func TestPlausibleTextОтсекаетДвоичное(t *testing.T) {
	// Именно это и улетало вместо скриншота: байты PNG, прочитанные как
	// текст. На другой стороне они мутировали при записи в буфер, читались
	// обратно уже другими и уезжали назад — отсюда мигание окна.
	pngHeader := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x03\x84\x00\x00\x02\x1c\x08\x06"

	bad := map[string]string{
		"пусто":            "",
		"заголовок PNG":    pngHeader,
		"нулевые байты":    "текст\x00\x00\x00ещё",
		"поток управляющих": strings.Repeat("\x01\x02\x03\x04", 50),
		"символы замены":   strings.Repeat("�", 40),
	}
	for name, s := range bad {
		if plausibleText(s) {
			t.Errorf("%s: пропущено как текст", name)
		}
	}
}

func TestPlausibleTextДопускаетРедкиеУправляющие(t *testing.T) {
	// Экранированный вывод консоли — всё ещё текст, который человек
	// осмысленно копирует. Порог 5% его не задевает.
	s := strings.Repeat("обычный текст строки\n", 20) + "\x1b[31m"
	if !plausibleText(s) {
		t.Error("текст с одиночной ESC-последовательностью отвергнут")
	}
}

func TestAllowAutoSendДержитПотолок(t *testing.T) {
	a := &App{}

	for i := 0; i < autoSendLimit; i++ {
		if !a.allowAutoSend() {
			t.Fatalf("отправка %d отклонена, а лимит %d", i+1, autoSendLimit)
		}
	}
	if a.allowAutoSend() {
		t.Error("лимит не сработал: предохранитель от петли не держит")
	}

	// Окно уехало — счётчик обязан обнулиться, иначе один всплеск глушил бы
	// автосинк навсегда.
	a.mu.Lock()
	for i := range a.autoSends {
		a.autoSends[i] = time.Now().Add(-autoSendWindow - time.Second)
	}
	a.mu.Unlock()

	if !a.allowAutoSend() {
		t.Error("после истечения окна отправка должна снова проходить")
	}
}
