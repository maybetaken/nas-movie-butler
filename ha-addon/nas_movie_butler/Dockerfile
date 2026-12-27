# One slim container with:
#   - xunlei-api (loopback HTTP adapter that talks to the Xunlei already running on your NAS)
#   - nas-movie-butler (this project's web app)
#
# It does NOT bundle a Xunlei engine, needs no privileged mode, no cap_add and
# no host mounts. The NAS's own Xunlei does the downloading.
ARG GO_IMAGE=golang:1.27-bookworm
ARG APP_VERSION=0.2.0

FROM ${GO_IMAGE} AS build
ARG APP_VERSION
ENV CGO_ENABLED=0
WORKDIR /src

COPY third_party/xunlei-api /src/xunlei-api
WORKDIR /src/xunlei-api
RUN go build -trimpath -ldflags="-s -w" -o /out/xunlei-api ./cmd/xunlei-api

COPY app /src/app
WORKDIR /src/app
RUN go build -mod=vendor -trimpath \
      -ldflags="-s -w -X main.AppVersion=${APP_VERSION}" \
      -o /out/nas-movie-butler .

FROM ${GO_IMAGE} AS certs

FROM ubuntu:24.04 AS runtime
ARG APP_VERSION=0.2.0

LABEL org.opencontainers.image.title="nas-movie-butler" \
      org.opencontainers.image.description="Family-friendly movie search, auto-follow and download helper for an existing Xunlei on your NAS" \
      org.opencontainers.image.version="${APP_VERSION}" \
      org.opencontainers.image.licenses="MIT"

ENV DEBIAN_FRONTEND=noninteractive \
    TZ=Asia/Shanghai \
    LANG=C.UTF-8 \
    LC_ALL=C.UTF-8

# ca-certificates is copied first so apt can use HTTPS mirrors (more reliable
# behind proxies and in mainland China).
COPY --from=certs /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
RUN sed -i 's|http://|https://|g' /etc/apt/sources.list.d/ubuntu.sources \
 && apt-get update -qq \
 && apt-get install -y --no-install-recommends ca-certificates tzdata bash tini jq \
 && rm -rf /var/lib/apt/lists/* \
 && ln -snf /usr/share/zoneinfo/Asia/Shanghai /etc/localtime \
 && echo "Asia/Shanghai" > /etc/timezone

COPY --from=build /out/xunlei-api /app/bin/xunlei-api
COPY --from=build /out/nas-movie-butler /app/bin/nas-movie-butler
COPY docker/entrypoint.sh /app/entrypoint.sh
RUN chmod 0755 /app/entrypoint.sh /app/bin/xunlei-api /app/bin/nas-movie-butler \
 && mkdir -p /data/app /data/xunlei-api

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
  CMD ["/app/bin/nas-movie-butler", "healthcheck"]

ENTRYPOINT ["/usr/bin/tini", "-g", "--", "/app/entrypoint.sh"]
