VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null)
COMMIT ?= $(shell git rev-parse --short=12 HEAD 2>/dev/null)

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT)" -o bin/zmora ./cmd/zmora

test:
	go vet ./... && go test -race -count=1 ./...

accept0: build
	./accept/phase0.sh

accept1: build
	./accept/phase1.sh

accept2: build
	./accept/phase2.sh

accept3: build
	./accept/phase3.sh

accept4: build
	./accept/phase4.sh

.PHONY: build test accept0 accept1 accept2 accept3 accept4
