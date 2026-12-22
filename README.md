# AccelHub

GitHub 与 Docker Hub 访问加速工具(Windows / 飞牛 OS 双平台)。

![platform](https://img.shields.io/badge/platform-Windows%20%7C%20fnOS-blue) ![license](https://img.shields.io/badge/license-MIT-green) ![lang](https://img.shields.io/badge/lang-Go-00ADD8)

## 是什么

AccelHub 通过 **hosts 直连加速**提升 GitHub 与 Docker Hub 的访问速度与可用性：

- 从系统 DNS、多个 DoH 来源(阿里 DNS、腾讯 DNSPod、Cloudflare、Google)并发采集候选 IP,并始终并入内置可信种子 IP(对抗 DNS 污染,尤其 Docker Hub),实测 TCP/TLS 延迟与证书后选优写入系统 hosts;
- 后台健康巡检:定时校验 hosts 中已生效 IP 的可用性,连续异常自动重新测速并切换 IP,缓解线路变化导致的"时好时坏";
- 工作在 DNS/IP 层,**不终止、不解密 HTTPS**,TLS 证书校验不受影响,无中间人风险;
- Windows 与飞牛 OS(fnOS)同一套代码;fnOS 无头模式以 Web 界面管理(仅绑定 127.0.0.1);
- 管理界面端口 `8787` 只是本机页面访问端口,**不是代理端口**,hosts 加速无需设置任何系统代理;可在界面"关于 → 管理界面端口"修改并持久化;
- 加速总览的"域名测速清单"实时显示每个域名的测速中/当前 IP/延迟/备用 IP/失败原因与 hosts 真实生效状态,运行日志仅保留站点级记录;
- 一键关闭并完整还原 hosts,不留残留。

> 原理详见 [docs/软件开发说明书.md](docs/软件开发说明书.md)。

## 加速范围

| 站点 | 域名数 | 覆盖 |
|---|---|---|
| GitHub | 14 | 主页/clone、API、raw、Release 下载、codeload、静态资源、Gist、头像/图片/媒体资源 |
| Docker Hub | 5 | registry API、认证、blob 下载、Web 管理页 |

域名清单外置于 [assets/domains.yaml](assets/domains.yaml),可自行增删。

> 说明:hosts 直连只能绕开 DNS 污染,无法绕过 SNI/域名阻断。若所在网络对 Docker Hub 域名做 TLS 握手阻断,任何真实 IP 都会校验失败(清单会显示"TLS 校验全部失败(线路可能被阻断)"),此时需配合代理使用。

## 构建

```bash
# Windows x64(必须加 -H=windowsgui,否则启动时会弹出终端窗口)
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-H=windowsgui -s -w" -o dist/accelhub.exe ./cmd/accelhub
# 或使用构建脚本
powershell -ExecutionPolicy Bypass -File scripts/build-windows.ps1

# fnOS(Debian 系)
GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/accelhub-amd64 ./cmd/accelhub
GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o dist/accelhub-arm64 ./cmd/accelhub
```

## 目录结构

```
accelhub/
├── cmd/accelhub/      # 程序入口
├── internal/
│   ├── config/        # 域名清单与设置加载
│   ├── collector/     # IP 采集(系统 DNS + DoH)
│   ├── speedtest/     # 并发测速引擎
│   ├── hosts/         # hosts 标记块管理(备份/原子写/还原)
│   ├── api/           # Web 管理界面 HTTP API(loopback)
│   └── log/           # 本地日志
├── ui/                # Web 界面(go:embed 内嵌)
├── config/            # domains.yaml 域名清单
└── docs/              # 设计文档
```

## Docker 部署(飞牛 OS)

宿主机 `/etc/hosts` 绑定挂载进容器,容器内测速选优写入后**宿主机立即生效**:

```bash
docker run -d --name accelhub --restart unless-stopped \
  -p 8787:8787 \
  -v /etc/hosts:/etc/hosts \
  ghcr.io/utterblue/accelhub:latest
```

或 `docker compose up -d`(见 `docker-compose.yml`)。镜像为多架构(amd64/arm64),备用地址 `utterblueme/accelhub:latest`。详见 [docs/docker-deploy.md](docs/docker-deploy.md)。

推送 `v*` 标签后由 GitHub Actions 自动构建 Windows 程序并发布 Release(附 `accelhub.exe`),同时推送多架构 Docker 镜像到 GHCR;在仓库 Secrets 配置 `DOCKERHUB_USERNAME` / `DOCKERHUB_TOKEN` 后会同步推送 Docker Hub。

一键同步 Docker Hub:双击 `scripts\sync-dockerhub.cmd`(或执行 `powershell -ExecutionPolicy Bypass -File scripts\sync-dockerhub.ps1`),自动构建 amd64/arm64 多架构镜像并推送 `latest` 与当前 git 标签版本。

## Windows 安装

NSIS 安装包一键完成:安装程序 → 安装 Windows 服务(开机自启)→ 启动服务 → 桌面快捷方式打开 Web 管理界面;卸载时自动还原 hosts 并卸载服务。

```bash
# 构建安装包(NSIS)
powershell -ExecutionPolicy Bypass -File scripts/build-windows.ps1
makensis /DACCelHUB_EXE=<accelhub.exe 绝对路径> installer/installer.nsi
# 产物:dist/accelhub-setup.exe(右键"以管理员身份运行"安装)
```

安装后:`http://127.0.0.1:8787` 管理;服务名 `AccelHub`(services.msc 可查)。

直接运行 `accelhub.exe` 时,程序会在启动阶段请求一次管理员授权(UAC)以写入系统 hosts;运行期间的开关、刷新 hosts 均直接生效,不再重复弹 UAC。端口设置保存在 `%AppData%\AccelHub\settings.json`。

## 安全说明

- 管理界面仅监听 127.0.0.1:8787;远程访问请经 fnOS 安全入口转发并启用 Token;
- 无遥测、无上报,数据不出本机;
- 测速仅建立 TCP/TLS 握手与 HEAD 请求,无副作用。
