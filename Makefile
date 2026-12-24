SHELL := /bin/bash
BIN := bin/atrium
GOFLAGS ?=
COMMIT ?= $(shell git rev-parse HEAD 2>/dev/null || echo unknown)
BUILD_DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
TRAY_PREBUILT_DIR ?=

.PHONY: setup web-install web-build build tray-build run dev test test-race test-cover fmt-check lint check clean examples-build demo-plugins release-check release-build

setup:
	go mod download
	cd web && npm install && npm run build

web-install:
	cd web && npm install

web-build:
	cd web && npm run build

build: web-build
	@mkdir -p bin
	go build -o $(BIN) ./cmd/atrium

tray-build: web-build
	@mkdir -p bin
	go build -o bin/atrium-tray ./cmd/atrium-tray

run: web-build
	go run ./cmd/atrium serve

dev: web-build
	@set -e; \
	mkdir -p bin; \
	go build -o bin/atrium ./cmd/atrium; \
	./bin/atrium serve & API_PID=$$!; \
	trap 'kill $$API_PID 2>/dev/null || true' INT TERM EXIT; \
	cd web && npm run dev

test: web-build
	go test ./...

test-race: web-build
	go test -race ./...

test-cover: web-build
	go test -race -shuffle=on -covermode=atomic -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -n 1

fmt-check:
	@files=$$(gofmt -l cmd internal web/*.go); \
	if [ -n "$$files" ]; then echo "Files need gofmt:"; echo "$$files"; exit 1; fi

lint: web-build fmt-check
	go vet ./...
	@if command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run ./...; \
	else \
		echo "golangci-lint not installed; skipping (install github.com/golangci/golangci-lint/v2/cmd/golangci-lint)"; \
	fi
	cd web && npm run lint && npm run typecheck

check: lint test-race

clean:
	rm -rf bin coverage.out coverage.html web/dist dist

examples-build:
	cd examples/plugins/study-tips/src && GOOS=wasip1 GOARCH=wasm go build -trimpath -ldflags="-s -w" -o ../plugin.wasm .
	cd examples/plugins/course-journal/src && GOOS=wasip1 GOARCH=wasm go build -trimpath -ldflags="-s -w" -o ../plugin.wasm .
	cd examples/plugins/http-client/src && GOOS=wasip1 GOARCH=wasm go build -trimpath -ldflags="-s -w" -o ../plugin.wasm .
	cd examples/plugins/widget-demo/src && GOOS=wasip1 GOARCH=wasm go build -trimpath -ldflags="-s -w" -o ../plugin.wasm .

demo-plugins:
	mkdir -p plugins
	cp -r examples/plugins/study-tips examples/plugins/course-journal examples/plugins/http-client examples/plugins/widget-demo examples/plugins/remote-tips plugins/

release-check:
	@if [ -z "$(TAG)" ]; then echo "Usage: make release-check TAG=vX.Y.Z" >&2; exit 1; fi
	python3 .github/scripts/release_meta.py --tag "$(TAG)" >/dev/null

release-build: release-check web-build
	COMMIT="$(COMMIT)" .github/scripts/package_release.py "$(TAG)" dist "$(BUILD_DATE)" $(if $(TRAY_PREBUILT_DIR),--tray-prebuilt-dir "$(TRAY_PREBUILT_DIR)")
