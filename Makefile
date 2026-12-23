SHELL := /bin/bash
BIN := bin/atrium
GOFLAGS ?=

.PHONY: setup web-install web-build build run dev test test-race lint check clean examples-build demo-plugins

setup:
	go mod download
	cd web && npm install

web-install:
	cd web && npm install

web-build:
	cd web && npm run build

build: web-build
	@mkdir -p bin
	go build -o $(BIN) ./cmd/atrium

run: web-build
	go run ./cmd/atrium serve

dev:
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

lint:
	go vet ./...
	cd web && npm run typecheck

check: lint test-race

clean:
	rm -rf bin coverage.out coverage.html

examples-build:
	cd examples/plugins/study-tips/src && GOOS=wasip1 GOARCH=wasm go build -trimpath -ldflags="-s -w" -o ../plugin.wasm .
	cd examples/plugins/course-journal/src && GOOS=wasip1 GOARCH=wasm go build -trimpath -ldflags="-s -w" -o ../plugin.wasm .

demo-plugins:
	mkdir -p plugins
	cp -r examples/plugins/study-tips examples/plugins/course-journal plugins/
