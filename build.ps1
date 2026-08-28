# Сборка LanChat под Windows и Ubuntu.
#
# Обе цели — чистый Go без cgo, поэтому Linux-бинарь собирается прямо здесь,
# на Windows-машине, и его достаточно скопировать на ноутбук.
#
#   .\build.ps1            собрать оба
#   .\build.ps1 -Icon      перерисовать иконку трея и собрать
#   .\build.ps1 -Run       собрать и запустить Windows-версию

param(
    [switch]$Icon,
    [switch]$Run
)

$ErrorActionPreference = "Stop"
Set-Location $PSScriptRoot
New-Item -ItemType Directory -Force dist | Out-Null

if ($Icon) {
    Write-Host "рисую иконку трея..." -ForegroundColor Cyan
    go run ./tools/genicon
}

Write-Host "проверка..." -ForegroundColor Cyan
# unsafeptr выключен намеренно: в clip_windows.go разыменовывается указатель
# от GlobalLock — память ядра, а не куча Go. Подробности в комментариях там же.
go vet -unsafeptr=false ./...
if ($LASTEXITCODE -ne 0) { throw "go vet не прошёл" }

Write-Host "сборка Windows (без консольного окна)..." -ForegroundColor Cyan
$env:GOOS = "windows"; $env:GOARCH = "amd64"; $env:CGO_ENABLED = "0"
go build -trimpath -ldflags "-s -w -H=windowsgui" -o dist\lanchat.exe .\cmd\lanchat
if ($LASTEXITCODE -ne 0) { throw "сборка Windows не удалась" }

# Linux и macOS собираются здесь же: cgo не нужен ни одной цели.
# Универсальный бинарник для Mac (lipo) сделать нельзя — для этого нужен
# инструментарий macOS, поэтому две архитектуры отдельными файлами.
$targets = @(
    @{ os = "linux";  arch = "amd64"; out = "lanchat-linux-amd64"  },
    @{ os = "linux";  arch = "arm64"; out = "lanchat-linux-arm64"  },
    @{ os = "darwin"; arch = "arm64"; out = "lanchat-macos-arm64"  },
    @{ os = "darwin"; arch = "amd64"; out = "lanchat-macos-amd64"  }
)
foreach ($t in $targets) {
    Write-Host "сборка $($t.os)/$($t.arch)..." -ForegroundColor Cyan
    $env:GOOS = $t.os; $env:GOARCH = $t.arch; $env:CGO_ENABLED = "0"
    go build -trimpath -ldflags "-s -w" -o "dist\$($t.out)" .\cmd\lanchat
    if ($LASTEXITCODE -ne 0) { throw "сборка $($t.os)/$($t.arch) не удалась" }
}

Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED

# Окно чата для Ubuntu — скрипт на Python с GTK, собирать нечего. Кладём в
# dist, чтобы установщик нашёл его рядом с бинарником и не заставлял
# копировать на ноутбук два файла из разных мест.
#
# Переводы строк принудительно LF: с CRLF Ubuntu спотыкается на строке с
# shebang («bad interpreter: /usr/bin/env python3^M»), и сообщение об ошибке
# на кодировку никак не намекает.
Write-Host "кладу окно чата для Ubuntu..." -ForegroundColor Cyan
$gui = Get-Content clients\linux\lanchat-gtk -Raw
[IO.File]::WriteAllText("$PSScriptRoot\dist\lanchat-gtk", ($gui -replace "`r`n", "`n"), (New-Object Text.UTF8Encoding $false))

# Нативное окно для Windows. Собирается, если найден SDK .NET; без него
# ядро просто откроет окно в браузере — запасной путь никуда не делся.
$dotnet = @(
    "$env:LOCALAPPDATA\Microsoft\dotnet\dotnet.exe",
    "$env:ProgramFiles\dotnet\dotnet.exe"
) | Where-Object { Test-Path $_ } | Select-Object -First 1

if ($dotnet -and (& $dotnet --list-sdks 2>$null)) {
    Write-Host "сборка нативного окна (WPF)..." -ForegroundColor Cyan
    & $dotnet publish .\clients\windows\LanChat.Desktop -c Release --nologo -o dist\client | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "сборка клиента не удалась" }
    New-Item -ItemType Directory -Force dist\client\core | Out-Null
    Copy-Item dist\lanchat.exe dist\client\core\lanchat.exe -Force
} else {
    Write-Host "SDK .NET не найден — нативное окно не собрано" -ForegroundColor Yellow
}

Get-ChildItem dist | ForEach-Object {
    "{0,-26} {1,8:N0} КБ" -f $_.Name, ($_.Length / 1KB)
}

Write-Host ""
Write-Host "Готово." -ForegroundColor Green
Write-Host "  Windows: .\install-windows.ps1"
Write-Host "  Ubuntu:  bash install-linux.sh   (нужны lanchat-linux-amd64 и lanchat-gtk)"
Write-Host "  macOS:   bash install-macos.sh   (нужен lanchat-macos-arm64 или -amd64)"
Write-Host ""
Write-Host "  macOS-сборки НЕ проверялись на живом Mac." -ForegroundColor Yellow

if ($Run) {
    Write-Host "запускаю..." -ForegroundColor Cyan
    Start-Process dist\lanchat.exe
}
