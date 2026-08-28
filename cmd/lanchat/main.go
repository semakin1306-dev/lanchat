// Команда lanchat — обмен буфером обмена и файлами между своими
// компьютерами в одной локальной сети.
//
// Один процесс на компьютер: узел ищет соседей UDP-широковещанием, держит
// peer-API на LAN-интерфейсе и окно чата на 127.0.0.1.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"

	"lanchat/internal/app"
	"lanchat/internal/config"
	"lanchat/internal/platform"
	"lanchat/internal/tray"
	"lanchat/internal/ui"
)

// version обязана расти при каждой сборке, которую куда-то копируют:
// иначе после обновления нечем проверить, что запустилось новое, а не
// осталось старое.
//
// 1.1.0 — картинки больше не читаются как текст, петля автосинка закрыта,
//         буфер Windows привязан к потоку.
// 1.1.1 — иконка трея убирается при завершении по сигналу; лента
//         доводится до самого низа.
// 1.2.0 — под Wayland опрос буфера заменён подпиской wl-paste --watch:
//         запуск внешней утилиты дважды в секунду заставлял GNOME Shell
//         пересчитывать раскладку дока, и панель приложений дёргалась.
// 1.2.1 — пока подписка жива, обращений к буферу по таймеру НЕТ ни одного
//         (в 1.2.0 оставался страховочный тикер, а он закрывал открытые
//         меню); при выключенном автосинке буфер не трогается вовсе;
//         число запусков внешних утилит видно в журнале.
// 1.3.0 — принимаемый файл виден СРАЗУ, с прогрессом: десять мегабайт идут
//         около минуты, и до этого получатель считал, что файл не пришёл.
//         Щелчок по ярлыку больше не открывает второе окно чата.
// 1.4.0 — сборки под macOS (arm64 + amd64) и Linux arm64. На macOS буфер
//         читается через pbpaste/pbcopy, синхронизируется только текст;
//         автозапуск — LaunchAgent. Живьём на Mac не проверялось.
// 1.5.0 — ядро умеет работать без интерфейса (-daemon) для нативных
//         клиентов; аварийный вывод среды выполнения уходит в журнал,
//         раньше падения не оставляли следа вообще.
// 1.6.0 — своё окно на GTK для Ubuntu вместо окна браузера. Ярлык
//         переименован в ru.recca.LanChat.desktop: GNOME сопоставляет окно
//         с приложением по имени файла, и без совпадения окно висело бы в
//         доке безымянным. Щелчок по ярлыку при открытом окне поднимает
//         его, а не молчит.
var version = "1.6.0"

func main() {
	var (
		background  = flag.Bool("background", false, "не открывать окно чата при запуске (режим автозагрузки)")
		openOnly    = flag.Bool("open", false, "открыть окно уже запущенного узла и выйти")
		showVersion = flag.Bool("version", false, "показать версию и выйти")
		showCode    = flag.Bool("code", false, "напечатать код сети и выйти")
		install     = flag.Bool("install", false, "Linux/macOS: поставить автозапуск и ярлык")
		daemon      = flag.Bool("daemon", false, "только ядро: без трея и без открытия окна (для нативного клиента)")
	)
	flag.Parse()

	if *showVersion {
		platform.Tell("LanChat", "lanchat "+version)
		return
	}
	if *install {
		out, err := platform.InstallDesktopIntegration()
		if err != nil {
			platform.Tell("LanChat", "не получилось: "+err.Error())
			os.Exit(1)
		}
		platform.Tell("LanChat", out)
		return
	}

	cfg, err := config.Load()
	if err != nil {
		fatal("не удалось прочитать настройки: %v", err)
	}
	if *showCode {
		platform.Tell("Код сети LanChat",
			"Код сети: "+cfg.SecretValue()+
				"\n\nВведите его в настройках LanChat на втором компьютере.")
		return
	}

	setupLog()

	// Второй запуск не поднимает второй узел: если порт уже отвечает нашим
	// же /api/ping, просто показываем окно первого экземпляра.
	uiPort := cfg.Get().UIPort
	if ui.Probe(uiPort) {
		url := fmt.Sprintf("http://127.0.0.1:%d/", uiPort)
		if !*background {
			// Решение принимает работающий узел: только он знает, открыто ли
			// уже окно. Иначе каждый щелчок по ярлыку давал бы ещё одну копию.
			opened, err := ui.RequestOpen(uiPort)
			if err != nil {
				platform.OpenChat(url) // старый узел без /api/open
			} else if !opened {
				log.Print("окно чата уже открыто — второе не открываю")
			}
		}
		if !*openOnly && *background {
			platform.Tell("LanChat", "LanChat уже запущен: "+url)
		}
		return
	}
	if *openOnly {
		fatal("LanChat не запущен — сначала запустите его без -open")
	}

	a, err := app.New()
	if err != nil {
		fatal("%v", err)
	}
	// Штатный выход по запросу извне: кнопка в окне чата и установщик.
	// Через него трей успевает убрать свою иконку.
	a.QuitFunc = tray.Quit
	if err := a.Start(); err != nil {
		fatal("не удалось запустить сетевую часть: %v", err)
	}

	port, err := ui.Start(a)
	if err != nil {
		fatal("не удалось открыть окно чата: %v", err)
	}
	a.UIPort = port
	url := fmt.Sprintf("http://127.0.0.1:%d/", port)

	log.Printf("LanChat %s: узел %q, обмен на порту %d, окно %s",
		version, cfg.NameValue(), a.PeerPort, url)
	log.Printf("код сети: %s (должен совпадать на всех компьютерах)", cfg.SecretValue())

	// Режим ядра: интерфейсом владеет нативный клиент, поэтому ни трея,
	// ни окна здесь быть не должно — иначе у пользователя окажется два трея
	// и два окна, спорящих за одно состояние.
	if *daemon {
		log.Print("режим ядра: трей и окно не поднимаются, интерфейс — за клиентом")
		runHeadless(a)
		return
	}

	if !*background {
		if err := platform.OpenChat(url); err != nil {
			log.Printf("не удалось открыть окно: %v (откройте %s вручную)", err, url)
		}
	}

	// Блокируется до выхода: на Windows — цикл трея, на Linux — ожидание сигнала.
	tray.Run(a, url)
}

// runHeadless держит процесс живым до сигнала или запроса на выход.
func runHeadless(a *app.App) {
	done := make(chan struct{})
	var once sync.Once
	a.QuitFunc = func() { once.Do(func() { close(done) }) }

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	select {
	case <-sig:
	case <-done:
	}
	a.Stop()
}

// setupLog переводит журнал в файл: сборка под Windows идёт с -H=windowsgui
// и консоли у процесса нет — иначе диагностика уходила бы в никуда.
func setupLog() {
	path := filepath.Join(config.Dir(), "lanchat.log")

	// Простейшая ротация: журнал вспомогательный, история за прошлый запуск
	// ценности не имеет, а расти без предела он не должен.
	if st, err := os.Stat(path); err == nil && st.Size() > 1<<20 {
		os.Remove(path)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	log.SetOutput(f)
	log.SetFlags(log.LstdFlags)

	// Стек паники пишется мимо пакета log — прямо в системный дескриптор
	// ошибок. Без этой строки падение не оставляет вообще никакого следа.
	if err := platform.RedirectPanics(f); err != nil {
		log.Printf("аварийный вывод не перенаправлен: %v — падения останутся невидимыми", err)
	}
}

// fatal обязан быть видимым: под -H=windowsgui молчаливый выход с кодом 1
// выглядит как «программа не запускается и ничего не говорит».
func fatal(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Print(msg)
	platform.Tell("LanChat — ошибка", msg+
		"\n\nПодробности: "+filepath.Join(config.Dir(), "lanchat.log"))
	os.Exit(1)
}
