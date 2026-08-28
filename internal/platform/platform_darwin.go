//go:build darwin

package platform

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// Файл отделён от Linux-версии, а не сделан общим «юниксовым»: автозапуск и
// открытие окна на macOS устроены иначе (LaunchAgent вместо .desktop,
// `open` вместо `xdg-open`), и попытка свести их в один файл дала бы
// сплошные проверки GOOS вместо понятного кода.
//
// ⚠️ Ни одна строка этого файла не проверялась на живом Mac.

// Tell печатает сообщение в терминал — сборка под macOS консольная.
func Tell(title, text string) {
	fmt.Println(text)
}

// ReopenIsSafe: можно ли звать OpenChat, когда окно уже открыто.
//
// Под macOS своего окна пока нет, а браузер на повторный запуск открывает
// вторую копию. Значит нет.
func ReopenIsSafe() bool { return false }

// OpenChat открывает окно чата. Chrome/Edge в режиме --app дают окно без
// вкладок; если их нет, отдаём URL системе — откроется браузером по
// умолчанию, включая Safari.
func OpenChat(url string) error {
	for _, app := range []string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
		"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
	} {
		if _, err := os.Stat(app); err != nil {
			continue
		}
		cmd := exec.Command(app, "--app="+url, "--window-size=520,760")
		if err := cmd.Start(); err == nil {
			go cmd.Wait()
			return nil
		}
	}
	return exec.Command("open", url).Start()
}

// Reveal показывает файл в Finder, подсвечивая его в папке.
func Reveal(path string) error {
	if path == "" {
		return nil
	}
	return exec.Command("open", "-R", path).Start()
}

func OpenFolder(path string) error {
	return exec.Command("open", path).Start()
}

const agentLabel = "ru.lanchat.agent"

func agentPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", agentLabel+".plist")
}

func AutostartEnabled() bool {
	_, err := os.Stat(agentPath())
	return err == nil
}

// SetAutostart пишет LaunchAgent в ~/Library/LaunchAgents — это
// пользовательский автозапуск macOS, права root не нужны.
//
// RunAtLoad поднимает узел при входе в систему, KeepAlive возвращает его
// после падения. Плюс launchctl нужно попросить перечитать файл, иначе
// изменение подхватится только к следующему входу.
func SetAutostart(on bool) error {
	path := agentPath()
	if !on {
		exec.Command("launchctl", "unload", path).Run()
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
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>-background</string>
  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ProcessType</key><string>Interactive</string>
</dict>
</plist>
`, agentLabel, exe)

	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		return err
	}
	// Перезагружаем агент: без этого новый plist подхватится только к
	// следующему входу в систему.
	exec.Command("launchctl", "unload", path).Run()
	return exec.Command("launchctl", "load", path).Run()
}

// InstallDesktopIntegration — парная к Linux-версии: ставит автозапуск и
// печатает, что делать дальше.
func InstallDesktopIntegration() (string, error) {
	if err := SetAutostart(true); err != nil {
		return "", err
	}
	return fmt.Sprintf(`создано:
  %s

узел поднят и будет стартовать при входе в систему.

управление:
  launchctl unload %s     остановить
  launchctl load %s       запустить

окно чата: откройте http://127.0.0.1:8848/ либо запустите lanchat ещё раз`,
		agentPath(), agentPath(), agentPath()), nil
}
