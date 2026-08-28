//go:build linux

package platform

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// Tell печатает сообщение в терминал — под Linux сборка консольная,
// подпорки вроде AttachConsole не нужны.
func Tell(title, text string) {
	fmt.Println(text)
}

// clientName — окно чата на GTK. Ставится рядом с ядром, отдельным именем:
// одна папка, но разные файлы, и путать их незачем.
const clientName = "lanchat-gtk"

// nativeClientPath возвращает путь к окну на GTK или пустую строку.
//
// Установщик кладёт клиента только тогда, когда GTK 4 для Python на месте,
// поэтому наличие файла и означает «его можно запускать». Проверять GTK
// отсюда было бы дороже и всё равно ненадёжно: ядро может работать службой,
// у которой другое окружение.
func nativeClientPath() string {
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), clientName))
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".local", "bin", clientName))
	}
	if p, err := exec.LookPath(clientName); err == nil {
		candidates = append(candidates, p)
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// ReopenIsSafe: можно ли звать OpenChat, когда окно уже открыто.
//
// Под Linux — да, если стоит клиент на GTK: он единственный экземпляр по
// построению (GApplication), и повторный запуск не создаёт второе окно, а
// поднимает уже открытое. Это заодно чинит щелчок по ярлыку, когда окно
// просто оказалось за другими окнами. Браузерный запасной путь такого не
// умеет, поэтому без клиента ответ отрицательный.
func ReopenIsSafe() bool { return nativeClientPath() != "" }

// OpenChat открывает окно чата. Сначала — своё окно на GTK; если его нет,
// Chromium-браузеры в режиме --app дают окно без вкладок, что ближе всего
// к «отдельному приложению» без Electron.
func OpenChat(url string) error {
	if client := nativeClientPath(); client != "" {
		cmd := exec.Command(client)
		// Новый сеанс: ядро часто работает службой systemd, и без отрыва
		// окно попало бы в её cgroup — остановка службы убивала бы окно, а
		// перезапуск ядра закрывал бы чат прямо под руками.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err == nil {
			go cmd.Wait()
			return nil
		}
	}
	for _, exe := range []string{
		"google-chrome", "google-chrome-stable", "chromium", "chromium-browser",
		"brave-browser", "microsoft-edge",
	} {
		if path, err := exec.LookPath(exe); err == nil {
			// --class задаёт WM_CLASS окна. Без него GNOME показывает окно
			// чата в доке как безымянное окно Chromium; с ним оно
			// сопоставляется с lanchat.desktop (StartupWMClass) и получает
			// имя LanChat и нашу иконку. Системного трея в GNOME нет, так
			// что это и есть «иконка приложения» на Linux.
			cmd := exec.Command(path, "--app="+url, "--window-size=520,760",
				"--class="+appID, "--name="+appID)
			if err := cmd.Start(); err == nil {
				go cmd.Wait()
				return nil
			}
		}
	}
	cmd := exec.Command("xdg-open", url)
	return cmd.Start()
}

// Reveal под Linux открывает каталог с файлом: единого способа подсветить
// конкретный файл во всех файловых менеджерах нет.
func Reveal(path string) error {
	if path == "" {
		return nil
	}
	return OpenFolder(filepath.Dir(path))
}

func OpenFolder(path string) error {
	return exec.Command("xdg-open", path).Start()
}

//go:embed lanchat.png
var iconPNG []byte

// iconName — то, что попадает в строку Icon= файлов .desktop. Без неё
// GNOME рисует шестерёнку: имя иконки он ищет в темах hicolor.
const iconName = "lanchat"

// appID связывает окно чата с ярлыком, и обе ветки сразу.
//
// Окно на GTK объявляет его своим application_id, а GNOME ищет ярлык с тем
// же именем файла — отсюда обратно-доменная форма и точное совпадение с
// именем .desktop. Браузерный запасной путь запускается с --class=appID,
// и то же значение стоит в StartupWMClass для X11. Без этого окно висит в
// доке безымянным окном Chromium с шестерёнкой вместо иконки.
const appID = "ru.recca.LanChat"

// desktopFile — имя ярлыка. Обязано совпадать с appID: по нему GNOME
// сопоставляет окно с приложением.
const desktopFile = appID + ".desktop"

// legacyDesktopFile — как ярлык звался до появления окна на GTK. Удаляется
// при установке: иначе в меню приложений оказалось бы два LanChat.
const legacyDesktopFile = "lanchat.desktop"

// InstallIcon кладёт PNG в пользовательскую тему hicolor и обновляет кеш.
// Возвращает имя, которое надо писать в Icon=, — либо абсолютный путь,
// если в тему положить не удалось.
func InstallIcon() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return iconName
	}
	dir := filepath.Join(home, ".local", "share", "icons", "hicolor", "256x256", "apps")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return iconName
	}
	path := filepath.Join(dir, iconName+".png")
	if err := os.WriteFile(path, iconPNG, 0o644); err != nil {
		return iconName
	}
	// Без обновления кеша GNOME может не увидеть иконку до перелогина.
	// Утилиты может не быть — это не повод считать установку неудачной.
	if bin, err := exec.LookPath("gtk-update-icon-cache"); err == nil {
		exec.Command(bin, "-f", "-t", filepath.Join(home, ".local", "share", "icons", "hicolor")).Run()
	}
	return iconName
}

func autostartPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "autostart", "lanchat.desktop")
}

func AutostartEnabled() bool {
	_, err := os.Stat(autostartPath())
	return err == nil
}

// SetAutostart кладёт .desktop в ~/.config/autostart — работает и в GNOME,
// и в KDE, и не требует прав root в отличие от systemd-юнита уровня системы.
func SetAutostart(on bool) error {
	path := autostartPath()
	if !on {
		err := os.Remove(path)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// -background: при входе в систему окно чата не выскакивает.
	body := fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=LanChat
Comment=Обмен буфером и файлами между своими компьютерами
Exec=%s -background
Icon=%s
Terminal=false
X-GNOME-Autostart-enabled=true
`, exe, InstallIcon())
	return os.WriteFile(path, []byte(body), 0o644)
}

// InstallDesktopIntegration ставит и юнит, и ярлык — то, что на Windows
// заменяется одной галочкой в трее.
func InstallDesktopIntegration() (string, error) {
	unit, err := InstallService()
	if err != nil {
		return "", err
	}
	launcher, err := InstallLauncher()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`создано:
  %s
  %s

включить автозапуск и стартовать сейчас:
  systemctl --user daemon-reload
  systemctl --user enable --now lanchat

посмотреть журнал:
  journalctl --user -u lanchat -f`, unit, launcher), nil
}

// InstallLauncher кладёт ярлык в меню приложений.
//
// Exec намеренно без флагов: запуск без аргументов сам разбирается, что
// делать — узел уже работает, значит просто показать его окно; не работает —
// поднять и показать. С флагом -open ярлык на незапущенном узле молча
// падал бы с ошибкой в никуда: из меню приложений stderr никто не видит.
func InstallLauncher() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".local", "share", "applications")
	path := filepath.Join(dir, desktopFile)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	// Ярлык прошлых версий убираем здесь же: он указывает на то же ядро, и
	// оставленный рядом дал бы второй одинаковый пункт в меню приложений.
	os.Remove(filepath.Join(dir, legacyDesktopFile))

	body := fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=LanChat
Comment=Обмен буфером и файлами между своими компьютерами
Exec=%s
Icon=%s
Terminal=false
Categories=Network;Utility;
Keywords=буфер;clipboard;чат;файлы;
StartupWMClass=%s
`, exe, InstallIcon(), appID)
	return path, os.WriteFile(path, []byte(body), 0o644)
}

// InstallService пишет пользовательский systemd-юнит. Это замена трея на
// GNOME: узел живёт в фоне, перезапускается сам и стартует при входе.
func InstallService() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	home, _ := os.UserHomeDir()
	path := filepath.Join(home, ".config", "systemd", "user", "lanchat.service")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	body := fmt.Sprintf(`[Unit]
Description=LanChat — обмен буфером и файлами в локальной сети
After=graphical-session.target

[Service]
ExecStart=%s -background
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
`, exe)
	return path, os.WriteFile(path, []byte(body), 0o644)
}
