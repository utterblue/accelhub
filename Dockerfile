# AccelHub 多阶段构建:静态 Go 二进制 + scratch 运行层
# scratch 无需拉取任何基础镜像(镜像加速仅作用于构建层 golang),
# 运行层只含静态二进制与域名清单 —— 体积最小、无 shell、无包管理器。
# syntax=docker/dockerfile:1

# ---- 构建层 ----
FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/accelhub ./cmd/accelhub

# ---- 运行层 ----
FROM scratch
COPY --from=build /out/accelhub /accelhub
COPY assets/domains.yaml /config/domains.yaml

# 标记容器环境:界面据此禁用"热改管理端口"(端口由 -p 映射与 -addr 决定)
ENV ACCELHUB_DOCKER=1

# 注意:容器需 root 写权限 —— fnOS 部署时宿主机 /etc/hosts(root 属主)
# 绑定挂载进容器,由容器写入加速条目。管理界面仍只绑定回环端口。
EXPOSE 8787
ENTRYPOINT ["/accelhub"]
CMD ["-addr", "0.0.0.0:8787", "-config", "/config/domains.yaml"]
