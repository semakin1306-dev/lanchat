//go:build !windows

package platform

import "os"

// RedirectPanics под Linux и macOS не нужен: там сборка консольная, а узел
// живёт под systemd или launchd, которые сами перехватывают аварийный вывод
// в свой журнал. Функция существует ради общего вызова из main.
func RedirectPanics(f *os.File) error { return nil }
