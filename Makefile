# 管理后台统一构建入口。build 输出到 output/（不入库），test 是项目统一测试入口。
# 编译选项可由调用方覆盖：make build GO=go GOFLAGS=-mod=readonly LDFLAGS=... OUTPUT_DIR=...
GO ?= go
GOFLAGS ?= -mod=readonly
LDFLAGS ?=
OUTPUT_DIR ?= output

# Git Bash / MSYS / Cygwin 下的 GNU Make 仍产出 Windows 可执行文件；Linux/macOS 产出无后缀二进制。
UNAME_S := $(shell uname -s 2>/dev/null || echo unknown)
ifeq ($(OS),Windows_NT)
EXE_EXT := .exe
else ifneq (,$(filter MINGW% MSYS% CYGWIN%,$(UNAME_S)))
EXE_EXT := .exe
endif
BINARY ?= $(OUTPUT_DIR)/admin$(EXE_EXT)

.PHONY: build test

build:
	@mkdir -p $(OUTPUT_DIR)
	$(GO) build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/admin

test:
	$(GO) test $(GOFLAGS) ./...
