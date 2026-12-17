.PHONY: build build-all build-rpc build-mcp test test-matrix clean

BINARY     := bin/browserd
BINARY_RPC := bin/browserd-rpc
BINARY_MCP := bin/browserd-mcp

build: build-all

build-all:
	@mkdir -p bin
	go build -o $(BINARY) ./cmd/browserd

build-rpc:
	@mkdir -p bin
	go build -tags no_mcp -o $(BINARY_RPC) ./cmd/browserd

build-mcp:
	@mkdir -p bin
	go build -tags no_rpc -o $(BINARY_MCP) ./cmd/browserd

test:
	go test ./...

test-matrix:
	go test ./internal/mcp ./internal/toolrpc ./internal/server ./cmd/browserd
	go test -tags no_mcp ./internal/toolrpc ./internal/server ./cmd/browserd
	go test -tags no_rpc ./internal/mcp ./internal/server ./cmd/browserd

clean:
	rm -rf bin/
