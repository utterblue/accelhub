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
    # -H=windowsgui: build as GUI subsystem so no terminal window appears on launch.
    & go build -trimpath -ldflags "-H=windowsgui -s -w" -o $outPath ./cmd/accelhub
    if ($LASTEXITCODE -ne 0) { throw "go build failed (exit $LASTEXITCODE)" }
    Write-Host "Built: $outPath"
} finally {
    Pop-Location
}
