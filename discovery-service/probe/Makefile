# discovery-probe builds entirely inside golang containers (no host Go).
IMAGE ?= golang:1.26
LINT_IMAGE ?= golangci/golangci-lint:v2.16.0
VERSION := $(shell git describe --match 'probe/v*' --always --dirty 2>/dev/null || echo dev)
VERSION := $(patsubst probe/%,%,$(VERSION))

RUN := docker run --rm -e CGO_ENABLED=0 \
	-v $(PWD):/src -w /src \
	-v talos-extra-probe-gomod:/go/pkg/mod \
	-v talos-extra-probe-gocache:/root/.cache/go-build \
	$(IMAGE)

LDFLAGS := -s -w -X main.version=$(VERSION)
BINARIES := bin/discovery-probe-linux-amd64 bin/discovery-probe-linux-arm64

.PHONY: all linux test vet fmt lint tidy image integration clean

all: linux

linux: $(BINARIES)

bin/discovery-probe-linux-%:
	mkdir -p bin
	$(RUN) env GOOS=linux GOARCH=$* go build -trimpath -ldflags '$(LDFLAGS)' -o $@ ./cmd/discovery-probe

test:
	$(RUN) go test ./...

vet:
	$(RUN) go vet ./...

fmt:
	$(RUN) gofmt -l -w /src

## lint: golangci-lint (config in .golangci.yml)
lint:
	docker run --rm -v $(PWD):/src -w /src $(LINT_IMAGE) golangci-lint run ./...

tidy:
	$(RUN) go mod tidy

# Single-arch dev image for the local platform; multi-arch publishing is
# done by CI on probe/v* tags.
image:
	docker buildx build --build-arg VERSION=$(VERSION) -t discovery-probe:$(VERSION) --load .

# End-to-end: spin a throwaway discovery-service and run the full selftest
# against it (needs docker; DISCOVERY_ENDPOINT for go test is set here).
integration: DISCOVERY := probe-selftest-discovery
integration: NETWORK := probe-selftest-net
integration:
	-docker rm -f $(DISCOVERY) 2>/dev/null
	-docker network rm $(NETWORK) 2>/dev/null
	docker network create $(NETWORK)
	docker run -d --name $(DISCOVERY) --network $(NETWORK) \
		ghcr.io/siderolabs/discovery-service:v1.1.5 --addr=:3000 --metrics-addr=:9090
	docker run --rm --network $(NETWORK) \
		-e DISCOVERY_ENDPOINT=http://$(DISCOVERY):3000 \
		-v $(PWD):/src -w /src -v talos-extra-probe-gomod:/go/pkg/mod \
		-v talos-extra-probe-gocache:/root/.cache/go-build \
		-e CGO_ENABLED=0 $(IMAGE) go test -run TestSelftestAgainstLiveService -v ./...
	docker rm -f $(DISCOVERY)
	docker network rm $(NETWORK)

clean:
	rm -rf bin
