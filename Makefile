# 沙箱里 GOCACHE/GOMODCACHE 必须落在仓库内（家目录只读），sumdb 也要关掉。
export GOCACHE := $(CURDIR)/.gocache
export GOMODCACHE := $(CURDIR)/.gomodcache
export GOPROXY := https://goproxy.cn,direct
export GOSUMDB := off
export GOTOOLCHAIN := local

.PHONY: test build tidy run
test:
	go test ./...

build:
	go build -o bin/tingshu ./cmd/tingshu

tidy:
	go mod tidy

run: build
	./bin/tingshu --config config.yaml $(ARGS)
