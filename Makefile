.PHONY: build build-linux test fmt lint tools

build:
	go build -o homeyctl .

build-linux:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o dist/homeyctl-linux-amd64 .
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o dist/homeyctl-linux-arm64 .

test:
	go test ./...

tools:
	go install mvdan.cc/gofumpt@latest
	go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest

fmt:
	gofumpt -w .

lint:
	golangci-lint run
