# Convenience targets for Linux, macOS and WSL. On Windows use scripts/build.ps1.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/nware49/ezsh/internal/cli.Version=$(VERSION)

.PHONY: build install test vet cross clean

build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o dist/ezsh ./cmd/ezsh

install:
	./scripts/install.sh

test:
	go test ./...

vet:
	go vet ./...

# Build binaries for every supported platform into dist/.
cross:
	@for t in windows/amd64 windows/arm64 linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do \
		os=$${t%/*}; arch=$${t#*/}; ext=; [ $$os = windows ] && ext=.exe; \
		echo "building $$os/$$arch"; \
		GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "$(LDFLAGS)" -o dist/ezsh-$$os-$$arch$$ext ./cmd/ezsh || exit 1; \
	done

clean:
	rm -rf dist
