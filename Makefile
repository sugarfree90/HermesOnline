# SPDX-License-Identifier: GPL-2.0-or-later
#
# HermesOnline — top-level build (Linux / WSL).
#
#   make native        build native/build/libwdsp.so (WDSP 2.11 + NR3 + NR4)
#   make server-test   go test ./... against libwdsp.so (WDSP_WISDOM_SKIP=1)
#   make server-build  build server/bin/hermes-online
#   make web-build     npm ci/install + production bundle in web/dist/
#   make all           all of the above
#   make clean         remove build outputs
#
# FFTW outside the system prefix (no libfftw3-dev installed):
#   make FFTW_ROOT=$HOME/.local/opt/fftw3 ...
# (FFTW_ROOT must contain include/fftw3.h and lib/libfftw3{,f}.so).

ROOT        := $(abspath $(dir $(lastword $(MAKEFILE_LIST))))
NATIVE_OUT  := $(ROOT)/native/build
LIBWDSP     := $(NATIVE_OUT)/libwdsp.so
SERVER_BIN  := $(ROOT)/server/bin/hermes-online
VERSION     ?= $(shell git -C $(ROOT) describe --tags --always --dirty 2>/dev/null || echo dev)

GO  ?= $(firstword $(shell command -v go 2>/dev/null) $(wildcard $(HOME)/.local/go/bin/go /usr/local/go/bin/go) go)
NPM ?= npm

ifdef FFTW_ROOT
export FFTW_ROOT
export CGO_LDFLAGS     := -L$(FFTW_ROOT)/lib $(CGO_LDFLAGS)
export LD_LIBRARY_PATH := $(FFTW_ROOT)/lib$(if $(LD_LIBRARY_PATH),:$(LD_LIBRARY_PATH))
endif

export CGO_ENABLED := 1

.PHONY: all native server-test server-build web-build clean

all: native server-test web-build server-build

# Always hand over to CMake: it rebuilds incrementally when native sources
# change and is a no-op otherwise.
native:
	bash $(ROOT)/native/build-wdsp.sh Release

server-test: native
	cd $(ROOT)/server && WDSP_WISDOM_SKIP=1 $(GO) test ./... -v

WEBUI_DIST := $(ROOT)/server/internal/webui/dist

# Embeds web/dist when it has been built (make web-build first for the UI).
server-build: native
	find $(WEBUI_DIST) -mindepth 1 ! -name placeholder.txt -exec rm -rf {} +
	if [ -f $(ROOT)/web/dist/index.html ]; then cp -r $(ROOT)/web/dist/. $(WEBUI_DIST)/; fi
	cd $(ROOT)/server && $(GO) build -trimpath \
		-ldflags "-X main.version=$(VERSION)" \
		-o $(SERVER_BIN) ./cmd/hermes-online
	$(SERVER_BIN) --check-wdsp

web-build:
	cd $(ROOT)/web && if [ -f package-lock.json ]; then $(NPM) ci; else $(NPM) install; fi
	cd $(ROOT)/web && $(NPM) run build

clean:
	rm -rf $(NATIVE_OUT) $(ROOT)/server/bin $(ROOT)/web/dist
