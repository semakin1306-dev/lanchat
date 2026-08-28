# Установка LanChat на Windows.
#
#   .\install-windows.ps1              установить или обновить
#   .\install-windows.ps1 -NoAutostart без прописки в автозагрузку
#   .\install-windows.ps1 -Uninstall   удалить
#
# Устройство после установки:
#
#   %LOCALAPPDATA%\LanChat\
#     LanChat.exe        окно чата (WPF). Живёт, только пока открыто
#     core\lanchat.exe   ядро: сеть, буфер, значок в трее. Работает всегда
#
# Почему так: окно стоит ~130 МБ, ядро — 15 МБ. Обмен буфером и приём
# файлов делает ядро, поэтому в покое программа занимает 15 МБ, а не 450,
# как окно браузера, которым это было раньше.
#
# ⚠️ Ядро и клиент НЕЛЬЗЯ класть в одну папку: lanchat.exe и LanChat.exe —
# для Windows одно и то же имя, и один файл затрёт другой. Ядро живёт в
# подпапке core\ именно поэтому.

param(
    [switch]$NoAutostart,
    [switch]$Uninstall
)

$ErrorActionPreference = "Stop"
Set-Location $PSScriptRoot

$Dest      = Join-Path $env:LOCALAPPDATA "LanChat"
$Client    = Join-Path $Dest "LanChat.exe"
$Core      = Join-Path $Dest "core\lanchat.exe"
$Ico       = Join-Path $Dest "lanchat.ico"
$RunKey    = "HKCU:\Software\Microsoft\Windows\CurrentVersion\Run"
$Desktop   = Join-Path ([Environment]::GetFolderPath("Desktop")) "LanChat.lnk"
$StartMenu = Join-Path ([Environment]::GetFolderPath("Programs")) "LanChat.lnk"

function Say($m)  { Write-Host "== $m" -ForegroundColor Cyan }
function Ok($m)   { Write-Host "OK $m" -ForegroundColor Green }
function Warn($m) { Write-Host "!! $m" -ForegroundColor Yellow }

# Ярлык ведёт на ОКНО: человек щёлкает по иконке, чтобы увидеть чат.
# Ядро окно поднимет само, если его ещё нет.
function New-Shortcut($path) {
    $sh = New-Object -ComObject WScript.Shell
    $lnk = $sh.CreateShortcut($path)
    $lnk.TargetPath       = $Client
    $lnk.WorkingDirectory = $Dest
    $lnk.IconLocation     = "$Ico,0"
    $lnk.Description      = "Обмен буфером обмена и файлами между своими компьютерами"
    $lnk.Save()
    [Runtime.InteropServices.Marshal]::ReleaseComObject($sh) | Out-Null
}

# Просим работающие процессы выйти штатно: принудительное снятие не даёт
# ядру отправить Windows NIM_DELETE, и значок остаётся в трее «призраком».
#
# Порядок важен и разный для окна и для ядра. Окно на /api/quit не реагирует
# вовсе — этот запрос адресован ядру, — поэтому раньше оно честно висело
# отведённые шесть секунд и снималось принудительно на каждой установке.
# Окну нужно системное «закройся» (CloseMainWindow), ядру — /api/quit.
function Stop-LanChat {
    if (-not (Get-Process lanchat, LanChat -ErrorAction SilentlyContinue)) { return }
    Say "прошу работающий экземпляр завершиться"

    # 1. Окно. Отличаем его от ядра по пути: имена файлов различаются только
    #    регистром, а Windows регистр не различает — по имени не разделить.
    $core = Join-Path $env:LOCALAPPDATA "LanChat\core\lanchat.exe"
    Get-Process lanchat, LanChat -ErrorAction SilentlyContinue |
        Where-Object { $_.Path -and $_.Path -ne $core } |
        ForEach-Object { $_.CloseMainWindow() | Out-Null }

    # 2. Ядро.
    try {
        Invoke-RestMethod "http://127.0.0.1:8848/api/quit" -Method Post `
            -Body "{}" -ContentType "application/json" -TimeoutSec 5 | Out-Null
    } catch { }

    for ($i = 0; $i -lt 30; $i++) {
        if (-not (Get-Process lanchat, LanChat -ErrorAction SilentlyContinue)) {
            Ok "вышли штатно"
            return
        }
        Start-Sleep -Milliseconds 200
    }
    Warn "не вышел за 6 с — снимаю принудительно (значок может повиснуть до наведения мыши)"
    Get-Process lanchat, LanChat -ErrorAction SilentlyContinue | Stop-Process -Force
    Start-Sleep -Milliseconds 500
}

if ($Uninstall) {
    Stop-LanChat
    foreach ($name in "LanChat", "LanChatDesktop") {
        if (Get-ItemProperty $RunKey -Name $name -ErrorAction SilentlyContinue) {
            Remove-ItemProperty $RunKey -Name $name
            Ok "автозапуск убран ($name)"
        }
    }
    foreach ($lnk in @($Desktop, $StartMenu)) {
        if (Test-Path $lnk) { Remove-Item $lnk -Force; Ok "ярлык убран" }
    }
    if (Test-Path $Dest) { Remove-Item $Dest -Recurse -Force; Ok "удалено: $Dest" }
    Write-Host ""
    Write-Host "Настройки оставлены: $env:APPDATA\lanchat (код сети, история)."
    Write-Host "Убрать и их:  Remove-Item -Recurse `"$env:APPDATA\lanchat`""
    return
}

# --- что ставим
$srcCore   = Join-Path $PSScriptRoot "dist\lanchat.exe"
$srcClient = Join-Path $PSScriptRoot "dist\client"
if (-not (Test-Path $srcCore)) { throw "не найдено $srcCore — сначала .\build.ps1" }
$haveClient = Test-Path (Join-Path $srcClient "LanChat.exe")
if (-not $haveClient) {
    Warn "нативное окно не собрано — ставлю только ядро, чат будет открываться в браузере"
}

# --- предусловие клиента: рантайм .NET Desktop
if ($haveClient) {
    $rt = & "$env:ProgramFiles\dotnet\dotnet.exe" --list-runtimes 2>$null |
          Select-String "Microsoft.WindowsDesktop.App 8\."
    if (-not $rt) {
        Warn "не вижу .NET Desktop Runtime 8 (x64) — окно чата не запустится"
        Write-Host "   Скачать:  https://dotnet.microsoft.com/download/dotnet/8.0/runtime"
        Write-Host "   Нужен именно «Desktop Runtime», x64."
        Write-Host "   Без него ядро откроет чат в браузере — работать будет, но памяти больше."
    }
}

Stop-LanChat

Say "ставлю в $Dest"
New-Item -ItemType Directory -Force $Dest | Out-Null
New-Item -ItemType Directory -Force (Join-Path $Dest "core") | Out-Null
Copy-Item $srcCore $Core -Force
Copy-Item (Join-Path $PSScriptRoot "internal\tray\tray.ico") $Ico -Force
if ($haveClient) {
    # Копируем всё содержимое публикации: клиент собран на общем рантайме,
    # рядом с exe лежат его сборки и файл конфигурации.
    Copy-Item (Join-Path $srcClient "*") $Dest -Recurse -Force -Exclude "core"
}
Ok "скопировано"

if ($haveClient) {
    Say "делаю ярлыки"
    New-Shortcut $Desktop
    New-Shortcut $StartMenu
    Ok "на рабочем столе и в меню «Пуск»"
}

# Автозапуск поднимает ЯДРО, а не окно: в трее сидит ядро, оно же держит
# обмен. Окно открывается по требованию и закрывается вместе с памятью.
if ($NoAutostart) {
    Say "автозапуск не трогаю (-NoAutostart)"
} else {
    Say "прописываю автозапуск ядра"
    Set-ItemProperty $RunKey -Name "LanChat" -Value "`"$Core`" -background"
    # Запись прошлых версий, когда автозапуск вёл на клиента.
    if (Get-ItemProperty $RunKey -Name "LanChatDesktop" -ErrorAction SilentlyContinue) {
        Remove-ItemProperty $RunKey -Name "LanChatDesktop"
    }
    Ok "при входе в систему поднимется ядро со значком в трее"
}

Say "запускаю ядро"
Start-Process $Core -ArgumentList "-background"
Start-Sleep -Seconds 4

try {
    $st = Invoke-RestMethod "http://127.0.0.1:8848/api/state" -TimeoutSec 5
    Ok "ядро работает: $($st.state.name), соседей видит: $($st.state.peers.Count)"
} catch {
    Warn "ядро не ответило — смотрите $env:APPDATA\lanchat\lanchat.log"
}

$mem = (Get-Process lanchat -ErrorAction SilentlyContinue | Measure-Object WorkingSet64 -Sum).Sum
Write-Host ""
Write-Host "Ядро:   $Core"
if ($haveClient) { Write-Host "Окно:   $Client" }
Write-Host "Ярлык:  $Desktop"
if ($mem) { Write-Host ("Память в покое: {0:N0} МБ" -f ($mem / 1MB)) }
Write-Host ""
Write-Host "Значок в трее — правый клик для меню, «Открыть чат» для окна." -ForegroundColor Green
Write-Host "Окно можно закрывать крестиком: обмен буфером продолжит работать."
