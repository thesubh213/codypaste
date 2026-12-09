# CodyPaste CLI
#
# Build, test, and release the single static binary.
# `make release` cross-compiles every documented target into dist/.

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
EXE     ?= $(if $(filter windows,$(shell go env GOOS)),.exe,)
PLAN_VERIFY_KEY ?=

LDFLAGS = -s -w \
	-X github.com/thesubh213/codypaste/cli/internal/buildinfo.Version=$(VERSION) \
	-X github.com/thesubh213/codypaste/cli/internal/buildinfo.Commit=$(COMMIT) \
	-X github.com/thesubh213/codypaste/cli/internal/buildinfo.Date=$(DATE) \
	$(if $(PLAN_VERIFY_KEY),-X github.com/thesubh213/codypaste/cli/internal/entitlements.DefaultPublisherKey=$(PLAN_VERIFY_KEY))

.PHONY: build test vet race lint static release clean fmt

build:
	CGO_ENABLED=0 go build -trimpath -buildvcs=true -ldflags "$(LDFLAGS)" -o dist/codypaste$(EXE) .

test:
	go test ./... -count=1

race:
	CGO_ENABLED=1 go test -race ./... -count=1

vet:
	go vet ./...

lint: vet
	gofmt -l . | (! grep .) || (echo "unformatted files above"; exit 1)

fmt:
	gofmt -w .

# Prove the binary is statically linked (host-independent).
static:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=true -ldflags "$(LDFLAGS)" -o dist/codypaste_linux_amd64 .
	go run scripts/checkstatic.go dist/codypaste_linux_amd64

release:
	./scripts/release.sh

clean:
	rm -rf dist
