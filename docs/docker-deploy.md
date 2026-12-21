# AccelHub Docker 部署指南(飞牛 OS / 任意 Linux)

## 原理:容器如何加速宿主机

AccelHub 的加速动作是"改写系统 hosts"。容器有自己的文件系统,
直接写容器内的 `/etc/hosts` 对宿主机无效。因此部署时把**宿主机的
`/etc/hosts` 绑定挂载进容器**(`-v /etc/hosts:/etc/hosts`):

```
fnOS 宿主机 /etc/hosts  ←── 绑定挂载 ──→  容器 /etc/hosts
        ↑                                    │
        └──── 容器内测速选优后写入,宿主机立即生效 ────┘
```

对 hosts 的修改即时作用于宿主机,git / Docker 等所有客户端透明加速。

## 一键部署(fnOS Docker 管理界面或 SSH)

```bash
# 1. 拉取镜像(多架构,amd64 / arm64 通用)
docker pull ghcr.io/utterblue/accelhub:latest
# 备用地址(旧 Docker Hub 仓库,若未同步可能不是最新版):
# docker pull utterblueme/accelhub:latest

# 2. 运行(宿主机 hosts 直通容器)
docker run -d --name accelhub --restart unless-stopped \
  -p 8787:8787 \
  -v /etc/hosts:/etc/hosts \
  ghcr.io/utterblue/accelhub:latest
```

或用 compose(见仓库根 `docker-compose.yml`):

```bash
docker compose up -d
```

## 访问管理界面

- 本机/局域网:`http://<NAS-IP>:8787`(compose 默认 `- 8787:8787`,直接绑定所有网卡,便于部署)
- 公网访问:请经 fnOS 自带的安全入口/反向代理转发并加鉴权(**管理界面暂无 Token 鉴权,直接暴露公网有风险**)

> **端口修改**:容器内的管理端口由端口映射与启动参数决定,网页"关于"页里的
> 端口修改卡片在容器环境中会被锁定。需要换端口时,同时修改 `-p 8787:8787`
> (或 compose 的 `ports`)与启动参数 `-addr 0.0.0.0:8787` 为同一端口后重启容器。

## 权限说明

绑定挂载的宿主机 `/etc/hosts` 属主为 root,容器需 root 写权限;
镜像默认以 root 运行(仅此一个写文件的需求,管理界面只绑定回环)。
测速仅建立 TCP/TLS 握手,不终止 HTTPS,无中间人风险。

## 更新

```bash
docker compose pull && docker compose up -d
```

> **架构说明**:`latest` 现为多架构镜像(OCI Image Index,同时包含 linux/amd64
> 与 linux/arm64),x86_64 与 ARM64 服务器均直接拉取 `:latest` 即可。

## 镜像来源

**主镜像(GHCR,推荐)**:`ghcr.io/utterblue/accelhub:latest`(或 `:v1.2.0`)
—— 公开可匿名拉取、真多架构(amd64+arm64 一个标签),随 `v*` 版本自动更新。

**同步镜像(Docker Hub,备用)**:`utterblueme/accelhub:latest` / `:1.2.0`——
与 GHCR 同源代码,经 CI 双推或下方脚本同步保持一致;网络不便访问 GHCR 时使用。

推送 `v*` 标签后由 GitHub Actions 自动构建并推送 GHCR。若要 Docker Hub 自动同步,
在 GitHub 仓库 Settings → Secrets and variables → Actions 中添加
`DOCKERHUB_USERNAME`(utterblueme)与 `DOCKERHUB_TOKEN`(Docker Hub Access Token),
之后每次发布两边自动一致;未配置时用下方脚本手动同步。

## 一键同步到 Docker Hub

**方式一(推荐,双击即可)**:在项目 `scripts/` 目录双击 `sync-dockerhub.cmd`。

脚本会自动:检测并启动 Docker Desktop → 检查 Docker Hub 登录(未登录则提示输入账号/Token)→
读取最新 git 标签作为版本号 → 构建 `linux/amd64 + linux/arm64` 多架构镜像并推送
`utterblueme/accelhub:latest` 与 `utterblueme/accelhub:<版本>`。
若多架构推送因网络失败,会自动回退为逐架构构建 + `docker push`(此时 `latest`/版本标签为 amd64,ARM 请用 `:arm64`)。

**方式二(命令行)**:

```powershell
# 在 accelhub 目录执行
powershell -ExecutionPolicy Bypass -File scripts\sync-dockerhub.ps1
# 指定版本标签 / 不使用缓存 / 只预览步骤
powershell -ExecutionPolicy Bypass -File scripts\sync-dockerhub.ps1 -Tag v1.2.0 -NoCache
powershell -ExecutionPolicy Bypass -File scripts\sync-dockerhub.ps1 -DryRun
```

> 旧脚本名 `scripts\push-dockerhub.ps1` 保留并自动转发到 `sync-dockerhub.ps1`。
> 需要本机 Docker Desktop 已安装且能访问 Docker Hub(登录凭据读取自 `~/.docker/config.json`)。
