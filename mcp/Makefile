# go-patent-mcp build. Targets: make (build), make test, make clean.
BINARY  := go-patent-mcp
PKG     := ./cmd/patent-mcp
BIN_DIR := bin

# Minimal binary: strip symbol/DWARF tables and trim the build path info.
GOFLAGS  := -trimpath
LDFLAGS  := -s -w -buildid=

# Stack downgrades panics to errors (no runtime pretty-print machinery),
# which removes a noticeable slice of runtime code from the binary.
GOEXPERIMENT ?= none

# Cross-compile matrix. Launchers in launcher/ pick the right binary at
# runtime, so the DSH MCP config keeps one command path on every OS.
PLATFORMS := darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64
DIST_DIR  := dist

.PHONY: all build binaries release test tidy clean

all: build

build:
	go build $(GOFLAGS) -ldflags="$(LDFLAGS)" -o $(BIN_DIR)/$(BINARY) $(PKG)

binaries:
	@mkdir -p $(DIST_DIR)
	@os=$$(uname -s | tr '[:upper:]' '[:lower:]'); \
	  case $$os in darwin|linux) ;; *) os=windows ;; esac; \
	  arch=$$(uname -m); \
	  case $$arch in x86_64|amd64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; esac; \
	  ext=""; [ "$$os" = "windows" ] && ext=.exe; \
	  echo "GOOS=$$os GOARCH=$$arch"; \
	  GOOS=$$os GOARCH=$$arch go build $(GOFLAGS) -ldflags="$(LDFLAGS)" \
	    -o $(DIST_DIR)/$(BINARY)-$$os-$$arch$$ext $(PKG)

release:
	@mkdir -p $(DIST_DIR)
	@set -e; for plat in $(PLATFORMS); do \
	  os=$${plat%/*}; arch=$${plat#*/}; ext=""; \
	  [ "$$os" = "windows" ] && ext=.exe; \
	  echo "building $(BINARY)-$$os-$$arch$$ext"; \
	  GOOS=$$os GOARCH=$$arch CGO_ENABLED=0 go build $(GOFLAGS) \
	    -ldflags="$(LDFLAGS)" -o $(DIST_DIR)/$(BINARY)-$$os-$$arch$$ext $(PKG); \
	done
	@cd $(DIST_DIR) && shasum -a 256 go-patent-mcp-* > SHA256SUMS && cat SHA256SUMS

test:
	go test ./...
	go vet ./...

tidy:
	go mod tidy

clean:
	rm -rf $(BIN_DIR) $(DIST_DIR)
