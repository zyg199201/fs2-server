# loadtest.ps1 —— 一步跑完整压测。
#
# 用法：
#   powershell -ExecutionPolicy Bypass -File loadtest.ps1
#   powershell -ExecutionPolicy Bypass -File loadtest.ps1 -Clients 50 -Seconds 30
#
# 硬约束（绝不能违反）：
#   - 19800 端口被用户正在使用的原版 Python 模拟器占用且连有真机 fsrunner.exe，
#     压测一律走 127.0.0.1:29800，全程不碰 19800、不 kill 任何进程。
#   - cmd/fs2server/main.go 读的是相对路径 server.ini（从 CWD），所以这里先 cd 到
#     临时工作目录再起服务；真实 server.ini（指向 19800）完全不用动。
#   - 但若工作目录里没有 server.ini，main.go 会自动生成默认的（addr=0.0.0.0:19800）
#     → 会撞端口。所以这里先显式写一份 server.ini（addr=127.0.0.1:29800），
#     再把 -addr 127.0.0.1:29800 也传上，双保险。
#
# 踩过的坑（本机 PowerShell 5.1，勿再"优化"回去）：
#   调 go 的命令**不要重定向 stderr**（既不要 2>&1 也不要 2> 文件）。实测：
#     - 不重定向：go 的 log 行直接打到屏幕，$Error 里 0 条记录，exit code 0；
#     - 加 2>&1 或 2> 文件：stderr 被包成 ErrorRecord，$ErrorActionPreference=Stop
#       下会抛错中断，外层 powershell -File 还会把它误报成 exit 1（压测明明全绿）。
#   所以每处 go 调用只套一层空的 try/catch 兜底，成败靠 $LASTEXITCODE 判。

param(
    [int]$Clients = 50,
    [int]$Seconds = 30,
    [string]$Port = "29800"
)
$ErrorActionPreference = "Stop"
# 脚本位于 scripts/，仓库根目录为其上一级
$repo = Split-Path $PSScriptRoot -Parent
$addr = "127.0.0.1:$Port"

# ---- 1) 建临时工作目录并清掉上次的服务端产物（必须在打包之前，否则会删掉刚打好的 exe）----
$work = "$repo\loadwork"
New-Item -ItemType Directory -Force -Path $work | Out-Null
Remove-Item -ErrorAction SilentlyContinue -Force `
    "$work\fs2_server.exe", "$work\server.ini", "$work\server.log", "$work\server.err"

# ---- 2) 打包服务端（用 build.ps1 的逻辑内联，避免二次写文件）----
Write-Host "[1/7] 打包服务端..."
try {
    & go build -ldflags "-s -w -X main.Version=loadtest" -o "$work\fs2_server.exe" "$repo\cmd\fs2server"
} catch { }
if ($LASTEXITCODE -ne 0) { throw "go build 失败" }

# ---- 3) 预置存档（fakeloader -prep 只生成存档就退出）+ 写 server.ini ----
Write-Host "[2/7] 预置 $Clients 份存档..."
Push-Location $work
try {
    & go run "$repo\test\loadtest\cmd\fakeloader" -prep -players $Clients -prefix lotest
} catch { }
if ($LASTEXITCODE -ne 0) { Pop-Location; throw "预置存档失败" }
# 显式写 server.ini（双保险：-addr 也传上）。
# 必须用 UTF-8：工作目录路径含中文（E:\封神2\...），ASCII 会把"封神"写成 "??"，
# 服务端 LoadConfig 读到的 players_dir/log_dir 就变成非法路径、mkdir 失败退出。
@(
    "addr=$addr"
    "server_id=104001"
    "players_dir=$work\players"
    "log_dir=$work\logs"
) | Set-Content -Encoding UTF8 "$work\server.ini"
Pop-Location

# ---- 4) 起服务（后台、日志重定向）----
Write-Host "[3/7] 起服务 addr=$addr..."
$serverProc = Start-Process -FilePath "$work\fs2_server.exe" `
    -WorkingDirectory $work `
    -ArgumentList "-addr", $addr `
    -RedirectStandardOutput "$work\server.log" `
    -RedirectStandardError "$work\server.err" `
    -PassThru -WindowStyle Hidden
try {
    # ---- 5) 等监听成功（轮询端口可连，最多 10s）----
    Write-Host "[4/7] 等服务监听成功..."
    $ready = $false
    for ($i = 0; $i -lt 20; $i++) {
        Start-Sleep -Milliseconds 500
        if ($serverProc.HasExited) { throw "服务端提前退出，日志：$(Get-Content "$work\server.log" -Encoding UTF8 -Tail 20)" }
        $t = Test-NetConnection -ComputerName 127.0.0.1 -Port $Port -InformationLevel Quiet -WarningAction SilentlyContinue
        if ($t) { $ready = $true; break }
    }
    if (-not $ready) { throw "服务端 10s 内未监听 $addr" }
    Write-Host "       服务端已监听 $addr (PID=$($serverProc.Id))"

    $memBefore = (Get-Process -Id $serverProc.Id).WorkingSet64
    $cpuBefore = (Get-Process -Id $serverProc.Id).CPU

    # ---- 6) 跑压测（cd 到 loadwork 让 fakeloader 用同一份存档）----
    Write-Host "[5/7] 跑压测 $Clients 客户端 x ${Seconds}s..."
    Push-Location $work
    try {
        & go run "$repo\test\loadtest\cmd\fakeloader" -v $addr $Clients $Seconds
    } catch { }
    $loaderExit = $LASTEXITCODE
    Pop-Location
    if ($loaderExit -ne 0) { Write-Host "       [警告] fakeloader 退出码 $loaderExit" }

    # ---- 7) 采集服务端内存/CPU ----
    Write-Host "[6/7] 采集服务端内存/CPU..."
    $p = Get-Process -Id $serverProc.Id
    $memAfter = $p.WorkingSet64
    $cpuAfter = $p.CPU
    $memMB = [math]::Round($memAfter/1MB, 1)
    $memDeltaMB = [math]::Round(($memAfter - $memBefore)/1MB, 1)
    $cpuSec = [math]::Round($cpuAfter - $cpuBefore, 2)
    Write-Host "       WorkingSet = $memMB MB（压测期间增长 $memDeltaMB MB）"
    Write-Host "       CPU 时间   = $cpuSec s"
    if ($Clients -gt 0 -and $memAfter -gt $memBefore) {
        $perConnKB = [math]::Round(($memAfter - $memBefore)/$Clients/1KB, 1)
        Write-Host "       单连接增量 ≈ $perConnKB KB/连接（按 $Clients 连接摊）"
    }
} finally {
    # ---- 8) 停服务 ----
    Write-Host "[7/7] 停服务..."
    if (-not $serverProc.HasExited) {
        Stop-Process -Id $serverProc.Id -Force -ErrorAction SilentlyContinue
    }
    Start-Sleep -Milliseconds 300
}

Write-Host ""
Write-Host "===== 服务端日志尾部（logout / Register / JoinScene 计数）====="
# 必须 -Encoding UTF8：服务端日志是 UTF-8，PS 5.1 默认按 GBK 读会把中文全打乱。
Get-Content "$work\server.log" -Encoding UTF8 -Tail 40
Write-Host ""
Write-Host "完整日志：$work\server.log"
Write-Host "存档目录：$work\players"