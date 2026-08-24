# Установка LanChat на Windows в постоянное место.
#
#   .\install-windows.ps1              установить или обновить
#   .\install-windows.ps1 -NoAutostart без прописки в автозагрузку
#   .\install-windows.ps1 -Uninstall   удалить
#
# Зачем отдельное место, а не запуск прямо из dist\: пересборка перезаписывает
# dist\lanchat.exe, и работающий экземпляр приходится убивать принудительно.
# TerminateProcess не даёт процессу сказать Windows NIM_DELETE — иконка
# остаётся в трее «призраком» до наведения мыши. Рабочая копия, отвязанная от
# папки сборки, снимает эту проблему целиком.

param(
    [switch]$NoAutostart,
    [switch]$Uninstall
)

$ErrorActionPreference = "Stop"
Set-Location $PSScriptRoot

$Dest    = Join-Path $env:LOCALAPPDATA "LanChat"
$Exe     = Join-Path $Dest "lanchat.exe"
$Ico     = Join-Path $Dest "lanchat.ico"
$RunKey  = "HKCU:\Software\Microsoft\Windows\CurrentVersion\Run"
$RunName = "LanChat"
$Desktop = Join-Path ([Environment]::GetFolderPath("Desktop")) "LanChat.lnk"
$StartMenu = Join-Path ([Environment]::GetFolderPath("Programs")) "LanChat.lnk"

# Ярлык запускает exe БЕЗ -background: щелчок по иконке должен показывать окно
# чата. Если узел уже работает, второй экземпляр не поднимается — программа
# находит первый и открывает его окно.
function New-Shortcut($path) {
    $sh = New-Object -ComObject WScript.Shell
    $lnk = $sh.CreateShortcut($path)
    $lnk.TargetPath       = $Exe
    $lnk.WorkingDirectory = $Dest
    $lnk.IconLocation     = "$Ico,0"
    $lnk.Description      = "Обмен буфером обмена и файлами между своими компьютерами"
    $lnk.Save()
    [Runtime.InteropServices.Marshal]::ReleaseComObject($sh) | Out-Null
}

function Say($m)  { Write-Host "== $m" -ForegroundColor Cyan }
function Ok($m)   { Write-Host "OK $m" -ForegroundColor Green }
function Warn($m) { Write-Host "!! $m" -ForegroundColor Yellow }

# Останавливаем через /api/quit — приложение выходит само и успевает убрать
# иконку из трея (NIM_DELETE). CloseMainWindow здесь бесполезен: у программы
# в трее нет обычного окна, только служебное, — так и появлялись «призраки».
# Принудительное снятие оставлено последним средством.
function Stop-LanChat {
    $procs = Get-Process lanchat -ErrorAction SilentlyContinue
    if (-not $procs) { return }
    Say "прошу работающий экземпляр завершиться"

    try {
        Invoke-RestMethod "http://127.0.0.1:8848/api/quit" -Method Post `
            -Body "{}" -ContentType "application/json" -TimeoutSec 5 | Out-Null
    } catch {
        Warn "узел не ответил на запрос выхода: $($_.Exception.Message)"
    }

    for ($i = 0; $i -lt 30; $i++) {
        if (-not (Get-Process lanchat -ErrorAction SilentlyContinue)) {
            Ok "вышел штатно, иконка убрана"
            return
        }
        Start-Sleep -Milliseconds 200
    }

    Warn "не вышел за 6 с — снимаю принудительно (иконка повиснет до наведения мыши)"
    Get-Process lanchat -ErrorAction SilentlyContinue | Stop-Process -Force
    Start-Sleep -Milliseconds 400
}

if ($Uninstall) {
    Stop-LanChat
    if (Get-ItemProperty $RunKey -Name $RunName -ErrorAction SilentlyContinue) {
        Remove-ItemProperty $RunKey -Name $RunName
        Ok "автозапуск убран"
    }
    foreach ($lnk in @($Desktop, $StartMenu)) {
        if (Test-Path $lnk) { Remove-Item $lnk -Force; Ok "ярлык убран: $lnk" }
    }
    if (Test-Path $Dest) {
        Remove-Item $Dest -Recurse -Force
        Ok "удалено: $Dest"
    }
    Write-Host ""
    Write-Host "Настройки оставлены: $env:APPDATA\lanchat (код сети, история)."
    Write-Host "Убрать и их:  Remove-Item -Recurse `"$env:APPDATA\lanchat`""
    return
}

$src = Join-Path $PSScriptRoot "dist\lanchat.exe"
if (-not (Test-Path $src)) { throw "не найдено $src — сначала .\build.ps1" }

Stop-LanChat

Say "ставлю в $Dest"
New-Item -ItemType Directory -Force $Dest | Out-Null
Copy-Item $src $Exe -Force
# Иконка нужна отдельным файлом: сам .exe собран без ресурса иконки, и ярлык
# берёт картинку из .ico рядом.
Copy-Item (Join-Path $PSScriptRoot "internal\tray\tray.ico") $Ico -Force
Ok "скопировано"

Say "делаю ярлыки"
New-Shortcut $Desktop
New-Shortcut $StartMenu
Ok "на рабочем столе и в меню «Пуск»"

if ($NoAutostart) {
    Say "автозапуск не трогаю (-NoAutostart)"
} else {
    Say "прописываю автозапуск"
    Set-ItemProperty $RunKey -Name $RunName -Value "`"$Exe`" -background"
    Ok "при входе в систему будет подниматься из постоянного места"
}

Say "запускаю"
Start-Process $Exe -ArgumentList "-background"
Start-Sleep -Seconds 4

try {
    $st = Invoke-RestMethod "http://127.0.0.1:8848/api/state" -TimeoutSec 5
    Ok "узел работает: $($st.state.name), соседей видит: $($st.state.peers.Count)"
} catch {
    Warn "узел не ответил — смотрите $env:APPDATA\lanchat\lanchat.log"
}

$running = (Get-Process lanchat -ErrorAction SilentlyContinue).Path
Write-Host ""
Write-Host "Рабочая копия: $Exe"
Write-Host "Запущено из:   $running"
Write-Host "Ярлык:         $Desktop"
Write-Host "Окно чата:     http://127.0.0.1:8848/"
Write-Host ""
Write-Host "Теперь .\build.ps1 не мешает работающему приложению." -ForegroundColor Green
Write-Host "Обновление после сборки: снова .\install-windows.ps1"
