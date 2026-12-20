# AccelHub 多阶段构建:静态 Go 二进制 + distroless 运行层(无 shell、无包管理器,攻击面最小)
# syntax=docker/dockerfile:1

# ---- 构建层 ----
FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/accelhub ./cmd/accelhub

# ---- 运行层 ----
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/accelhub /accelhub
COPY config/domains.yaml /config/domains.yaml

# 容器内监听 0.0.0.0(由 -p 映射到宿主机);宿主机 hosts 通过绑定挂载直通容器
EXPOSE 8787
USER nonroot:nonroot
ENTRYPOINT ["/accelhub"]
CMD ["-addr", "0.0.0.0:8787", "-config", "/config/domains.yaml"]
