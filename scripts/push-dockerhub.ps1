# push-dockerhub.ps1
# 构建多架构镜像并推送到 Docker Hub utterblueme/accelhub。
# 前置:Docker Desktop 已启动;已 docker login(docker.io)。
#
# 用法(在 accelhub 目录执行):
#   powershell -ExecutionPolicy Bypass -File scripts\push-dockerhub.ps1
#   powershell -ExecutionPolicy Bypass -File scripts\push-dockerhub.ps1 -Tag v1.0.0

param(
    [string]$Registry = "docker.io",
    [string]$User     = "utterblueme",
    [string]$Repo     = "accelhub",
    [string]$Tag      = "latest"
)

$ErrorActionPreference = "Continue"

# 0. Docker 引擎检查
docker info *> $null
if ($LASTEXITCODE -ne 0) {
    Write-Error "Docker 引擎不可用。请先启动 Docker Desktop。"
    exit 1
}

# 1. 构建并推送(amd64 + arm64 双架构)
$image = "$User/$Repo`:$Tag"
Write-Host "构建并推送 $image (linux/amd64,linux/arm64)…"
docker buildx build --platform linux/amd64,linux/arm64 -t $image --push .
if ($LASTEXITCODE -ne 0) {
    Write-Error "推送失败。请确认已 docker login $Registry"
    exit 1
}

Write-Host "`n推送完成: https://hub.docker.com/r/$User/$Repo"
