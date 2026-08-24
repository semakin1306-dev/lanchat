//go:build windows

// Package platform — то немногое, что у Windows и Linux устроено по-разному:
// как открыть окно чата, как показать файл в проводнике и как прописаться
// в автозапуск.
package platform

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

// Tell показывает короткое сообщение пользователю.
//
// Сборка идёт с -H=windowsgui, поэтому консоли у процесса нет и обычный
// Println уходит в никуда. Если программу запустили из терминала —
// прицепляемся к его консоли и пишем туда; если двойным кликом — окно.
func Tell(title, text string) {
	if attachParentConsole() {
		os.Stdout.WriteString(text + "\n")
		return
	}
	messageBox(title, text)
}

var consoleAttached bool

func attachParentConsole() bool {
	if consoleAttached {
		return true
	}
	const attachParentProcess = ^uintptr(0) // (DWORD)-1
	r, _, _ := syscall.NewLazyDLL("kernel32.dll").
		NewProc("AttachConsole").Call(attachParentProcess)
	if r == 0 {
		return false
	}
	out, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	os.Stdout, os.Stderr = out, out
	consoleAttached = true
	return true
}

func messageBox(title, text string) {
	t, err1 := syscall.UTF16PtrFromString(title)
	b, err2 := syscall.UTF16PtrFromString(text)
	if err1 != nil || err2 != nil {
		return
	}
	const mbIconInformation = 0x40
	syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(
		0, uintptr(unsafe.Pointer(b)), uintptr(unsafe.Pointer(t)), mbIconInformation)
}

// InstallDesktopIntegration существует ради общего интерфейса с Linux:
// на Windows роль ярлыка и юнита играют трей и ключ автозагрузки.
func InstallDesktopIntegration() (string, error) {
	return "", errors.New("на Windows не требуется — включите «Запускать с Windows» в меню трея")
}

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
const runValue = "LanChat"

// OpenChat открывает окно чата. Chrome/Edge в режиме --app дают окно без
// адресной строки и вкладок — оно выглядит как отдельная программа,
// а не как «ещё одна вкладка, которую я закрою и не замечу».
func OpenChat(url string) error {
	for _, exe := range chromiumPaths() {
		if _, err := os.Stat(exe); err == nil {
			cmd := exec.Command(exe, "--app="+url, "--window-size=520,760")
			cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
			if err := cmd.Start(); err == nil {
				go cmd.Wait() // не оставляем зомби-процесс
				return nil
			}
		}
	}
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}

func chromiumPaths() []string {
	var out []string
	for _, base := range []string{
		os.Getenv("ProgramFiles"),
		os.Getenv("ProgramFiles(x86)"),
		os.Getenv("LocalAppData"),
	} {
		if base == "" {
			continue
		}
		out = append(out,
			filepath.Join(base, `Google\Chrome\Application\chrome.exe`),
			filepath.Join(base, `Microsoft\Edge\Application\msedge.exe`),
		)
	}
	return out
}

// Reveal показывает файл в проводнике, подсвечивая его в папке.
func Reveal(path string) error {
	if path == "" {
		return nil
	}
	// explorer возвращает ненулевой код даже при успехе — ошибку не проверяем.
	exec.Command("explorer", "/select,"+filepath.Clean(path)).Start()
	return nil
}

func OpenFolder(path string) error {
	cmd := exec.Command("explorer", filepath.Clean(path))
	return cmd.Start()
}

func AutostartEnabled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetStringValue(runValue)
	return err == nil && v != ""
}

func SetAutostart(on bool) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !on {
		err := k.DeleteValue(runValue)
		if err != nil && err != registry.ErrNotExist {
			return err
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	// -background: при входе в систему окно чата не выскакивает,
	// узел просто садится в трей.
	return k.SetStringValue(runValue, `"`+exe+`" -background`)
}
