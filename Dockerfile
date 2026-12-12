# Stage 1: Build Vue 3 + Tailwind static SPA on build host architecture
FROM --platform=$BUILDPLATFORM node:22-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json ./
RUN npm install --no-audit --no-fund
COPY web/ ./
RUN npm run build

# Stage 2: Cross-compile single Go binary with embedded web/dist
FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS go-builder
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY web/embed.go ./web/embed.go
COPY --from=web-builder /src/web/dist ./web/dist
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} \
    go build -trimpath -ldflags="-s -w" -o /out/loom ./cmd/loom

# Stage 3: Minimal low-memory NAS runtime with official static 7zzs (RAR5 support)
FROM alpine:3.21
ARG TARGETARCH
ARG LOOM_VERSION=v0.1.0
RUN apk add --no-cache ca-certificates tzdata xz wget su-exec
COPY scripts/install_7zip.sh /tmp/install_7zip.sh
RUN chmod +x /tmp/install_7zip.sh && /tmp/install_7zip.sh "${TARGETARCH:-amd64}" && \
    rm -f /tmp/install_7zip.sh && apk del xz
WORKDIR /app
COPY --from=go-builder /out/loom /usr/local/bin/loom
COPY scripts/entrypoint.sh /usr/local/bin/loom-entrypoint.sh
RUN chmod +x /usr/local/bin/loom-entrypoint.sh
ENV LOOM_LISTEN=:5656 \
    LOOM_DATA_DIR=/data \
    LOOM_MEDIA_ROOT=/loom \
    LOOM_WORK_DIR=/loom/.loom-work \
    LOOM_VERSION=${LOOM_VERSION} \
    PUID=1000 \
    PGID=1000 \
    GOMEMLIMIT=256MiB \
    GOGC=50
VOLUME ["/data", "/loom"]
EXPOSE 5656
HEALTHCHECK --interval=30s --timeout=5s --retries=3 CMD PORT="${LOOM_LISTEN##*:}"; wget -qO- "http://127.0.0.1:${PORT:-5656}/api/v1/health" >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/loom-entrypoint.sh"]
