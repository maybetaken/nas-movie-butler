# syntax=docker/dockerfile:1.7
# LEGACY embedded mode: bundles xlp (Xunlei engine) + xunlei-api + web app.
# The default Dockerfile in the repository root connects to an existing NAS Xunlei instead.
# Build with: docker build -f docker/embedded/Dockerfile -t nas-movie-butler:embedded .
# One container with:
#   - xlp (Xunlei engine, built from the pinned cnk3x/xunlei source)
#   - xunlei-api (loopback HTTP adapter for Xunlei)
#   - nas-movie-butler (this project's web app)
#
# The build stage intentionally uses the target platform's own Go toolchain
# (no cross-compilation ARG magic) so plain `docker build`, Docker Compose and
# Home Assistant's builder all produce binaries matching the image architecture.
ARG GO_IMAGE=golang:1.27-bookworm

FROM ${GO_IMAGE} AS build
ARG APP_VERSION=0.2.0
ENV CGO_ENABLED=0
WORKDIR /src

COPY third_party/xlp /src/xlp
WORKDIR /src/xlp
RUN go build -mod=vendor -trimpath -ldflags="-s -w" -o /out/xlp ./cmd/xlp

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
      org.opencontainers.image.description="Family-friendly movie search and Xunlei download helper with automatic source fallback" \
      org.opencontainers.image.version="${APP_VERSION}" \
      org.opencontainers.image.licenses="MIT"

ENV DEBIAN_FRONTEND=noninteractive \
    TZ=Asia/Shanghai \
    LANG=C.UTF-8 \
    LC_ALL=C.UTF-8

# ca-certificates is copied first so apt can use HTTPS mirrors (more reliable
# behind proxies and in mainland China). cifs-utils enables optional NAS SMB mounts.
COPY --from=certs /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
RUN sed -i 's|http://|https://|g' /etc/apt/sources.list.d/ubuntu.sources \
 && apt-get update -qq \
 && apt-get install -y --no-install-recommends \
      ca-certificates tzdata bash tini jq util-linux cifs-utils \
 && rm -rf /var/lib/apt/lists/* \
 && ln -snf /usr/share/zoneinfo/Asia/Shanghai /etc/localtime \
 && echo "Asia/Shanghai" > /etc/timezone

COPY --from=build /out/xlp /app/bin/xlp
COPY --from=build /out/xunlei-api /app/bin/xunlei-api
COPY --from=build /out/nas-movie-butler /app/bin/nas-movie-butler
COPY docker/embedded/entrypoint.sh /app/entrypoint.sh
RUN chmod 0755 /app/entrypoint.sh /app/bin/xlp /app/bin/xunlei-api /app/bin/nas-movie-butler \
 && mkdir -p /data/app /data/xunlei /data/xunlei-api /xunlei/data /xunlei/downloads

EXPOSE 8080 2345

HEALTHCHECK --interval=30s --timeout=5s --start-period=45s --retries=3 \
  CMD ["/app/bin/nas-movie-butler", "healthcheck"]

ENTRYPOINT ["/usr/bin/tini", "-g", "--", "/app/entrypoint.sh"]
