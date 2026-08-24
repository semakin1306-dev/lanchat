//go:build !windows

package tray

import (
	"log"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"lanchat/internal/app"
)

// Run под Linux не рисует иконку в трее намеренно.
//
// В GNOME (умолчание Ubuntu) системного трея нет — нужна установка
// расширения AppIndicator, а сама поддержка требует cgo и libayatana.
// Иконка, которую пользователь не видит, хуже её отсутствия: она создаёт
// ложное «программа не запустилась». Поэтому здесь узел работает фоновым
// процессом, а «фичулькой» служат автозапуск и ярлык на окно чата.
func Run(a *app.App, chatURL string) {
	log.Printf("LanChat работает в фоне. Окно чата: %s", chatURL)
	log.Print("Остановить: Ctrl+C, systemctl --user stop lanchat, либо «Выход» в окне чата")

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	select {
	case <-sig:
	case <-quitCh:
	}
	a.Stop()
}

var quitCh = make(chan struct{})
var quitOnce sync.Once

// Quit просит приложение завершиться штатно. Под Linux трея нет, поэтому
// кнопка «Выход» в окне чата — единственный способ остановить узел, не
// вспоминая имя systemd-юнита.
func Quit() { quitOnce.Do(func() { close(quitCh) }) }
