# Tool versions are pinned here and used by CI as well. The tools run through
# "go run", so they never become dependencies in go.mod.
GOLANGCI_LINT_VERSION := v2.14.0
GOVULNCHECK_VERSION   := v1.8.0
GITLEAKS_VERSION      := v8.30.1

# The tools of the release. GoReleaser calls the other two while it runs, and
# its configuration reads their versions from the environment, so that every
# pin stays in this file. All three are built with the toolchain of go.mod.
GORELEASER_VERSION := v2.19.0
COSIGN_VERSION     := v3.1.4
SYFT_VERSION       := v1.55.0

GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
GOVULNCHECK   := go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)
GITLEAKS      := go run github.com/zricethezav/gitleaks/v8@$(GITLEAKS_VERSION)
GORELEASER    := COSIGN_VERSION=$(COSIGN_VERSION) SYFT_VERSION=$(SYFT_VERSION) go run github.com/goreleaser/goreleaser/v2@$(GORELEASER_VERSION)

# The zstd decoder reads hostile bytes. These tags replace its assembly and
# unsafe code by plain Go, where an error is a panic that Skopos recovers from
# and not a read or write out of bounds. The Dockerfile sets the same tags.
GO_TAGS := noasm,nounsafe

.DEFAULT_GOAL := help

.PHONY: help
help: ## Show this help
	@awk 'BEGIN {FS = ":.*## "} /^[a-z-]+:.*## / {printf "  %-18s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

.PHONY: test
test: ## Run unit tests with the race detector
	go test -tags=$(GO_TAGS) -race -count=1 ./...

.PHONY: lint
lint: ## Run linters and formatting checks
	$(GOLANGCI_LINT) run ./...

.PHONY: fmt
fmt: ## Format the code
	$(GOLANGCI_LINT) fmt ./...

.PHONY: vuln
vuln: ## Scan the dependencies for known vulnerabilities
	$(GOVULNCHECK) -tags=$(GO_TAGS) ./...

.PHONY: secrets
secrets: ## Scan the working tree for secrets
	$(GITLEAKS) dir --redact --no-banner .

.PHONY: tidy-check
tidy-check: ## Fail if go.mod or go.sum are not tidy
	go mod tidy -diff

# The web UI is a Node.js project of its own (web/). Its build is embedded into
# the binary. Without it, go build and go test still work, and the UI answers
# its pages with 404. npm installs exactly what package-lock.json names, with
# install scripts disabled.
WEB_DIR := web

$(WEB_DIR)/node_modules: $(WEB_DIR)/package.json $(WEB_DIR)/package-lock.json
	cd $(WEB_DIR) && npm ci --ignore-scripts
	@touch $@

.PHONY: web-build
web-build: $(WEB_DIR)/node_modules ## Build the web UI into web/dist
	find $(WEB_DIR)/dist -mindepth 1 ! -name .gitkeep -delete
	cd $(WEB_DIR) && npm run build

.PHONY: web-lint
web-lint: $(WEB_DIR)/node_modules ## Lint and type-check the web UI
	cd $(WEB_DIR) && npm run lint

.PHONY: web-test
web-test: $(WEB_DIR)/node_modules ## Run the tests of the web UI
	cd $(WEB_DIR) && npm test

.PHONY: web-audit
web-audit: $(WEB_DIR)/node_modules ## Report known vulnerabilities in the npm packages; those in the build are fatal, those in its tools are not
	cd $(WEB_DIR) && npm audit --omit=dev --audit-level=high
	@echo "Packages of the tools (not part of the build):"
	-cd $(WEB_DIR) && npm audit --audit-level=high

# The release archives carry the license texts of everything the binary
# contains. A test of tools/licensegen fails when the file is out of date.
.PHONY: licenses
licenses: $(WEB_DIR)/node_modules ## Write THIRD-PARTY-NOTICES.md from the Go modules and npm packages in the binary
	go run ./tools/licensegen

.PHONY: build
build: web-build ## Build the web UI, then the binary into bin/
	CGO_ENABLED=0 go build -tags=$(GO_TAGS) -trimpath -o bin/skopos ./cmd/skopos

# check builds the web UI first and requires the build, so that the tests of
# the build in package web run instead of skipping.
.PHONY: check
check: export SKOPOS_REQUIRE_WEB_BUILD := 1
check: web-build lint test vuln tidy-check web-lint web-test web-audit ## Build the web UI; lint, test and scan the server and the web UI; check go.mod

# The release workflow runs the first target when a tag "vX.Y.Z" is pushed.
# The second builds the same archives, checksums and SBOMs locally, with a
# version that marks them as not released, and neither signs nor publishes.
.PHONY: release
release: ## Build, sign and publish a release (only the release workflow runs this)
	$(GORELEASER) release --clean

.PHONY: release-snapshot
release-snapshot: ## Build the release locally into dist/ without signing or publishing
	$(GORELEASER) release --snapshot --clean --skip=publish,sign
