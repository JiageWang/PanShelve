# Stage 1: 构建前端
FROM node:22-alpine AS web-builder
WORKDIR /src
COPY package.json package-lock.json ./
COPY web/package.json web/
RUN npm ci --no-audit --no-fund
COPY web/ web/
RUN npm run build --workspace=web

# Stage 2: 编译 Go 单二进制（内嵌前端，纯 Go SQLite 免 CGO）
FROM golang:1.27-alpine AS go-builder
ARG TARGETOS=linux
ARG TARGETARCH=amd64
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY main.go ./
COPY internal/ internal/
COPY --from=web-builder /src/web/dist ./web/dist
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/panshelve .

# Stage 3: 极简运行时镜像（不内置浏览器，授权由用户访问页面的浏览器完成）
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata gosu unzip \
    && adduser -D -u 1000 appuser
COPY --from=go-builder /out/panshelve /usr/local/bin/panshelve
RUN printf '%s\n' \
    '#!/bin/sh' \
    'set -e' \
    'if [ -n "$PUID" ] && [ "$PUID" != "0" ]; then' \
    '  chown -R "$PUID:$PGID" /data 2>/dev/null || true' \
    '  for d in $WRITABLE_DIRS; do' \
    '    [ -d "$d" ] && chown "$PUID:$PGID" "$d" 2>/dev/null || true' \
    '  done' \
    '  exec gosu "$PUID:$PGID" /usr/local/bin/panshelve' \
    'fi' \
    'exec /usr/local/bin/panshelve' \
    > /usr/local/bin/entrypoint.sh && chmod +x /usr/local/bin/entrypoint.sh

ENV DATA_DIR=/data \
    PORT=8099 \
    TZ=Asia/Shanghai
VOLUME ["/data"]
EXPOSE 8099
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
