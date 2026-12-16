# syntax=docker/dockerfile:1
#
# BookServer image: one static Go binary with the web UI embedded.
# The build stages run on the build machine's own platform and cross-compile,
# so building the arm64 image (Raspberry Pi) does not need slow emulation.
#
#   docker build -t bookserver .
#   docker run -d -p 8200:8200 -v bookserver-data:/data bookserver

# ---- web UI -----------------------------------------------------------------
FROM --platform=$BUILDPLATFORM node:24-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-fund --no-audit
COPY web/ ./
RUN npm run build && find dist -name '*.map' -delete

# ---- server -----------------------------------------------------------------
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS server
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY server/ ./
COPY --from=web /src/web/dist/ ./internal/webui/dist/
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" \
      -o /out/bookserver ./cmd/bookserver

# ---- runtime ----------------------------------------------------------------
FROM alpine:3
RUN apk add --no-cache ca-certificates tzdata \
 && adduser -D -H -u 1000 bookserver \
 && mkdir /data && chown bookserver:bookserver /data
COPY --from=server /out/bookserver /usr/local/bin/bookserver

USER bookserver
ENV BOOKSERVER_ADDR=:8200 \
    BOOKSERVER_DATA=/data \
    BOOKSERVER_WORKERS=2
VOLUME /data
EXPOSE 8200
HEALTHCHECK --interval=30s --timeout=5s --start-period=60s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8200/api/health || exit 1
ENTRYPOINT ["/usr/local/bin/bookserver"]
