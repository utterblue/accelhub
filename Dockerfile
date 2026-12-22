# AccelHub 多阶段构建:静态 Go 二进制 + scratch 运行层
# scratch 无需拉取任何基础镜像(镜像加速仅作用于构建层 golang),
# 运行层只含静态二进制与域名清单 —— 体积最小、无 shell、无包管理器。
# syntax=docker/dockerfile:1

# ---- 构建层 ----
FROM golang:1.23-alpine AS build
# scratch 运行层不含任何系统文件,必须显式带入 CA 根证书与时区库:
# 缺少 CA 证书会导致容器内所有 HTTPS/TLS 证书校验失败(测速全部误判不可用)。
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/accelhub ./cmd/accelhub

# ---- 运行层 ----
FROM scratch
COPY --from=build /out/accelhub /accelhub
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /usr/share/zoneinfo /usr/share/zoneinfo
COPY assets/domains.yaml /config/domains.yaml

# 明确 CA 证书路径与默认时区(日志/测速时间按本地时间展示)
ENV SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt
ENV TZ=Asia/Shanghai

# 标记容器环境:界面据此禁用"热改管理端口"(端口由 -p 映射与 -addr 决定)
ENV ACCELHUB_DOCKER=1

# 注意:容器需 root 写权限 —— fnOS 部署时宿主机 /etc/hosts(root 属主)
# 绑定挂载进容器,由容器写入加速条目。管理界面仍只绑定回环端口。
EXPOSE 8787
ENTRYPOINT ["/accelhub"]
CMD ["-addr", "0.0.0.0:8787", "-config", "/config/domains.yaml"]
