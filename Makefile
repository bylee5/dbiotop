VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo 0.1.0-dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
GOFLAGS := -trimpath

.PHONY: all build build-arm64 test vet clean

all: vet test build

# Static binary for Amazon Linux 2023 (x86_64). Cross-compiles from any OS.
build:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o bin/dbiotop ./cmd/dbiotop

build-arm64:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o bin/dbiotop-arm64 ./cmd/dbiotop

test:
	go test ./...

vet:
	GOOS=linux go vet ./...

clean:
	rm -rf bin
