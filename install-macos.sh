#!/usr/bin/env bash
# Установка LanChat на macOS.
#
#   bash install-macos.sh              установить или обновить
#   bash install-macos.sh --uninstall  удалить
#
# ⚠️ Сборка под macOS НЕ проверялась на живом Mac. Синхронизируется ТЕКСТ
# буфера обмена; картинки и файлы отправляются перетаскиванием в окно чата.
# Иконки в строке меню нет: для неё нужен cgo и сборка на самом Mac.

set -uo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
BIN_DST="$HOME/.local/bin/lanchat"
AGENT="$HOME/Library/LaunchAgents/ru.lanchat.agent.plist"

say()  { printf '\033[36m==\033[0m %s\n' "$1"; }
ok()   { printf '\033[32mOK\033[0m %s\n' "$1"; }
warn() { printf '\033[33m!!\033[0m %s\n' "$1"; }

if [ "${1:-}" = "--uninstall" ]; then
    say "останавливаю и убираю автозапуск"
    launchctl unload "$AGENT" 2>/dev/null
    rm -f "$AGENT" && ok "убран $AGENT"
    pkill -x lanchat 2>/dev/null
    rm -f "$BIN_DST" && ok "убран $BIN_DST"
    echo
    echo "Настройки оставлены: ~/Library/Application Support/lanchat"
    echo "Убрать и их:  rm -rf ~/Library/Application\\ Support/lanchat"
    exit 0
fi

# --- 1. выбор бинарника под архитектуру
case "$(uname -m)" in
    arm64)  SRC="$HERE/lanchat-macos-arm64"; ARCH="Apple Silicon" ;;
    x86_64) SRC="$HERE/lanchat-macos-amd64"; ARCH="Intel" ;;
    *)      warn "неизвестная архитектура: $(uname -m)"; exit 1 ;;
esac
# Явно указанный путь важнее автоопределения.
if [ -n "${1:-}" ]; then SRC="$1"; fi

if [ ! -f "$SRC" ]; then
    warn "не нашёл бинарник: $SRC"
    echo "   Нужен файл для вашей архитектуры ($ARCH)."
    echo "   Или укажите путь явно:  bash install-macos.sh /путь/к/lanchat-macos-arm64"
    exit 1
fi
say "архитектура: $ARCH"

# --- 2. карантин Gatekeeper
# Скачанный из интернета неподписанный бинарник macOS запускать откажется,
# причём сообщение говорит про «повреждённый файл», а не про подпись.
if xattr -p com.apple.quarantine "$SRC" >/dev/null 2>&1; then
    say "снимаю карантин Gatekeeper"
    xattr -d com.apple.quarantine "$SRC" 2>/dev/null && ok "снят"
fi

# --- 3. остановка перед подменой
# Работающий процесс держит старый inode и продолжает крутить прежний код.
if launchctl list 2>/dev/null | grep -q ru.lanchat.agent; then
    say "останавливаю работающую службу"
    launchctl unload "$AGENT" 2>/dev/null
fi
pkill -x lanchat 2>/dev/null

# --- 4. установка
say "ставлю в $BIN_DST"
mkdir -p "$HOME/.local/bin"
install -m 755 "$SRC" "$BIN_DST"
xattr -d com.apple.quarantine "$BIN_DST" 2>/dev/null
ok "версия: $("$BIN_DST" -version 2>/dev/null || echo '(не запустился — см. ниже)')"

case ":$PATH:" in
    *":$HOME/.local/bin:"*) ;;
    *) warn "~/.local/bin не в PATH — команда 'lanchat' не найдётся"
       echo "   Добавьте:  echo 'export PATH=\"\$HOME/.local/bin:\$PATH\"' >> ~/.zshrc" ;;
esac

# --- 5. автозапуск через LaunchAgent
say "завожу автозапуск"
"$BIN_DST" -install >/dev/null 2>&1
sleep 1
if pgrep -x lanchat >/dev/null 2>&1; then
    ok "узел запущен и будет стартовать при входе в систему"
else
    warn "узел не поднялся"
    echo "   Журнал:  cat ~/Library/Application\\ Support/lanchat/lanchat.log"
    echo "   Если macOS ругается на неподписанную программу — откройте её"
    echo "   один раз через Finder: правый клик по файлу → «Открыть»."
fi

# --- 6. брандмауэр
if /usr/libexec/ApplicationFirewall/socketfilterfw --getglobalstate 2>/dev/null | grep -q enabled; then
    warn "включён брандмауэр macOS — при первом обмене разрешите входящие"
    echo "   Системные настройки → Сеть → Брандмауэр → Параметры → добавить lanchat"
fi

CODE="$("$BIN_DST" -code 2>/dev/null | sed -n 's/^Код сети: //p')"
cat <<EOF

────────────────────────────────────────────────
Окно чата:   http://127.0.0.1:8848/
Открыть:     lanchat
Остановить:  launchctl unload $AGENT
             либо кнопка «Выход» в настройках окна чата

Код сети этого компьютера:
    ${CODE:-см. lanchat -code}

ВАЖНО: код должен СОВПАДАТЬ на всех компьютерах.

Ограничения сборки под macOS:
  · синхронизируется только ТЕКСТ буфера;
    картинки и файлы — перетаскиванием в окно чата;
  · иконки в строке меню нет (нужен cgo и сборка на Mac);
  · сборка не проверялась на живом Mac — если что-то не так,
    журнал: ~/Library/Application Support/lanchat/lanchat.log
────────────────────────────────────────────────
EOF
