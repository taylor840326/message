BINARY  := message
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/taylor840326/message.Version=$(VERSION)

PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64

.PHONY: all build test vet fmt check dist clean install

all: check build

build:
	@mkdir -p bin
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/$(BINARY) ./cmd/message

install:
	go install -trimpath -ldflags '$(LDFLAGS)' ./cmd/message

test:
	go test ./... -count=1

vet:
	go vet ./...

fmt:
	@gofmt -l -w . | tee /dev/stderr

check:
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed: $$out"; exit 1; fi
	go vet ./...
	go test ./... -count=1

dist:
	@rm -rf dist && mkdir -p dist
	@set -e; for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; \
		base=$(BINARY)-$(VERSION)-$$os-$$arch; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags '$(LDFLAGS)' -o dist/$$base ./cmd/message; \
		if [ "$$os" = windows ]; then mv dist/$$base dist/$$base.exe; (cd dist && zip -q $$base.zip $$base.exe && rm $$base.exe); \
		else tar -C dist -czf dist/$$base.tar.gz $$base && rm dist/$$base; fi; \
	done
	@cd dist && if command -v sha256sum >/dev/null 2>&1; then sha256sum * > checksums.txt; else shasum -a 256 * > checksums.txt; fi && cat checksums.txt

clean:
	rm -rf bin dist
