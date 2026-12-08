# SPDX-License-Identifier: GPL-2.0-or-later
#
# HermesOnline — multi-stage image for the Hermes-Lite 2 remote station.
#
#   docker build -t hermes-online:latest .
#
# Stages: web (Vite bundle) -> native (libwdsp.so, WDSP 2.11 + NR3 + NR4)
# -> go (CGo server with the bundle embedded) -> runtime (bookworm-slim).
# libopus is dlopen()ed at runtime, so only libopus0 is needed in the
# final image (no -dev package anywhere).

ARG NODE_IMAGE=node:22-bookworm-slim
ARG DEBIAN_IMAGE=debian:bookworm-slim
# go.mod declares go 1.26; the builder must be at least that.
ARG GO_IMAGE=golang:1.26-bookworm

# ---- 1. web bundle ---------------------------------------------------------
FROM ${NODE_IMAGE} AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

# ---- 2. libwdsp.so -----------------------------------------------------------
FROM ${DEBIAN_IMAGE} AS native-builder
RUN apt-get update \
 && apt-get install -y --no-install-recommends cmake build-essential pkg-config libfftw3-dev \
 && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY native/wdsp/ native/wdsp/
COPY native/rnnoise/ native/rnnoise/
COPY native/libspecbleach/ native/libspecbleach/
COPY native/build-wdsp.sh native/build-wdsp.sh
RUN bash native/build-wdsp.sh Release \
 && strip --strip-unneeded native/build/libwdsp.so

# ---- 3. Go server --------------------------------------------------------------
FROM ${GO_IMAGE} AS go-builder
RUN apt-get update \
 && apt-get install -y --no-install-recommends libfftw3-dev pkg-config \
 && rm -rf /var/lib/apt/lists/*
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
# headers for cgo (-I native/wdsp) and the library to link (-L native/build)
COPY native/wdsp/*.h /src/native/wdsp/
COPY --from=native-builder /src/native/build/libwdsp.so /src/native/build/libwdsp.so
COPY --from=web-builder /src/web/dist/ internal/webui/dist/
ARG VERSION=docker
ENV CGO_ENABLED=1 GOTOOLCHAIN=local
RUN go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/hermes-online ./cmd/hermes-online

# ---- 4. runtime ---------------------------------------------------------------------
FROM ${DEBIAN_IMAGE} AS runtime
RUN apt-get update \
 && apt-get install -y --no-install-recommends libfftw3-double3 libfftw3-single3 libopus0 ca-certificates tzdata \
 && rm -rf /var/lib/apt/lists/* /usr/share/doc/* /usr/share/man/*
COPY --from=native-builder /src/native/build/libwdsp.so /usr/local/lib/libwdsp.so
RUN ldconfig
COPY --from=go-builder /out/hermes-online /app/hermes-online
# NR3 (RNNoise) model; NR2 tables and NNR models are compiled into libwdsp.so
COPY native/assets/rnnoise-default.bin /usr/share/hermes-online/rnnoise-default.bin
COPY LICENSE THIRD-PARTY-NOTICES.md /usr/share/doc/hermes-online/
COPY THIRD-PARTY-LICENSES/ /usr/share/doc/hermes-online/THIRD-PARTY-LICENSES/

RUN groupadd --system --gid 10001 hermes \
 && useradd --system --uid 10001 --gid hermes --home-dir /data --shell /usr/sbin/nologin hermes \
 && mkdir -p /data && chown hermes:hermes /data \
 && /app/hermes-online --check-wdsp

ENV DATA_DIR=/data \
    HTTP_ADDR=0.0.0.0:8090 \
    WEBRTC_UDP_PORT=50000 \
    RNNOISE_MODEL=/usr/share/hermes-online/rnnoise-default.bin
WORKDIR /app
VOLUME /data
USER hermes
EXPOSE 8090/tcp 50000/udp
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 CMD ["/app/hermes-online", "--healthcheck"]
ENTRYPOINT ["/app/hermes-online"]
