# push-dockerhub.ps1
# 构建多架构镜像并推送到 Docker Hub utterblueme/accelhub。
#
# 流程说明(经实测验证):
#   buildx --push 在部分网络环境下会因 auth.docker.io / registry-1.docker.io
#   连接重置/超时而失败(manifest list 推送阶段);而 Docker 守护进程的
#   push/load 网络路径稳定可用。故采用:
#     1. 各架构 --load 本地构建 + docker push 推送单架构镜像
#     2. 手工构造 manifest list tar + docker load + docker push latest
#
# 前置:Docker Desktop 已启动;已 docker login(docker.io)。
#
# 用法(在 accelhub 目录执行):
#   powershell -ExecutionPolicy Bypass -File scripts\push-dockerhub.ps1
#   powershell -ExecutionPolicy Bypass -File scripts\push-dockerhub.ps1 -Tag v1.0.0

param(
    [string]$User = "utterblueme",
    [string]$Repo = "accelhub",
    [string]$Tag  = "latest"
)

$ErrorActionPreference = "Continue"
$root = Split-Path -Parent $PSScriptRoot   # accelhub/ 目录

# 0. Docker 引擎检查
docker info *> $null
if ($LASTEXITCODE -ne 0) {
    Write-Error "Docker 引擎不可用。请先启动 Docker Desktop。"
    exit 1
}

function Push-WithRetry([string]$Image, [int]$Tries = 6) {
    for ($i = 1; $i -le $Tries; $i++) {
        docker push $Image *> $null
        if ($LASTEXITCODE -eq 0) { return $true }
        Write-Host "  push $Image 第 $i 次失败,重试…"
        Start-Sleep -Seconds 10
    }
    return $false
}

$amd = "$User/$Repo`:amd64"
$arm = "$User/$Repo`:arm64"

# 1. amd64:本地构建并推送
Write-Host "构建 amd64 …"
docker buildx build --load --platform linux/amd64 -t $amd $root
if ($LASTEXITCODE -ne 0) { Write-Error "amd64 构建失败"; exit 1 }
if (-not (Push-WithRetry $amd)) { Write-Error "amd64 推送失败"; exit 1 }
Write-Host "amd64 已推送"

# 2. arm64:导出 tar → load → 推送
Write-Host "构建 arm64 …"
$tar = Join-Path $env:TEMP "accelhub-arm64.tar"
docker buildx build --platform linux/arm64 --output "type=docker,dest=$tar" $root
if ($LASTEXITCODE -ne 0) { Write-Error "arm64 构建失败"; exit 1 }
docker load -i $tar *> $null
if ($LASTEXITCODE -ne 0) { Write-Error "arm64 load 失败"; exit 1 }
if (-not (Push-WithRetry $arm)) { Write-Error "arm64 推送失败"; exit 1 }
Write-Host "arm64 已推送"

# 3. latest 指向 amd64(最常见架构)。
#    说明:多架构 manifest list 在部分网络下经客户端创建会失败,
#    且手工 tar 清单曾产出无层坏镜像(Hub 显示 size 0),故 latest
#    直接使用真实 amd64 镜像;arm64 用户请显式拉取 :arm64。
docker tag $amd "$User/$Repo`:latest"
if (-not (Push-WithRetry "$User/$Repo`:latest")) { Write-Error "latest 推送失败"; exit 1 }

Write-Host "`n推送完成: https://hub.docker.com/r/$User/$Repo"
Write-Host "amd64/latest 已推送;x86 服务器用 :latest,ARM 服务器请用 :arm64"
