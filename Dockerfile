FROM node:24-alpine AS web-builder
WORKDIR /web
COPY web/package.json web/package-lock.json* ./
RUN npm ci || npm install
COPY web/ ./
RUN npm run build

FROM golang:1.27-alpine AS builder
ARG GOPROXY="https://goproxy.cn|https://mirrors.aliyun.com/goproxy|https://goproxy.io|https://proxy.golang.org,direct"
ENV GOPROXY="${GOPROXY}"
ENV GO111MODULE=on
WORKDIR /src
COPY . .
COPY --from=web-builder /static/dist ./static/dist
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    if [ -s geokeep ]; then \
        echo "Binary already exists, skipping build"; \
        chmod +x geokeep; \
        cp geokeep /geokeep; \
    else \
        echo "Building Go binary from source"; \
        i=1; \
        until go mod download; do \
            if [ "$i" -ge 3 ]; then exit 1; fi; \
            echo "go mod download failed (attempt $i), retrying..."; \
            i=$((i + 1)); \
            sleep 2; \
        done; \
        CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags='-s -w' -o /geokeep .; \
    fi

FROM alpine:3.21
COPY --from=builder /geokeep /geokeep
RUN chmod 755 /geokeep
ARG TZ="Asia/Shanghai"
ENV TZ=${TZ}
RUN sed -i 's/dl-cdn.alpinelinux.org/mirrors.tuna.tsinghua.edu.cn/g' /etc/apk/repositories && \
    apk --no-cache add ca-certificates tzdata && \
    cp /usr/share/zoneinfo/${TZ} /etc/localtime && echo "${TZ}" > /etc/timezone

ARG UID=1000
ARG GID=1000

RUN if getent group ${GID} >/dev/null 2>&1; then \
        group_name=$(getent group ${GID} | cut -d: -f1); \
    else \
        group_name="geokeep"; \
        addgroup -g ${GID} -S ${group_name}; \
    fi && \
    if getent passwd ${UID} >/dev/null 2>&1; then \
        user_name=$(getent passwd ${UID} | cut -d: -f1); \
    else \
        user_name="geokeep"; \
        adduser -u ${UID} -G "${group_name}" -S -D -H ${user_name}; \
    fi && \
    mkdir -p /log /resource && \
    chown -R ${UID}:${GID} /log /resource && \
    chmod 700 /log /resource

VOLUME /log
VOLUME /resource
WORKDIR /
USER ${UID}:${GID}
HEALTHCHECK --interval=30s --timeout=5s --retries=3 CMD wget -q -O /dev/null http://127.0.0.1:7675/api/ping || exit 1
CMD ["/geokeep"]
