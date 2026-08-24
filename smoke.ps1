$ErrorActionPreference = "Continue"
$ProgressPreference = "SilentlyContinue"

function Ok($m)   { Write-Host "  OK   $m" -ForegroundColor Green }
function Bad($m)  { Write-Host "  FAIL $m" -ForegroundColor Red; $script:fails++ }
$script:fails = 0

$exe = "G:\lanchat\dist\lanchat.exe"

# PS 5.1 держит всего 2 соединения на endpoint — на серии запросов к одному
# порту это давало ложные таймауты.
[System.Net.ServicePointManager]::DefaultConnectionLimit = 32

# --- 0. чистый старт
Get-Process lanchat -ErrorAction SilentlyContinue | Stop-Process -Force
Start-Sleep -Milliseconds 400
# Лента персистентна и содержит реальные сообщения пользователя — удалять её
# нельзя. Вместо этого проверки смотрят только на то, что появилось ПОСЛЕ
# старта прогона: иначе assert срабатывал на историческом сообщении от старой
# сборки (так и родился ложный провал «картинка ушла текстом»).
$runStart = [DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds()

# Секрет читаем из конфига: GUI-сборка не пишет в stdout вызывающей оболочки.
$cfgPath = Join-Path $env:APPDATA "lanchat\config.json"
if (-not (Test-Path $cfgPath)) { Start-Process $exe -ArgumentList "-background"; Start-Sleep -Seconds 3; Get-Process lanchat -EA SilentlyContinue | Stop-Process -Force; Start-Sleep -Milliseconds 500 }
$secret = (Get-Content $cfgPath -Raw -Encoding UTF8 | ConvertFrom-Json).secret
Write-Host "код сети: $secret"

# Изоляция от живой сети: иначе тест находит настоящий ноутбук и рассылает
# ему «маркер-до-мусора» и тестовые снимки.
$env:LANCHAT_NO_DISCOVERY = "1"
Start-Process $exe -ArgumentList "-background"
Start-Sleep -Seconds 2

$peersNow = (Invoke-RestMethod "http://127.0.0.1:8848/api/state" -TimeoutSec 5).state.peers
if (-not $peersNow -or $peersNow.Count -eq 0) { Ok "узел изолирован — соседей не видит" }
else { Bad "ИЗОЛЯЦИЯ НЕ РАБОТАЕТ: виден $($peersNow[0].name) — тест пишет в живую сеть" }

# --- 1. UI отвечает
try {
  $ping = Invoke-RestMethod "http://127.0.0.1:8848/api/ping" -TimeoutSec 5
  if ($ping.app -eq "lanchat") { Ok "UI отвечает, id=$($ping.id)" } else { Bad "UI ответил чужим: $($ping | ConvertTo-Json -Compress)" }
} catch { Bad "UI не отвечает: $_" }

# --- 2. включаем автосинк
$state = Invoke-RestMethod "http://127.0.0.1:8848/api/state" -TimeoutSec 5
$body = @{ name = $state.state.name; secret = $state.state.secret; download_dir = $state.state.download_dir; auto_sync = $true; beep = $false } | ConvertTo-Json
$r = Invoke-RestMethod "http://127.0.0.1:8848/api/settings" -Method Post -Body $body -ContentType "application/json"
if ($r.state.auto_sync) { Ok "автосинк включён" } else { Bad "автосинк не включился" }
$peerPort = $r.state.peer_port
Write-Host "peer-порт: $peerPort, папка файлов: $($r.state.download_dir)"

# --- вспомогательное: подпись peer-запроса
function AuthHeader($secret) {
  # Get-Date -UFormat %s в PS 5.1 отдаёт локальное время — подпись была бы
  # верной, но выпадала из окна в 2 минуты.
  $ts = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
  $h = New-Object System.Security.Cryptography.HMACSHA256
  $h.Key = [Text.Encoding]::UTF8.GetBytes($secret)
  $mac = ($h.ComputeHash([Text.Encoding]::UTF8.GetBytes("$ts")) | ForEach-Object { $_.ToString("x2") }) -join ""
  return "$ts.$mac"
}

# --- 3. чужой без кода сети получает отказ
try {
  Invoke-RestMethod "http://127.0.0.1:$peerPort/peer/ping" -Headers @{ "X-LanChat-Auth" = "123.deadbeef" } -TimeoutSec 5 | Out-Null
  Bad "peer-API пустил запрос с неверной подписью"
} catch {
  if ($_.Exception.Response.StatusCode.value__ -eq 403) { Ok "peer-API отбил неверный код сети (403)" }
  else { Bad "ожидался 403, получено: $($_.Exception.Response.StatusCode.value__)" }
}

# --- 4. свой с верной подписью проходит
try {
  $p = Invoke-RestMethod "http://127.0.0.1:$peerPort/peer/ping" -Headers @{ "X-LanChat-Auth" = (AuthHeader $secret) } -TimeoutSec 5
  Ok "peer-API принял верную подпись (узел $($p.name))"
} catch { Bad "верная подпись не прошла: $_" }

# --- 5. ВХОДЯЩИЙ буфер от «второго компа» должен лечь в буфер Windows
$magic = "проверка-буфера-" + (Get-Random)
$msg = @{ id = [guid]::NewGuid().ToString("N").Substring(0,16); from_id = "fake-node"; from = "Ноутбук"; kind = "text"; text = $magic; ts = [DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds(); auto = $true } | ConvertTo-Json -Compress
try {
  # Body строкой PowerShell отправил бы в latin1 и убил кириллицу ещё
  # до сети — шлём готовые UTF-8 байты.
  $bytes = [Text.Encoding]::UTF8.GetBytes($msg)
  Invoke-RestMethod "http://127.0.0.1:$peerPort/peer/msg" -Method Post -Body $bytes -ContentType "application/json; charset=utf-8" -Headers @{ "X-LanChat-Auth" = (AuthHeader $secret) } -TimeoutSec 5 | Out-Null
  Start-Sleep -Milliseconds 900
  $clip = Get-Clipboard -Raw
  if ($clip -and $clip.Trim() -eq $magic) { Ok "входящий текст лёг в буфер Windows" }
  else { Bad "в буфере не то: '$clip' вместо '$magic'" }
} catch { Bad "не удалось отправить peer-сообщение: $_" }

# --- 6. сообщение видно в ленте
$state = Invoke-RestMethod "http://127.0.0.1:8848/api/state" -TimeoutSec 5
if ($state.history | Where-Object { $_.text -eq $magic }) { Ok "сообщение попало в ленту" } else { Bad "сообщения нет в ленте" }

# --- 7. ИСХОДЯЩИЙ: копируем на этой машине -> появляется своё сообщение
$magic2 = "исходящий-" + (Get-Random)
Set-Clipboard -Value $magic2
Start-Sleep -Milliseconds 1600
$state = Invoke-RestMethod "http://127.0.0.1:8848/api/state" -TimeoutSec 5
$own = $state.history | Where-Object { $_.text -eq $magic2 }
if ($own) { Ok "наблюдатель поймал копирование (auto=$($own.auto), mine=$($own.mine))" }
else { Bad "копирование на этой машине не попало в ленту" }

# --- 8. эхо не зациклилось: входящий текст не отправился обратно вторым сообщением
$echo = @($state.history | Where-Object { $_.text -eq $magic }).Count
if ($echo -eq 1) { Ok "эхо-петли нет (входящий текст в ленте ровно один раз)" }
else { Bad "эхо-петля: входящий текст в ленте $echo раз" }

# --- 9. приём файла
$tmp = Join-Path $env:TEMP "lanchat-test-$(Get-Random).txt"
"содержимое тестового файла" | Out-File $tmp -Encoding utf8
$meta = @{ id = [guid]::NewGuid().ToString("N").Substring(0,16); from_id = "fake-node"; from = "Ноутбук"; kind = "file"; file_name = "отчёт.txt"; ts = [DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds() } | ConvertTo-Json -Compress
$metaB64 = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($meta))
try {
  Invoke-RestMethod "http://127.0.0.1:$peerPort/peer/file" -Method Post -InFile $tmp -ContentType "application/octet-stream" `
    -Headers @{ "X-LanChat-Auth" = (AuthHeader $secret); "X-LanChat-Meta" = $metaB64 } -TimeoutSec 10 | Out-Null
  Start-Sleep -Milliseconds 500
  $dst = Join-Path $r.state.download_dir "отчёт.txt"
  if (Test-Path $dst) { Ok "файл принят: $dst" } else { Bad "файла нет: $dst" }
} catch { Bad "приём файла упал: $_" }

# --- 10. попытка выйти за папку приёма
$meta2 = @{ id = [guid]::NewGuid().ToString("N").Substring(0,16); from_id = "fake-node"; from = "X"; kind = "file"; file_name = "..\..\..\захвачено.txt"; ts = [DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds() } | ConvertTo-Json -Compress
$metaB642 = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($meta2))
try {
  Invoke-RestMethod "http://127.0.0.1:$peerPort/peer/file" -Method Post -InFile $tmp -ContentType "application/octet-stream" `
    -Headers @{ "X-LanChat-Auth" = (AuthHeader $secret); "X-LanChat-Meta" = $metaB642 } -TimeoutSec 10 | Out-Null
  Start-Sleep -Milliseconds 400
  $escaped = Join-Path (Split-Path (Split-Path (Split-Path $r.state.download_dir))) "захвачено.txt"
  if (Test-Path $escaped) { Bad "ПРОБОЙ: файл записан вне папки приёма: $escaped" }
  else { Ok "выход за папку приёма заблокирован" }

  # В ленте должно значиться имя С ДИСКА, а не присланное с обходом пути:
  # иначе окно показывает одно, а на диске лежит другое.
  $rec = (Invoke-RestMethod "http://127.0.0.1:8848/api/state" -TimeoutSec 5).history |
          Where-Object { $_.ts -ge $runStart -and $_.kind -eq "file" -and $_.file_name -like "*захвачено*" } |
          Select-Object -Last 1
  if ($rec -and $rec.file_name -notmatch '\.\.') { Ok "в ленте очищенное имя: $($rec.file_name)" }
  elseif ($rec) { Bad "в ленте присланное имя с обходом пути: $($rec.file_name)" }
  else { Bad "запись о принятом файле не найдена в ленте" }
} catch { Bad "запрос с путём-обходом упал неожиданно: $_" }

# --- 10b. ВХОДЯЩИЙ мусор не должен попасть в буфер и не должен вызвать петлю
Set-Clipboard -Value "маркер-до-мусора"
Start-Sleep -Milliseconds 1200
$before = (Invoke-RestMethod "http://127.0.0.1:8848/api/state" -TimeoutSec 5).history.Count

$junk = ([char]0x01 + [char]0x02 + [char]0x03 + [char]0x04) * 60
$jmsg = @{ id = [guid]::NewGuid().ToString("N").Substring(0,16); from_id = "fake-node"; from = "СтарыйУзел"; kind = "text"; text = $junk; ts = [DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds(); auto = $true } | ConvertTo-Json -Compress
$jbytes = [Text.Encoding]::UTF8.GetBytes($jmsg)
Invoke-RestMethod "http://127.0.0.1:$peerPort/peer/msg" -Method Post -Body $jbytes -ContentType "application/json; charset=utf-8" -Headers @{ "X-LanChat-Auth" = (AuthHeader $secret) } -TimeoutSec 5 | Out-Null
Start-Sleep -Seconds 3

$clipNow = Get-Clipboard -Raw
if ($clipNow -and $clipNow.Trim() -eq "маркер-до-мусора") { Ok "двоичный мусор в буфер не попал" }
else { Bad "буфер перезаписан мусором: '$clipNow'" }

$after = (Invoke-RestMethod "http://127.0.0.1:8848/api/state" -TimeoutSec 5).history.Count
if ($after -le $before + 1) { Ok "петли нет: за 3 с добавилось $($after - $before) сообщение(й)" }
else { Bad "ПЕТЛЯ: за 3 с добавилось $($after - $before) сообщений" }

# --- 10c. текст с хвостовым переводом строки не должен ездить туда-обратно
$nl = "ssh recca-vps`n"
$nmsg = @{ id = [guid]::NewGuid().ToString("N").Substring(0,16); from_id = "fake-node"; from = "Ноутбук"; kind = "text"; text = $nl; ts = [DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds(); auto = $true } | ConvertTo-Json -Compress
Invoke-RestMethod "http://127.0.0.1:$peerPort/peer/msg" -Method Post -Body ([Text.Encoding]::UTF8.GetBytes($nmsg)) -ContentType "application/json; charset=utf-8" -Headers @{ "X-LanChat-Auth" = (AuthHeader $secret) } -TimeoutSec 5 | Out-Null
Start-Sleep -Milliseconds 1200
$mid = (Invoke-RestMethod "http://127.0.0.1:8848/api/state" -TimeoutSec 5).history.Count
Start-Sleep -Seconds 3
$end = (Invoke-RestMethod "http://127.0.0.1:8848/api/state" -TimeoutSec 5).history.Count
if ($end -eq $mid) { Ok "хвостовой перевод строки не порождает эхо" }
else { Bad "эхо на хвостовом переводе строки: +$($end - $mid) сообщений" }

# --- 10d. КАРТИНКА из буфера должна уехать файлом, а не иероглифами
Add-Type -AssemblyName System.Drawing
$bmp = New-Object System.Drawing.Bitmap 120, 80
$g = [System.Drawing.Graphics]::FromImage($bmp)
$g.Clear([System.Drawing.Color]::CornflowerBlue)
$g.FillEllipse([System.Drawing.Brushes]::Orange, 20, 15, 70, 50)
$g.Dispose()
Add-Type -AssemblyName System.Windows.Forms
[System.Windows.Forms.Clipboard]::SetImage($bmp)
$bmp.Dispose()

# Даём наблюдателю самому заметить картинку в буфере (тик 800 мс).
Start-Sleep -Seconds 2

try {
  # Повторная ручная отправка той же картинки обязана быть отклонена —
  # иначе сосед получает два одинаковых файла.
  $dup = $false
  try {
    Invoke-RestMethod "http://127.0.0.1:8848/api/send-clip" -Method Post -Body "{}" -ContentType "application/json" -TimeoutSec 15 | Out-Null
  } catch {
    if ($_.Exception.Response.StatusCode.value__ -eq 400) { $dup = $true }
  }
  if ($dup) { Ok "повторная отправка той же картинки отклонена" }
  else { Bad "дубль картинки не отклонён" }
  Start-Sleep -Milliseconds 600
  # Только то, что появилось в этом прогоне.
  $h = (Invoke-RestMethod "http://127.0.0.1:8848/api/state" -TimeoutSec 5).history |
        Where-Object { $_.ts -ge $runStart }
  $shots = @($h | Where-Object { $_.kind -eq "file" -and $_.file_name -like "снимок-*" })
  if ($shots.Count -eq 1 -and $shots[0].file_size -gt 200) {
    Ok "картинка ушла файлом $($shots[0].file_name), $($shots[0].file_size) байт"
  } elseif ($shots.Count -gt 1) {
    Bad "картинка отправлена $($shots.Count) раза — дедупликация не работает"
  } elseif ($shots.Count -eq 1) {
    Bad "файл создан, но подозрительно мал: $($shots[0].file_size) байт"
  } else {
    Bad "картинка из буфера не превратилась в файл"
  }
  $asText = @($h | Where-Object { $_.kind -eq "text" -and $_.text -like "*PNG*" })
  if ($asText.Count) { Bad "картинка всё ещё уехала текстом" } else { Ok "картинка НЕ ушла текстом" }
} catch { Bad "отправка картинки упала: $_" }

# --- 10e. ВЫКЛЮЧАТЕЛЬ: при снятом автосинке наблюдатель не должен ничего слать
function SetSync($on) {
  $st = (Invoke-RestMethod "http://127.0.0.1:8848/api/state" -TimeoutSec 5).state
  $b = @{ name = $st.name; secret = $st.secret; download_dir = $st.download_dir; auto_sync = $on; beep = $false } | ConvertTo-Json
  Invoke-RestMethod "http://127.0.0.1:8848/api/settings" -Method Post -Body $b -ContentType "application/json" -TimeoutSec 5
}
$r = SetSync $false
if (-not $r.state.auto_sync) { Ok "автосинк выключен" } else { Bad "автосинк не выключился" }

$before = (Invoke-RestMethod "http://127.0.0.1:8848/api/state" -TimeoutSec 5).history.Count
Set-Clipboard -Value "при-выключенном-автосинке-$(Get-Random)"
Start-Sleep -Seconds 3
$after = (Invoke-RestMethod "http://127.0.0.1:8848/api/state" -TimeoutSec 5).history.Count
if ($after -eq $before) { Ok "при выключенном автосинке копирование не отправляется" }
else { Bad "выключатель не работает: добавилось $($after - $before) сообщений" }

# Ручная отправка обязана работать и при выключенном автосинке.
try {
  Invoke-RestMethod "http://127.0.0.1:8848/api/send-clip" -Method Post -Body "{}" -ContentType "application/json" -TimeoutSec 10 | Out-Null
  $now = (Invoke-RestMethod "http://127.0.0.1:8848/api/state" -TimeoutSec 5).history.Count
  if ($now -gt $after) { Ok "ручная отправка работает и при выключенном автосинке" }
  else { Bad "ручная отправка не сработала" }
} catch { Bad "ручная отправка упала: $_" }

# Включение НЕ должно задним числом отправлять то, что уже лежало в буфере.
$mark = (Invoke-RestMethod "http://127.0.0.1:8848/api/state" -TimeoutSec 5).history.Count
Set-Clipboard -Value "лежало-до-включения-$(Get-Random)"
Start-Sleep -Seconds 2
SetSync $true | Out-Null
Start-Sleep -Seconds 3
$post = (Invoke-RestMethod "http://127.0.0.1:8848/api/state" -TimeoutSec 5).history.Count
if ($post -eq $mark) { Ok "включение не рассылает то, что лежало в буфере раньше" }
else { Bad "при включении задним числом ушло $($post - $mark) сообщений" }

# --- 11. страница чата отдаётся
try {
  $html = Invoke-WebRequest "http://127.0.0.1:8848/" -TimeoutSec 5
  if ($html.Content -match "LanChat" -and $html.Content.Length -gt 5000) { Ok "страница чата отдаётся ($($html.Content.Length) байт)" }
  else { Bad "страница подозрительно мала" }
} catch { Bad "страница не отдаётся: $_" }

# --- 12. второй запуск не поднимает второй узел
$before = (Get-Process lanchat -ErrorAction SilentlyContinue).Count
Start-Process $exe -ArgumentList "-background"
Start-Sleep -Seconds 2
$after = (Get-Process lanchat -ErrorAction SilentlyContinue).Count
if ($after -eq $before) { Ok "второй запуск не создал второй узел (процессов: $after)" }
else { Bad "процессов стало $after вместо $before" }

# --- 13. штатный выход (последним: он гасит узел)
# От этого зависит отсутствие «призраков» в трее: принудительное снятие
# процесса не даёт отправить Windows NIM_DELETE.
try {
  Invoke-RestMethod "http://127.0.0.1:8848/api/quit" -Method Post -Body "{}" -ContentType "application/json" -TimeoutSec 5 | Out-Null
  $gone = $false
  for ($i = 0; $i -lt 30; $i++) {
    if (-not (Get-Process lanchat -EA SilentlyContinue)) { $gone = $true; break }
    Start-Sleep -Milliseconds 200
  }
  if ($gone) { Ok "штатный выход по /api/quit работает (за $([math]::Round($i*0.2,1)) с)" }
  else { Bad "узел не вышел по запросу — иконка трея останется призраком" }
} catch { Bad "запрос на выход упал: $_" }

Write-Host ""
if ($script:fails -eq 0) { Write-Host "ВСЁ ЗЕЛЁНОЕ" -ForegroundColor Green }
else { Write-Host "ПРОВАЛОВ: $script:fails" -ForegroundColor Red }

Get-Process lanchat -ErrorAction SilentlyContinue | Stop-Process -Force
Remove-Item $tmp -ErrorAction SilentlyContinue
