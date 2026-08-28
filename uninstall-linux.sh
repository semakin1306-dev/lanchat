#!/usr/bin/env bash
# Полное удаление LanChat с Ubuntu.
#
#   bash uninstall-linux.sh            убрать программу, настройки оставить
#   bash uninstall-linux.sh --purge    убрать всё, включая код сети и историю
#
# Принятые файлы в ~/Downloads/LanChat не трогаются никогда: это ваши файлы,
# а не следы программы.

set -uo pipefail

PURGE=0
[ "${1:-}" = "--purge" ] && PURGE=1

say()  { printf '\033[36m==\033[0m %s\n' "$1"; }
gone() { printf '\033[32m--\033[0m убрано: %s\n' "$1"; }
skip() { printf '\033[90m..\033[0m нет:    %s\n' "$1"; }

drop() {
    if [ -e "$1" ]; then rm -rf "$1" && gone "$1"; else skip "$1"; fi
}

# --- 1. служба
say "останавливаю службу"
if systemctl --user list-unit-files lanchat.service >/dev/null 2>&1; then
    systemctl --user disable --now lanchat 2>/dev/null
    gone "служба lanchat (остановлена и снята с автозапуска)"
else
    skip "служба lanchat"
fi
# Процесс мог быть запущен руками, мимо systemd.
if pkill -x lanchat 2>/dev/null; then gone "запущенный процесс lanchat"; fi
# Окно чата — скрипт на Python, в списке процессов оно зовётся python3,
# поэтому ищем по строке запуска.
if pkill -f "$HOME/.local/bin/lanchat-gtk" 2>/dev/null; then gone "открытое окно чата"; fi

# --- 2. файлы автозапуска и ярлыки
say "убираю ярлыки и автозапуск"
drop "$HOME/.config/systemd/user/lanchat.service"
drop "$HOME/.config/autostart/lanchat.desktop"
drop "$HOME/.local/share/applications/ru.recca.LanChat.desktop"
# Имя ярлыка до появления окна на GTK.
drop "$HOME/.local/share/applications/lanchat.desktop"

# --- 3. иконка
say "убираю иконку"
drop "$HOME/.local/share/icons/hicolor/256x256/apps/lanchat.png"

# --- 4. бинарник
say "убираю программу"
drop "$HOME/.local/bin/lanchat"
drop "$HOME/.local/bin/lanchat-gtk"
# Копии, оставшиеся от ручной установки в других местах.
for extra in "$HOME/lanchat" "$HOME/Downloads/lanchat-linux-amd64" "$HOME/tools/lanchat/lanchat-linux-amd64"; do
    [ -e "$extra" ] && drop "$extra"
done

# --- 5. настройки
if [ "$PURGE" = "1" ]; then
    say "убираю настройки и историю (--purge)"
    drop "$HOME/.config/lanchat"
else
    say "настройки оставлены"
    echo "   $HOME/.config/lanchat  (код сети, история, журнал)"
    echo "   Убрать вместе со всем:  bash uninstall-linux.sh --purge"
fi

# --- 6. обновить кеши рабочего стола
systemctl --user daemon-reload 2>/dev/null
command -v update-desktop-database >/dev/null 2>&1 && \
    update-desktop-database "$HOME/.local/share/applications" 2>/dev/null
command -v gtk-update-icon-cache >/dev/null 2>&1 && \
    gtk-update-icon-cache -f -t "$HOME/.local/share/icons/hicolor" 2>/dev/null

# --- 7. что осталось
say "проверка"
LEFT=0
for p in "$HOME/.local/bin/lanchat" \
         "$HOME/.local/bin/lanchat-gtk" \
         "$HOME/.config/systemd/user/lanchat.service" \
         "$HOME/.config/autostart/lanchat.desktop" \
         "$HOME/.local/share/applications/lanchat.desktop" \
         "$HOME/.local/share/applications/ru.recca.LanChat.desktop" \
         "$HOME/.local/share/icons/hicolor/256x256/apps/lanchat.png"; do
    if [ -e "$p" ]; then printf '\033[33m!!\033[0m осталось: %s\n' "$p"; LEFT=1; fi
done
if pgrep -x lanchat >/dev/null 2>&1; then
    printf '\033[33m!!\033[0m процесс lanchat всё ещё запущен\n'; LEFT=1
fi

echo
if [ "$LEFT" = "0" ]; then
    printf '\033[32mLanChat удалён.\033[0m\n'
    echo "Иконка может ещё висеть в доке до перелогина — GNOME кеширует панель."
    if [ "$PURGE" = "0" ]; then
        echo "Настройки сохранены: повторная установка подхватит прежний код сети."
    fi
else
    printf '\033[33mОстались следы — см. список выше.\033[0m\n'
fi
