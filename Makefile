VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo 0.0.0)
PACKAGE_VERSION ?= $(patsubst v%,%,$(VERSION))
GIT_HASH ?= $(shell git rev-parse --short=12 HEAD 2>/dev/null || echo unknown)
GO_VERSION        ?= $(shell go version)
GO_VERSION_NUMBER ?= $(word 3, $(GO_VERSION))

LDFLAGS = -ldflags "-X main.Version=$(PACKAGE_VERSION) -X main.GitHash=$(GIT_HASH)"
MANIFEST_LABEL = $(shell sed "s/__VERSION__/$(PACKAGE_VERSION)/" manifest.json | jq -c .)

.PHONY: build
build:
	mkdir -p target
	CGO_ENABLED=0 go build -trimpath $(LDFLAGS) -v -o target/sonic_exporter .

.PHONY: test
test:
	go test ./...

.PHONY: vet
vet:
	go vet ./...

.PHONY: manifest-json
manifest-json:
	@sed "s/__VERSION__/$(PACKAGE_VERSION)/" manifest.json | jq -c .

.PHONY: build-container
build-container:
	docker build \
		--build-arg VERSION=$(PACKAGE_VERSION) \
		--build-arg GIT_HASH=$(GIT_HASH) \
		--label "com.azure.sonic.manifest=$(MANIFEST_LABEL)" \
		-t sonic_exporter:$(PACKAGE_VERSION) \
		.

.PHONY: build-container-tarball
build-container-tarball: build-container
	mkdir -p target/
	rm -f target/sonic_exporter.tar* || true
	docker image save sonic_exporter:$(PACKAGE_VERSION) -o target/sonic_exporter.tar
	gzip target/sonic_exporter.tar

.PHONY: clean
clean:
	rm -rf target
