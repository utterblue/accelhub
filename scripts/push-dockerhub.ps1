# push-dockerhub.ps1
# 兼容旧入口:已改为转发到 sync-dockerhub.ps1(一键多架构构建并推送 Docker Hub)。
# 推荐直接运行 scripts\sync-dockerhub.ps1 或双击 scripts\sync-dockerhub.cmd。
param(
    [string]$User = "utterblueme",
    [string]$Repo = "accelhub",
    [string]$Tag  = "",
    [string]$Platforms = "linux/amd64,linux/arm64",
    [switch]$NoCache,
    [int]$WaitSeconds = 180,
    [switch]$DryRun
)

& (Join-Path $PSScriptRoot "sync-dockerhub.ps1") @PSBoundParameters
exit $LASTEXITCODE
