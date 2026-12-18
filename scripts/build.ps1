# build.ps1 —— 单文件打包（替代计划里的 Makefile：本机 Windows 没有 make）。
#
# 用法：
#   powershell -ExecutionPolicy Bypass -File build.ps1
#   powershell -ExecutionPolicy Bypass -File build.ps1 -Version 1.0 -Out fs2_server.exe
#
# 说明：
#   - 单文件交付的"内嵌"靠 go:embed（embed/ 目录 20MB 已编译进二进制），运行期不读客户端任何文件。
#   - -s -w strip 符号表与 DWARF；-X main.Version 注入版本号（main.go 的 var Version）。
#   - 依赖 modernc.org/sqlite 是纯 Go（无 cgo），所以体积偏大；实测体积写进 task-23-report.md。

param(
    [string]$Version = "1.0",
    [string]$Out = "fs2_server.exe"
)
$ErrorActionPreference = "Stop"
# 脚本位于 scripts/，统一回到仓库根目录再构建与输出，保持原用法不变
$repo = Split-Path $PSScriptRoot -Parent
Set-Location $repo

go build -ldflags "-s -w -X main.Version=$Version" -o $Out ./cmd/fs2server
if ($LASTEXITCODE -ne 0) { throw "go build 失败" }

$size = (Get-Item $Out).Length
Write-Host "Built $Out ($([math]::Round($size/1MB,1)) MB, $size bytes) version=$Version"
