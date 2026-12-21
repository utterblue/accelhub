# sync-dockerhub.ps1
# 一键把当前代码构建为多架构镜像(linux/amd64 + linux/arm64)并推送到 Docker Hub。
#
# 用法(在任意目录执行均可,脚本会自动定位项目根目录):
#   powershell -ExecutionPolicy Bypass -File scripts\sync-dockerhub.ps1
#   powershell -ExecutionPolicy Bypass -File scripts\sync-dockerhub.ps1 -Tag v1.2.0
#   powershell -ExecutionPolicy Bypass -File scripts\sync-dockerhub.ps1 -DryRun
#
# 参数:
#   -User        Docker Hub 用户名,默认 utterblueme
#   -Repo        镜像仓库名,默认 accelhub
#   -Tag         额外推送的版本标签,默认自动取最新 git tag(如 v1.2.0);始终同时推送 latest
#   -Platforms   目标平台,默认 linux/amd64,linux/arm64
#   -NoCache     构建时不使用缓存
#   -WaitSeconds 等待 Docker 引擎就绪的最长秒数,默认 180
#   -DryRun      只打印将要执行的步骤,不实际构建推送

param(
    [string]$User = "utterblueme",
    [string]$Repo = "accelhub",
    [string]$Tag = "",
    [string]$Platforms = "linux/amd64,linux/arm64",
    [switch]$NoCache,
    [int]$WaitSeconds = 180,
    [switch]$DryRun
)

$ErrorActionPreference = "Continue"
try { [Console]::OutputEncoding = [System.Text.Encoding]::UTF8 } catch {}

$root = Split-Path -Parent $PSScriptRoot   # accelhub/ 项目根目录

function Write-Step([string]$msg) { Write-Host "==> $msg" -ForegroundColor Cyan }
function Write-Ok([string]$msg)   { Write-Host "  OK  $msg" -ForegroundColor Green }
function Write-Warn([string]$msg) { Write-Host "  !!  $msg" -ForegroundColor Yellow }
function Write-Err([string]$msg)  { Write-Host "  XX  $msg" -ForegroundColor Red }

function Test-DockerEngine {
    & docker info *> $null
    return ($LASTEXITCODE -eq 0)
}

function Start-DockerDesktop {
    $candidates = @(
        (Join-Path $env:ProgramFiles "Docker\Docker\Docker Desktop.exe"),
        (Join-Path ${env:ProgramFiles(x86)} "Docker\Docker\Docker Desktop.exe")
    ) | Where-Object { $_ -and (Test-Path $_) }
    $exe = $candidates | Select-Object -First 1
    if (-not $exe) { return $false }
    Write-Step "Docker 引擎未运行,正在启动 Docker Desktop ..."
    try {
        Start-Process -FilePath $exe | Out-Null
        return $true
    } catch {
        Write-Warn "启动 Docker Desktop 失败: $($_.Exception.Message)"
        return $false
    }
}

function Wait-DockerEngine([int]$Seconds) {
    $deadline = (Get-Date).AddSeconds($Seconds)
    while ((Get-Date) -lt $deadline) {
        if (Test-DockerEngine) { return $true }
        Start-Sleep -Seconds 3
    }
    return $false
}

function Get-DefaultTag {
    # 优先取 git 最新 tag(如 v1.2.0)
    $git = Get-Command git -ErrorAction SilentlyContinue
    if ($git) {
        $t = & git -C $root describe --tags --abbrev=0 2>$null
        if ($LASTEXITCODE -eq 0 -and $t) { return $t.Trim() }
    }
    # 回退:从内嵌 UI 的版本号读取
    $ui = Join-Path $root "ui\index.html"
    if (Test-Path $ui) {
        $m = Select-String -Path $ui -Pattern "AccelHub\s+v(\d+\.\d+\.\d+)" -ErrorAction SilentlyContinue | Select-Object -First 1
        if ($m) { return "v" + $m.Matches[0].Groups[1].Value }
    }
    return ""
}

function Test-DockerHubLogin {
    $cfgPath = Join-Path $env:USERPROFILE ".docker\config.json"
    if (-not (Test-Path $cfgPath)) { return $false }
    try {
        $cfg = Get-Content -Raw -Encoding UTF8 $cfgPath | ConvertFrom-Json
        if (-not $cfg.auths) { return $false }
        foreach ($p in $cfg.auths.PSObject.Properties) {
            if ($p.Name -match "index\.docker\.io|registry-1\.docker\.io|docker\.io") { return $true }
        }
    } catch {}
    return $false
}

function Invoke-DockerLogin {
    Write-Step "未检测到 Docker Hub 登录状态,请登录(输入密码时不回显)"
    $u = Read-Host "Docker Hub 用户名(回车使用 $User)"
    if (-not $u) { $u = $User }
    $sec = Read-Host "Docker Hub 密码 / Access Token" -AsSecureString
    $bstr = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($sec)
    try {
        $plain = [Runtime.InteropServices.Marshal]::PtrToStringAuto($bstr)
    } finally {
        [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($bstr)
    }
    if (-not $plain) { Write-Err "密码为空,已取消"; return $false }
    $plain | & docker login --username $u --password-stdin
    return ($LASTEXITCODE -eq 0)
}

function Invoke-DockerPushWithRetry([string]$Image, [int]$Tries = 5) {
    for ($i = 1; $i -le $Tries; $i++) {
        & docker push $Image
        if ($LASTEXITCODE -eq 0) { return $true }
        Write-Warn "推送 $Image 第 $i/$Tries 次失败,5 秒后重试 ..."
        Start-Sleep -Seconds 5
    }
    return $false
}

# ---------- 1. 确定标签 ----------
if (-not $Tag) { $Tag = Get-DefaultTag }
$latestRef = "${User}/${Repo}:latest"
$versionRef = if ($Tag -and $Tag -ne "latest") { "${User}/${Repo}:${Tag}" } else { "" }
$tags = @($latestRef)
if ($versionRef) { $tags += $versionRef }

Write-Host ""
Write-Host "  AccelHub -> Docker Hub 一键同步" -ForegroundColor White
Write-Host "  项目目录 : $root"
Write-Host "  镜像标签 : $($tags -join ', ')"
Write-Host "  目标平台 : $Platforms"
Write-Host ""

# ---------- 2. DryRun ----------
if ($DryRun) {
    Write-Step "[DryRun] 将执行:"
    Write-Host "  docker buildx build --platform $Platforms --push $((@($tags | ForEach-Object { "-t $_" })) -join ' ') $root"
    Write-Ok "DryRun 完成,未实际构建/推送"
    exit 0
}

# ---------- 3. 检查 Docker 引擎 ----------
$dockerCmd = Get-Command docker -ErrorAction SilentlyContinue
if (-not $dockerCmd) {
    Write-Err "未找到 docker 命令,请先安装并启动 Docker Desktop。"
    exit 1
}

if (-not (Test-DockerEngine)) {
    if (-not (Start-DockerDesktop)) {
        Write-Err "Docker 引擎不可用,且未找到 Docker Desktop,请手动启动后重试。"
        exit 1
    }
    if (-not (Wait-DockerEngine $WaitSeconds)) {
        Write-Err "等待 Docker 引擎超时($WaitSeconds 秒),请确认 Docker Desktop 已正常启动后重试。"
        exit 1
    }
}
Write-Ok "Docker 引擎运行中"

# ---------- 4. 检查登录 ----------
if (-not (Test-DockerHubLogin)) {
    if (-not (Invoke-DockerLogin)) {
        Write-Err "Docker Hub 登录失败,已终止。"
        exit 1
    }
}
Write-Ok "Docker Hub 已登录"

# ---------- 5. 构建并推送(多架构优先) ----------
Write-Step "构建并推送多架构镜像(首次构建 arm64 需模拟,可能较慢)..."
$buildArgs = @("buildx", "build", "--platform", $Platforms, "--push")
if ($NoCache) { $buildArgs += "--no-cache" }
foreach ($t in $tags) { $buildArgs += @("-t", $t) }
$buildArgs += $root

$pushed = $false
for ($i = 1; $i -le 3; $i++) {
    & docker @buildArgs
    if ($LASTEXITCODE -eq 0) { $pushed = $true; break }
    Write-Warn "多架构构建推送第 $i/3 次失败"
    if ($i -lt 3) { Start-Sleep -Seconds 5 }
}

if ($pushed) {
    Write-Ok "多架构镜像已推送"
} else {
    # ---------- 6. 回退:逐架构构建 + docker push ----------
    Write-Warn "多架构 buildx 推送失败,回退到逐架构构建 + docker push ..."

    $amdRef = "${User}/${Repo}:amd64"
    $armRef = "${User}/${Repo}:arm64"

    Write-Step "[回退 1/2] 构建并推送 amd64 ..."
    & docker buildx build --platform linux/amd64 --load -t $amdRef $root
    if ($LASTEXITCODE -ne 0) { Write-Err "amd64 构建失败"; exit 1 }
    if (-not (Invoke-DockerPushWithRetry $amdRef)) { Write-Err "amd64 推送失败"; exit 1 }
    Write-Ok "amd64 已推送($amdRef)"

    Write-Step "[回退 2/2] 构建并推送 arm64 ..."
    $tar = Join-Path $env:TEMP "accelhub-arm64.tar"
    if (Test-Path $tar) { Remove-Item -Force $tar }
    & docker buildx build --platform linux/arm64 --output "type=docker,dest=$tar" -t $armRef $root
    if ($LASTEXITCODE -ne 0) { Write-Err "arm64 构建失败"; exit 1 }
    & docker load -i $tar *> $null
    if ($LASTEXITCODE -ne 0) { Write-Err "arm64 load 失败"; exit 1 }
    # 回退路径下 latest/版本标签指向 amd64(单架构),ARM 用户请拉取 :arm64
    & docker tag $amdRef $latestRef
    if (-not (Invoke-DockerPushWithRetry $latestRef)) { Write-Err "latest 推送失败"; exit 1 }
    if ($versionRef) {
        & docker tag $amdRef $versionRef
        if (-not (Invoke-DockerPushWithRetry $versionRef)) { Write-Err "$Tag 推送失败"; exit 1 }
    }
    if (-not (Invoke-DockerPushWithRetry $armRef)) { Write-Err "arm64 推送失败"; exit 1 }
    Remove-Item -Force $tar -ErrorAction SilentlyContinue
    Write-Warn "已按回退方案推送:latest/$Tag 为 amd64,ARM 请使用 :arm64"
}

# ---------- 7. 结果 ----------
Write-Host ""
Write-Ok "同步完成: https://hub.docker.com/r/$User/$Repo"
Write-Host "  已推送标签: $($tags -join ', ')"
Write-Host "  拉取命令  : docker pull $latestRef"
exit 0
