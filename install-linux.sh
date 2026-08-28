#!/usr/bin/env bash
# Установка LanChat на Ubuntu.
#
# Положите рядом с этим скриптом файл lanchat-linux-amd64 и запустите:
#     bash install-linux.sh              установить или обновить
#     bash install-linux.sh --clean      снести старое начисто и поставить заново
#
# Скрипт ставит бинарник в ~/.local/bin, заводит systemd-юнит (узел живёт
# в фоне и переживает закрытие терминала) и ярлык в меню приложений.
#
# Устройство после установки:
#
#   ~/.local/bin/lanchat       ядро: сеть, буфер, лента. Работает всегда
#   ~/.local/bin/lanchat-gtk   окно чата на GTK. Живёт, только пока открыто
#
# Окно ставится, только если в системе есть GTK 4 для Python. Без него ядро
# откроет чат в браузере — работать будет, но памяти уйдёт втрое больше.

set -euo pipefail

HERE="$(dirname "$(readlink -f "$0")")"

CLEAN=0
if [ "${1:-}" = "--clean" ]; then CLEAN=1; shift; fi

BIN_SRC="${1:-$HERE/lanchat-linux-amd64}"
BIN_DST="$HOME/.local/bin/lanchat"
GUI_DST="$HOME/.local/bin/lanchat-gtk"

# Клиент лежит рядом со скриптом (так его кладёт сборка) либо в дереве
# исходников, если скрипт запускают прямо из репозитория.
GUI_SRC=""
for c in "$HERE/lanchat-gtk" "$HERE/clients/linux/lanchat-gtk"; do
    [ -f "$c" ] && { GUI_SRC="$c"; break; }
done

say()  { printf '\033[36m==\033[0m %s\n' "$1"; }
warn() { printf '\033[33m!!\033[0m %s\n' "$1"; }
ok()   { printf '\033[32mOK\033[0m %s\n' "$1"; }

if [ ! -f "$BIN_SRC" ]; then
    warn "не нашёл бинарник: $BIN_SRC"
    echo "   Укажите путь явно:  bash install-linux.sh /путь/к/lanchat-linux-amd64"
    exit 1
fi

# --- 0. чистая переустановка по запросу
# Настройки при этом сохраняются: код сети остаётся прежним, и заново
# сводить компьютеры не придётся.
if [ "$CLEAN" = "1" ]; then
    if [ -f "$HERE/uninstall-linux.sh" ]; then
        say "сношу прежнюю установку (настройки сохраняю)"
        bash "$HERE/uninstall-linux.sh" || true
        echo
    else
        warn "uninstall-linux.sh не найден рядом — ставлю поверх"
    fi
fi

# --- 1. буфер обмена
say "проверяю доступ к буферу обмена"
if [ -n "${WAYLAND_DISPLAY:-}" ]; then
    NEED=wl-clipboard; HAVE=wl-copy; SESSION=Wayland
else
    NEED=xclip;        HAVE=xclip;   SESSION=X11
fi
if command -v "$HAVE" >/dev/null 2>&1; then
    ok "сессия $SESSION, $HAVE на месте"
else
    warn "сессия $SESSION, но $HAVE не установлен — чат будет работать, буфер нет"
    echo "   Поставьте:  sudo apt install -y wl-clipboard xclip"
    read -r -p "   Установить сейчас? [y/N] " a
    [[ "$a" =~ ^[Yy]$ ]] && sudo apt install -y wl-clipboard xclip
fi

# --- 2. бинарник
# Останавливаем ДО подмены файла. Запущенный процесс держит старый inode и
# продолжает крутить прежний код, а `systemctl enable --now` уже активную
# службу не перезапускает — повторный запуск скрипта молча оставлял бы
# старую версию работать.
if systemctl --user is-active --quiet lanchat 2>/dev/null; then
    say "останавливаю работающую службу перед обновлением"
    systemctl --user stop lanchat
fi
pkill -x lanchat 2>/dev/null || true
# Открытое окно держит прежнюю версию клиента; имя процесса при этом —
# python3, поэтому ищем по строке запуска, а не по имени.
pkill -f "$HOME/.local/bin/lanchat-gtk" 2>/dev/null || true

say "ставлю в $BIN_DST"
mkdir -p "$HOME/.local/bin"
install -m 755 "$BIN_SRC" "$BIN_DST"
ok "готово, версия: $("$BIN_DST" -version)"

# --- 2а. окно чата
#
# Ставим ТОЛЬКО при работающем GTK: ядро считает наличие файла достаточным
# основанием запускать его вместо браузера, и клиент, который не стартует,
# оставил бы человека вообще без окна.
say "проверяю GTK 4 для Python"
if [ -z "$GUI_SRC" ]; then
    warn "клиент lanchat-gtk не найден рядом — окно будет открываться в браузере"
elif python3 -c "import gi; gi.require_version('Gtk','4.0'); from gi.repository import Gtk" 2>/dev/null; then
    install -m 755 "$GUI_SRC" "$GUI_DST"
    ok "окно чата поставлено: $GUI_DST"
else
    warn "GTK 4 для Python не найден — своё окно поставить не могу"
    echo "   Поставьте:  sudo apt install -y python3-gi gir1.2-gtk-4.0"
    read -r -p "   Установить сейчас? [y/N] " a
    if [[ "$a" =~ ^[Yy]$ ]] && sudo apt install -y python3-gi gir1.2-gtk-4.0; then
        install -m 755 "$GUI_SRC" "$GUI_DST"
        ok "окно чата поставлено: $GUI_DST"
    else
        rm -f "$GUI_DST"
        warn "чат будет открываться в браузере (памяти уйдёт втрое больше)"
    fi
fi

case ":$PATH:" in
    *":$HOME/.local/bin:"*) ;;
    *) warn "~/.local/bin не в PATH — команда 'lanchat' не найдётся"
       echo "   Добавьте:  echo 'export PATH=\"\$HOME/.local/bin:\$PATH\"' >> ~/.bashrc" ;;
esac

# --- 3. systemd + ярлык
say "завожу автозапуск и ярлык"
"$BIN_DST" -install >/dev/null
# Ярлык переименован (ru.recca.LanChat.desktop): по имени файла GNOME
# сопоставляет окно с приложением и рисует ему имя и иконку. Без обновления
# базы новый ярлык может не появиться в меню до перелогина.
command -v update-desktop-database >/dev/null 2>&1 && \
    update-desktop-database "$HOME/.local/share/applications" 2>/dev/null || true
# daemon-reload обязателен: -install перезаписал unit-файл, и без
# перечитывания systemd ругается «unit file changed on disk».
systemctl --user daemon-reload
systemctl --user enable lanchat >/dev/null 2>&1 || true
# restart, а не `enable --now`: работает и на первой установке, и на
# обновлении уже запущенной службы.
systemctl --user restart lanchat
sleep 1

if systemctl --user is-active --quiet lanchat; then
    ok "узел запущен (версия $("$BIN_DST" -version)) и будет стартовать при входе"
else
    warn "узел не поднялся, смотрите:  journalctl --user -u lanchat -n 30"
fi

# --- 4. брандмауэр
if command -v ufw >/dev/null 2>&1 && sudo ufw status 2>/dev/null | grep -q "Status: active"; then
    say "ufw включён — открываю порты"
    sudo ufw allow 8849/tcp comment "LanChat обмен" >/dev/null
    sudo ufw allow 45888/udp comment "LanChat поиск" >/dev/null
    ok "TCP 8849 и UDP 45888 открыты"
fi

# --- 5. что дальше
CODE="$("$BIN_DST" -code 2>/dev/null | sed -n 's/^Код сети: //p')"
if [ -x "$GUI_DST" ]; then
    WINDOW="своё окно GTK (закрывается вместе со своей памятью)"
else
    WINDOW="браузер, http://127.0.0.1:8848/"
fi
cat <<EOF

────────────────────────────────────────────────
Окно чата:   $WINDOW
Открыть:     lanchat        (или ярлык LanChat в меню приложений)
Остановить:  systemctl --user stop lanchat

Код сети этого компьютера:
    ${CODE:-см. lanchat -code}

ВАЖНО: код должен СОВПАДАТЬ на обоих компьютерах.
Скопируйте код с Windows-ПК (трей → «Скопировать код сети»)
и вставьте здесь: окно чата → ⚙️ → «Код сети» → Сохранить.
────────────────────────────────────────────────
EOF
