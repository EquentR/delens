# syntax=docker/dockerfile:1

# 第一阶段：构建内嵌前端管理控制台（静态资源架构无关，可在构建宿主机架构直接运行）
FROM --platform=$BUILDPLATFORM node:22-alpine AS web-builder

WORKDIR /src/web
COPY web/package.json web/pnpm-lock.yaml ./
RUN npm install -g pnpm@12.23.0 && pnpm install --frozen-lockfile

COPY web/ ./
RUN mkdir -p /src/internal/webui/assets && pnpm run build

# 第二阶段：交叉编译纯 Go 静态二进制（内嵌前端与数据库迁移文件）
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS go-builder

ARG TARGETOS=linux
ARG TARGETARCH=amd64

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY --from=web-builder /src/internal/webui/assets ./internal/webui/assets

RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/delens ./cmd/server

# 第三阶段：基于 Alpine 的精简运行镜像，包含常用运行依赖与网络/诊断调试工具
FROM alpine:3.21

RUN apk add --no-cache \
        ca-certificates \
        tzdata \
        curl \
        bash \
        jq \
        bind-tools \
        netcat-openbsd \
        iputils \
    && addgroup -S delens \
    && adduser -S -G delens -H -D delens \
    && mkdir -p /etc/delens /var/log/delens \
    && chown -R delens:delens /etc/delens /var/log/delens

COPY --from=go-builder /out/delens /usr/local/bin/delens
COPY docs/examples/server.example.yaml docs/examples/config.import.example.json /etc/delens/

ENV TZ=UTC

WORKDIR /etc/delens
USER delens

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD curl -fsS http://127.0.0.1:8080/healthz || exit 1

ENTRYPOINT ["/usr/local/bin/delens"]
CMD ["serve"]
