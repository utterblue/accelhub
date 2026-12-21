# sync-to-github.ps1
# 一键:创建/复用 utterblue/accelhub 仓库并通过 GitHub API 同步全部文件。
# 本机未安装 git,故走 gh api contents 接口逐文件上传。
# 大文件(base64 超过 ~20KB)会超 Windows 命令行长度上限,统一用 --input JSON 请求体;
# 更新已存在文件时自动携带其 sha(GET 404 即新建文件)。
#
# 用法(在仓库父目录执行):
#   powershell -ExecutionPolicy Bypass -File accelhub\scripts\sync-to-github.ps1
#   powershell -ExecutionPolicy Bypass -File accelhub\scripts\sync-to-github.ps1 -Private

param(
    [string]$Owner = "utterblue",
    [string]$Repo  = "accelhub",
    [switch]$Private
)

# 注意:gh 的正常信息也走 stderr,故全程使用 Continue 偏好,仅以退出码判断成败。
$ErrorActionPreference = "Continue"
$root = Split-Path -Parent $PSScriptRoot          # accelhub/ 目录

# 0. 前置检查:gh 必须已登录
gh auth status *> $null
if ($LASTEXITCODE -ne 0) {
    Write-Error "gh 未登录。请先在终端运行: gh auth login"
    exit 1
}

# 1. 创建仓库(已存在则跳过)。
#    注意:gh 把"仓库已存在"也写在 stderr,配合 Stop 偏好会中止脚本,
#    故此处临时切回 Continue,仅以退出码判断。
$ErrorActionPreference = "Continue"
$visibility = if ($Private) { "private" } else { "public" }
gh repo create "$Owner/$Repo" --$visibility --description "GitHub & Docker Hub 访问加速工具(Windows / 飞牛OS 双平台)" *> $null
if ($LASTEXITCODE -ne 0) {
    Write-Host "仓库已存在,继续同步文件。"
}

# 2. 遍历全部文件,经 contents API 上传
$files = Get-ChildItem -LiteralPath $root -Recurse -File |
    Where-Object { $_.FullName -notmatch '\\\.git\\' -and $_.FullName -notmatch '\\dist\\' -and $_.Extension -ne '.exe' }

$total = $files.Count
$i = 0
foreach ($f in $files) {
    $i++
    $rel = $f.FullName.Substring($root.Length + 1).Replace('\', '/')
    $content = [Convert]::ToBase64String([IO.File]::ReadAllBytes($f.FullName))

    # 更新已存在文件需携带其 sha;GET 失败说明可能是新建文件(API 偶发 404,重试兜底)
    $sha = $null
    $uploaded = $false
    for ($try = 1; $try -le 3 -and -not $uploaded; $try++) {
        $sha = $null
        gh api "repos/$Owner/$Repo/contents/$rel" *> $null
        if ($LASTEXITCODE -eq 0) {
            $sha = (gh api "repos/$Owner/$Repo/contents/$rel" | ConvertFrom-Json).sha
        }

        $bodyHash = @{ message = "sync: $rel"; content = $content }
        if ($sha) { $bodyHash.sha = $sha }
        $body = $bodyHash | ConvertTo-Json
        $tmp = Join-Path $env:TEMP "accelhub-body-$i.json"
        [IO.File]::WriteAllText($tmp, $body, [System.Text.UTF8Encoding]::new($false))

        gh api "repos/$Owner/$Repo/contents/$rel" --method PUT --input $tmp *> $null
        if ($LASTEXITCODE -eq 0) {
            $uploaded = $true
        } elseif ($try -eq 3) {
            Write-Host "上传失败:$rel" -ForegroundColor Red
            exit 1
        }
    }
    Write-Host ("[{0}/{1}] {2}" -f $i, $total, $rel)
}

Write-Host "`n同步完成: https://github.com/$Owner/$Repo"
