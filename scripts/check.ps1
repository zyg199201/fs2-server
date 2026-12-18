# check.ps1 —— 服务端工程规范自检脚本
# 用法：powershell -ExecutionPolicy Bypass -File scripts\check.ps1
# 退出码：0 = 通过（允许存在已登记的存量告警）；1 = 存在硬性违规

$ErrorActionPreference = "Stop"
$repo = Split-Path $PSScriptRoot -Parent
Set-Location $repo

$hardErrors = New-Object System.Collections.Generic.List[string]
$warnings = New-Object System.Collections.Generic.List[string]

# 1. 根目录禁止残留临时脚本/临时文件（以 tmp_ 或 _ 开头的普通文件）
Get-ChildItem -LiteralPath $repo -File -Force | Where-Object {
    $_.Name -match '^(tmp_|_)' -and $_.Name -notmatch '^\.'
} | ForEach-Object { $hardErrors.Add("根目录残留临时文件: $($_.Name)") }

# 2. cmd/ 下禁止空目录、下划线临时目录
Get-ChildItem -LiteralPath (Join-Path $repo 'cmd') -Directory -Force -ErrorAction SilentlyContinue | ForEach-Object {
    if ($_.Name -match '^_') { $hardErrors.Add("cmd 下存在下划线临时目录: cmd\$($_.Name)") }
    elseif ((Get-ChildItem -LiteralPath $_.FullName -Recurse -File -Force | Measure-Object).Count -eq 0) {
        $hardErrors.Add("cmd 下存在空目录: cmd\$($_.Name)")
    }
}

# 3. 禁止无职责包名
$bannedDirs = @('util', 'utils', 'common', 'helper', 'helpers', 'base', 'misc')
Get-ChildItem -LiteralPath $repo -Recurse -Directory -Force -ErrorAction SilentlyContinue | Where-Object {
    $_.FullName -notmatch '\\(\.git|\.gocache|dist|loadwork|logs|players|players_backup_[^\\]*|accounts|backup|bin)\\' -and
    $_.Name -in $bannedDirs
} | ForEach-Object { $hardErrors.Add("禁止的无职责包名目录: $($_.FullName.Substring($repo.Length + 1))") }

# 4. test/ 下禁止放生产 Go 文件（只允许 *_test.go 与工具/夹具相关非测试主包）
Get-ChildItem -LiteralPath (Join-Path $repo 'test') -Recurse -File -Filter *.go -ErrorAction SilentlyContinue | Where-Object {
    $_.Name -notlike '*_test.go' -and $_.FullName -notmatch '\\test\\loadtest\\'
} | ForEach-Object { $warnings.Add("test 目录下存在非 _test.go 文件: $($_.FullName.Substring($repo.Length + 1))") }

# 5. 生产 Go 文件大小告警（> 800 行）
$rootGo = Get-ChildItem -LiteralPath $repo -Recurse -File -Filter *.go -ErrorAction SilentlyContinue | Where-Object {
    $_.FullName -notmatch '\\(\.git|\.gocache|test)\\'
}
$longFiles = @()
foreach ($f in $rootGo) {
    if ($f.Name -like '*_test.go') { continue }
    $lines = (Get-Content -LiteralPath $f.FullName -ErrorAction SilentlyContinue | Measure-Object -Line).Lines
    if ($lines -gt 800) { $longFiles += [PSCustomObject]@{ Lines = $lines; Path = $f.FullName.Substring($repo.Length + 1) } }
}
$longFiles | Sort-Object Lines -Descending | ForEach-Object { $warnings.Add("生产文件超过 800 行: $($_.Path) ($($_.Lines) 行)") }

# 6. Server 业务方法数量告警（> 50）
$serverMethods = (Select-String -Path (Join-Path $repo '*.go') -Pattern 'func \([a-z]+ \*Server\)' -ErrorAction SilentlyContinue |
    Where-Object { $_.Filename -notlike '*_test.go' }).Count
if ($serverMethods -gt 50) { $warnings.Add("Server 类型方法数 $serverMethods 个（目标 <= 50，需继续拆分）") }

# 7. 关键脚本存在性
foreach ($s in @('scripts\build.ps1', 'scripts\loadtest.ps1')) {
    if (-not (Test-Path (Join-Path $repo $s))) { $hardErrors.Add("缺少脚本: $s") }
}

Write-Host "== 工程规范自检 =="
Write-Host "硬性违规: $($hardErrors.Count)"
$hardErrors | ForEach-Object { Write-Host "  [ERROR] $_" }
Write-Host "存量告警: $($warnings.Count)"
$warnings | ForEach-Object { Write-Host "  [WARN] $_" }
if ($hardErrors.Count -gt 0) { exit 1 } else { exit 0 }