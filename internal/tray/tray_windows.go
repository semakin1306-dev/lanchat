//go:build windows

// Package tray — иконка в системном трее (Windows).
//
// На Linux трея у GNOME по умолчанию нет, поэтому там собирается заглушка
// из tray_other.go, а роль «фичульки в трее» играет автозапуск + ярлык.
package tray

import (
	_ "embed"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"fyne.io/systray"

	"lanchat/internal/app"
	"lanchat/internal/clip"
	"lanchat/internal/platform"
)

//go:embed tray.ico
var iconICO []byte

// Run блокирует вызывающую горутину до выхода из программы.
func Run(a *app.App, chatURL string) {
	systray.Run(func() { onReady(a, chatURL) }, func() { a.Stop() })
}

// Quit просит приложение завершиться штатно.
//
// Нужен, чтобы завершение можно было запросить ИЗВНЕ — установщику,
// кнопке в окне чата. Принудительное снятие процесса не даёт отправить
// Windows NIM_DELETE, и иконка остаётся в трее «призраком» до наведения
// мыши; systray.Quit() этот путь проходит целиком.
func Quit() { systray.Quit() }

func onReady(a *app.App, chatURL string) {
	systray.SetIcon(iconICO)
	systray.SetTitle("LanChat")
	systray.SetTooltip("LanChat — поиск соседей…")

	mOpen := systray.AddMenuItem("Открыть чат", "Окно переписки и файлов")
	systray.AddSeparator()

	st := a.State()
	mAuto := systray.AddMenuItemCheckbox("Автосинк буфера",
		"Скопировал здесь — появилось в буфере там", st.AutoSync)
	mPush := systray.AddMenuItem("Отправить буфер сейчас",
		"Разово отправить содержимое буфера, не включая автосинк")
	mPull := systray.AddMenuItem("Забрать последнее в буфер",
		"Положить в буфер последнее текстовое сообщение из чата")
	systray.AddSeparator()

	mStart := systray.AddMenuItemCheckbox("Запускать с Windows",
		"Автозагрузка для текущего пользователя", platform.AutostartEnabled())
	mSecret := systray.AddMenuItem("Скопировать код сети",
		"Вставьте этот код в настройках на втором компьютере")
	systray.AddSeparator()
	mQuit := systray.AddMenuItem("Выход", "Закрыть LanChat")

	go tooltipLoop(a)
	go quitOnSignal()

	go func() {
		for {
			select {
			case <-mOpen.ClickedCh:
				// Окно уже открыто — второе не поднимаем. Открытое окно
				// держит поток событий, поэтому его видно по числу
				// подписчиков; иначе каждый щелчок давал бы ещё одну копию
				// на сотню мегабайт.
				if n := a.Hub.Subscribers(); n > 0 {
					log.Printf("окно чата уже открыто (%d) — второе не открываю", n)
					continue
				}
				if err := platform.OpenChat(chatURL); err != nil {
					log.Printf("не удалось открыть окно чата: %v", err)
				}

			case <-mAuto.ClickedCh:
				on := !mAuto.Checked()
				a.SetAutoSync(on)
				setChecked(mAuto, on)

			case <-mPush.ClickedCh:
				if _, n, err := a.SendClipboard(); err != nil {
					log.Printf("отправка буфера: %v", err)
				} else {
					log.Printf("буфер отправлен на %d узл(ов)", n)
				}

			case <-mPull.ClickedCh:
				m, ok := a.Hub.LastText()
				if !ok {
					log.Print("в ленте пока нет текстовых сообщений")
					continue
				}
				if err := a.ApplyMessage(m.ID); err != nil {
					log.Printf("не удалось положить в буфер: %v", err)
				}

			case <-mStart.ClickedCh:
				on := !mStart.Checked()
				if err := platform.SetAutostart(on); err != nil {
					log.Printf("автозапуск: %v", err)
					continue
				}
				setChecked(mStart, platform.AutostartEnabled())

			case <-mSecret.ClickedCh:
				if err := clip.Write(a.Cfg.SecretValue()); err != nil {
					log.Printf("код сети в буфер: %v", err)
				}

			case <-mQuit.ClickedCh:
				systray.Quit()
				return
			}
		}
	}()
}

// quitOnSignal доводит завершение до systray.Quit(), чтобы иконка успела
// сказать Windows NIM_DELETE.
//
// Windows не убирает иконку из трея сама: она висит «призраком», пока
// Explorer не опросит владельца — а это происходит лениво, при наведении
// мыши. Отсюда и вереница одинаковых иконок, исчезающих под курсором.
// Помогает не всегда: taskkill /F и Stop-Process -Force — это
// TerminateProcess, при котором процессу не дают ни байта на уборку.
// Здесь закрыт весь остальной набор: Ctrl+C, taskkill без /F, выход из
// системы и завершение работы.
func quitOnSignal() {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	systray.Quit()
}

func setChecked(mi *systray.MenuItem, on bool) {
	if on {
		mi.Check()
	} else {
		mi.Uncheck()
	}
}

// tooltipLoop держит подсказку иконки актуальной: сколько узлов онлайн и
// включён ли автосинк. Это единственный статус, видимый без открытия окна.
func tooltipLoop(a *app.App) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for range t.C {
		n := a.OnlineCount()
		mode := "автосинк выкл."
		if a.Cfg.AutoSyncValue() {
			mode = "автосинк вкл."
		}
		if n == 0 {
			systray.SetTooltip(fmt.Sprintf("LanChat — никого не видно, %s", mode))
			continue
		}
		systray.SetTooltip(fmt.Sprintf("LanChat — на связи: %d, %s", n, mode))
	}
}
