.PHONY: all test stress race vet lint integration fuzz build clean help demo demo-live nomos dist docker verify z3-crossversion

FUZZTIME ?= 20s

# VERSION is stamped into the binary (nomos version). A release passes the tag;
# a local build describes the checkout.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

# The platforms a release ships, as GOOS/GOARCH.
PLATFORMS ?= linux/amd64 linux/arm64 darwin/amd64 darwin/arm64
DIST ?= dist

all: test ## Default — run the fast unit suite

demo: ## Run the hermetic over-the-wire agent-loop demo (no API, $0, offline)
	go run ./cmd/nomos demo

demo-live: ## Run the live narrated loop against a real model (paid; needs ANTHROPIC_API_KEY or FIREWORKS_API_KEY)
	go run ./cmd/nomos demo --live

test: ## Daily-cycle: go test -count=1 -short ./...
	go test -count=1 -short ./...

stress: ## -count=2 stress: catches idempotency bugs
	go test -count=2 -timeout 600s -short ./...

race: ## Race detector
	go test -count=1 -race -short -timeout 600s ./...

vet: ## go vet
	go vet ./...

lint: ## golangci-lint (install: curl -sSfL https://raw.githubusercontent.com/golangci/golangci-lint/HEAD/install.sh | sh -s -- -b $(shell go env GOPATH)/bin)
	@command -v golangci-lint >/dev/null 2>&1 || { echo "golangci-lint not installed; see target comment for install command"; exit 1; }
	golangci-lint run ./...

integration: ## Full integration including end-to-end fixtures
	go test -count=1 -timeout 30m ./...

fuzz: ## Fuzz the 3 input boundaries (default 20s each; override: make fuzz FUZZTIME=10m)
	@go test ./internal/parse -run '^Fuzz' -fuzz '^FuzzParseParagraphs$$' -fuzztime=$(FUZZTIME)
	@go test ./internal/lower -run '^Fuzz' -fuzz '^FuzzLowerIngest$$' -fuzztime=$(FUZZTIME)
	@go test ./internal/check -run '^Fuzz' -fuzz '^FuzzCheckPipeline$$' -fuzztime=$(FUZZTIME)

build: ## Quick build sanity into /tmp/nomos-dev
	go build -o /tmp/nomos-dev ./cmd/nomos

nomos: ## Build the production binary into ./nomos
	go build -ldflags="$(LDFLAGS)" -o ./nomos ./cmd/nomos

dist: ## Build release archives and checksums for every platform into dist/ (override: make dist VERSION=v1.2.3)
	@mkdir -p "$(DIST)" && rm -f "$(DIST)"/nomos_* "$(DIST)/checksums.txt"
	@set -e; for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; name=nomos_$(VERSION)_$${os}_$${arch}; \
		mkdir -p "$(DIST)/$$name"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags="$(LDFLAGS)" -o "$(DIST)/$$name/nomos" ./cmd/nomos; \
		cp LICENSE NOTICE README.md "$(DIST)/$$name/"; \
		tar -C "$(DIST)" -czf "$(DIST)/$$name.tar.gz" "$$name"; \
		rm -rf "$(DIST)/$$name"; \
		echo "built $$name"; \
	done
	@cd "$(DIST)" && sha256sum nomos_* > checksums.txt
	@echo "archives and checksums.txt are in $(DIST)/"

docker: ## Build the self-contained container image (bundles z3) as nomos:local
	docker build --build-arg VERSION=$(VERSION) -t nomos:local .

verify: ## Verify nomos's claims offline ($0, no API) — soundness + precision + demo
	@echo "── soundness gate: detection precision 1.0 / recall 1.0 across all flavors ──"
	@go run ./cmd/nomos corpus matrix --gate --count=200 --seed=1
	@echo ""
	@echo "── precision at scale: clean whole-spec corpus, 0 false positives ──"
	@go test ./internal/check/ -run WholeDocPrecision -count=1
	@echo ""
	@echo "── hermetic demo (the 4-act story) builds and runs green ──"
	@go run ./cmd/nomos demo >/dev/null && echo "   demo OK — run 'make demo' to watch it"
	@echo ""
	@echo "✓ all claims verified offline"

z3-crossversion: ## Cross-version z3 determinism check (provide >=2 z3 paths: make z3-crossversion NOMOS_Z3_BINARIES=/path/z3-4.8.12:/path/z3-4.13.0)
	NOMOS_Z3_BINARIES=$(NOMOS_Z3_BINARIES) go test ./internal/solve -run CrossVersion -count=1 -v

clean: ## Remove built binaries and release archives
	rm -f /tmp/nomos-dev ./nomos "$(DIST)"/nomos_* "$(DIST)/checksums.txt"

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2}'

evaluate: ## Point at the verification guide
	@echo "docs/verify.md lists every claim with the command that tests it."
	@echo "Start with: make verify   (offline, about two minutes)"
