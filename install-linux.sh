#!/usr/bin/env bash
# Установка LanChat на Ubuntu.
#
# Положите рядом с этим скриптом файл lanchat-linux-amd64 и запустите:
#     bash install-linux.sh              установить или обновить
#     bash install-linux.sh --clean      снести старое начисто и поставить заново
#
# Скрипт ставит бинарник в ~/.local/bin, заводит systemd-юнит (узел живёт
# в фоне и переживает закрытие терминала) и ярлык в меню приложений.

set -euo pipefail

HERE="$(dirname "$(readlink -f "$0")")"

CLEAN=0
if [ "${1:-}" = "--clean" ]; then CLEAN=1; shift; fi

BIN_SRC="${1:-$HERE/lanchat-linux-amd64}"
BIN_DST="$HOME/.local/bin/lanchat"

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

say "ставлю в $BIN_DST"
mkdir -p "$HOME/.local/bin"
install -m 755 "$BIN_SRC" "$BIN_DST"
ok "готово, версия: $("$BIN_DST" -version)"

case ":$PATH:" in
    *":$HOME/.local/bin:"*) ;;
    *) warn "~/.local/bin не в PATH — команда 'lanchat' не найдётся"
       echo "   Добавьте:  echo 'export PATH=\"\$HOME/.local/bin:\$PATH\"' >> ~/.bashrc" ;;
esac

# --- 3. systemd + ярлык
say "завожу автозапуск и ярлык"
"$BIN_DST" -install >/dev/null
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
cat <<EOF

────────────────────────────────────────────────
Окно чата:   http://127.0.0.1:8848/
Открыть:     lanchat        (или ярлык LanChat в меню приложений)
Остановить:  systemctl --user stop lanchat

Код сети этого компьютера:
    ${CODE:-см. lanchat -code}

ВАЖНО: код должен СОВПАДАТЬ на обоих компьютерах.
Скопируйте код с Windows-ПК (трей → «Скопировать код сети»)
и вставьте здесь: окно чата → ⚙️ → «Код сети» → Сохранить.
────────────────────────────────────────────────
EOF
