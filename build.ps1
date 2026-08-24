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

Write-Host "сборка Linux (amd64)..." -ForegroundColor Cyan
$env:GOOS = "linux"; $env:GOARCH = "amd64"; $env:CGO_ENABLED = "0"
go build -trimpath -ldflags "-s -w" -o dist\lanchat-linux-amd64 .\cmd\lanchat
if ($LASTEXITCODE -ne 0) { throw "сборка Linux не удалась" }

Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED

Get-ChildItem dist | ForEach-Object {
    "{0,-26} {1,8:N0} КБ" -f $_.Name, ($_.Length / 1KB)
}

Write-Host ""
Write-Host "Готово." -ForegroundColor Green
Write-Host "  Windows: dist\lanchat.exe — запустить двойным кликом"
Write-Host "  Ubuntu:  scp dist\lanchat-linux-amd64 user@ноут:~/lanchat ; chmod +x ~/lanchat"

if ($Run) {
    Write-Host "запускаю..." -ForegroundColor Cyan
    Start-Process dist\lanchat.exe
}
