# Build the Windows desktop executable (GUI subsystem, no console window).
# Usage: powershell -ExecutionPolicy Bypass -File scripts\build-windows.ps1
param(
    [string]$Output = "dist\accelhub.exe",
    [string]$Arch   = "amd64"
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
$outPath = Join-Path $root $Output
$outDir = Split-Path -Parent $outPath
if (-not (Test-Path -LiteralPath $outDir)) {
    New-Item -ItemType Directory -Path $outDir | Out-Null
}

Push-Location $root
try {
    $env:CGO_ENABLED = "0"
    $env:GOOS = "windows"
    $env:GOARCH = $Arch
    # 版本号:取最新 git tag(去 v 前缀),取不到则用 dev
    $ver = "dev"
    try {
        $tag = & git -C $root describe --tags --abbrev=0 2>$null
        if ($LASTEXITCODE -eq 0 -and $tag) { $ver = $tag -replace '^v', '' }
    } catch { }
    # -H=windowsgui: GUI 子系统启动不弹终端;-X 注入版本号到界面显示
    & go build -trimpath -ldflags "-H=windowsgui -s -w -X accelhub/internal/api.Version=$ver" -o $outPath ./cmd/accelhub
    if ($LASTEXITCODE -ne 0) { throw "go build failed (exit $LASTEXITCODE)" }
    Write-Host "Built: $outPath (version $ver)"
} finally {
    Pop-Location
}
