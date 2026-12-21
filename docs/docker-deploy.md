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
# 1. 拉取镜像
# x86_64 服务器(大多数 fnOS NAS):
docker pull utterblueme/accelhub:latest
# ARM64 NAS(树莓派/ARM 主机等):
docker pull utterblueme/accelhub:arm64

# 2. 运行(宿主机 hosts 直通容器)
docker run -d --name accelhub --restart unless-stopped \
  -p 127.0.0.1:8787:8787 \
  -v /etc/hosts:/etc/hosts \
  utterblueme/accelhub:latest   # ARM 请改为 :arm64
```

或用 compose(见仓库根 `docker-compose.yml`):

```bash
docker compose up -d
```

## 访问管理界面

- 本机:`http://127.0.0.1:8787`
- 远程:经 fnOS 自带的安全入口/反向代理转发到 8787(**不要把 8787
  直接暴露公网**;Token 鉴权在后续版本提供)

> **端口修改**:容器内的管理端口由端口映射与启动参数决定,网页"关于"页里的
> 端口修改卡片在容器环境中会被锁定。需要换端口时,同时修改 `-p 127.0.0.1:8787:8787`
> (或 compose 的 `ports`)与启动参数 `-addr 0.0.0.0:8787` 为同一端口后重启容器。

## 权限说明

绑定挂载的宿主机 `/etc/hosts` 属主为 root,容器需 root 写权限;
镜像默认以 root 运行(仅此一个写文件的需求,管理界面只绑定回环)。
测速仅建立 TCP/TLS 握手,不终止 HTTPS,无中间人风险。

## 更新

```bash
docker compose pull && docker compose up -d
```

> **架构说明**:`latest` 为 amd64 镜像;x86_64 服务器直接使用,
> ARM64 NAS 请在 compose 中将镜像改为 `utterblueme/accelhub:arm64`。

## 镜像来源

- Docker Hub:`utterblueme/accelhub:latest`(多架构,amd64/arm64 均可直接使用)
- GitHub Container Registry:`ghcr.io/utterblue/accelhub:latest`(多架构镜像,作为备用/同步源)

推送 `v*` 标签后由 GitHub Actions 自动构建并同步推送以上镜像;本地推送脚本仍可使用。

## 自建于 Docker Hub

```bash
# 在仓库根目录执行(脚本已处理 amd64/arm64 分别构建与推送,
# latest 指向 amd64;网络受限环境同样适用)
powershell -ExecutionPolicy Bypass -File scripts\push-dockerhub.ps1
```
