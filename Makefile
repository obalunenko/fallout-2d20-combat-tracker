APP_NAME := fallout-tracker
CMD_PATH := ./cmd/fallout-tracker
BIN_DIR := ./bin
MIGRATIONS_DIR := ./internal/store/sqlite/migrations
SCHEMA_SQL := ./internal/store/sqlite/sqlc/schema.sql
DB_DOC_DIR ?= ./docs/db
DB ?= ./tracker.db
TOOLS_BIN_DIR := ./tools/bin
TOOLS_GOBIN := $(abspath $(TOOLS_BIN_DIR))
GOOSE_TOOL_DIR := ./tools/goose
GOOSE_BIN := $(TOOLS_BIN_DIR)/goose
SQLC_TOOL_DIR := ./tools/sqlc
SQLC_BIN := $(TOOLS_BIN_DIR)/sqlc
TBLS_TOOL_DIR := ./tools/tbls
TBLS_BIN := $(TOOLS_BIN_DIR)/tbls
GOLANGCI_TOOL_DIR := ./tools/golangci-lint
GOLANGCI_BIN := $(TOOLS_BIN_DIR)/golangci-lint
GORELEASER_TOOL_DIR := ./tools/goreleaser
GORELEASER_BIN := $(TOOLS_BIN_DIR)/goreleaser

# cgo adds -lobjc once for every Objective-C package (Fyne, GLFW, systray), and
# Apple's linker warns about the repeats: "ignoring duplicate libraries:
# '-lobjc'". Only Apple's linker knows the flag that silences it.
ifeq ($(shell go env GOOS),darwin)
GO_EXTLDFLAGS := -extldflags=-Wl,-no_warn_duplicate_libraries
endif

# Release compatibility check (Principle VIII, release contract §7 in
# specs/005-self-update/contracts/release-contract.md). The candidate binary
# VERIFY_BIN checks RELEASE_JSON, one GitHub release object, and the asset
# files in ASSETS_DIR. SELFUPDATE_OLDEST_VERSION is the tag of the oldest
# supported self-updating release; when it is set, that release's own binary
# runs the same check. It stays empty until the first self-updating release is
# published, and changing it is a decision recorded in a spec.
SELFUPDATE_OLDEST_VERSION ?=
VERIFY_BIN ?= $(BIN_DIR)/$(APP_NAME)
UPDATE_REPOSITORY ?= obalunenko/fallout-2d20-combat-tracker
RELEASE_JSON ?=
ASSETS_DIR ?=

# Spec Kit pins. agent-context ships with the Specify CLI, so SPECKIT_VERSION
# pins it too.
SPECKIT_VERSION := 1.4.5
SPECKIT_COMPANION_VERSION := 0.29.0
SPECKIT_BROWNFIELD_VERSION := 1.0.0
SPECKIT_BUGFIX_VERSION := 1.1.0
SPECKIT_FEATURE_NUMBERING_VERSION := 1.0.0
SPECKIT_TOOL_DIR := ./tools/uv
SPECIFY_BIN := $(TOOLS_BIN_DIR)/specify
SPECKIT_ENV := \
	SPECKIT_VERSION='$(SPECKIT_VERSION)' \
	SPECKIT_COMPANION_VERSION='$(SPECKIT_COMPANION_VERSION)' \
	SPECKIT_BROWNFIELD_VERSION='$(SPECKIT_BROWNFIELD_VERSION)' \
	SPECKIT_BUGFIX_VERSION='$(SPECKIT_BUGFIX_VERSION)' \
	SPECKIT_FEATURE_NUMBERING_VERSION='$(SPECKIT_FEATURE_NUMBERING_VERSION)' \
	UV_TOOL_DIR='$(abspath $(SPECKIT_TOOL_DIR))' \
	UV_TOOL_BIN_DIR='$(abspath $(TOOLS_BIN_DIR))' \
	SPECIFY_BIN='$(abspath $(SPECIFY_BIN))'

.PHONY: help run test build fmt tidy tools-list tools-tidy tools-verify goose-install sqlc-install tbls-install schema-generate sqlc-generate db-doc-generate db-check goose-status goose-create vet lint lint-install goreleaser-install goreleaser-check goreleaser-local goreleaser-snapshot release-compat-check ci-check speckit-install speckit-skills-normalize speckit-update-check speckit-update-test clean

help:
	@echo "Targets:"
	@echo "  make run    - Run desktop app"
	@echo "  make test   - Run tests"
	@echo "  make build  - Build binary to ./bin"
	@echo "  make fmt    - Format Go code"
	@echo "  make tidy   - Tidy go.mod/go.sum"
	@echo "  make tools-list - List tools from all tool modules"
	@echo "  make tools-tidy - Tidy go.mod/go.sum of all tool modules"
	@echo "  make tools-verify - Verify tool dependency integrity for all tool modules"
	@echo "  make schema-generate - Rebuild sqlc/schema.sql from a clean migrated DB"
	@echo "  make sqlc-generate - Generate typed DB code via sqlc"
	@echo "  make db-doc-generate - Generate DB docs via tbls from a clean migrated DB"
	@echo "  make db-check - Regenerate sqlc code and run tests"
	@echo "  make vet    - Run go vet"
	@echo "  make lint   - Run golangci-lint v2"
	@echo "  make goreleaser-check - Validate .goreleaser.yaml"
	@echo "  make goreleaser-local - Build binary for current OS/ARCH via GoReleaser"
	@echo "  make goreleaser-snapshot - Build release artifacts locally (no publish)"
	@echo "  make release-compat-check RELEASE_JSON=<file> ASSETS_DIR=<dir> - Check a release with the candidate and the oldest supported updater"
	@echo "  make ci-check - Run vet, lint, tests, build and Spec Kit checker tests"
	@echo "  make goose-status                   - Goose status via go mod tool"
	@echo "  make goose-create NAME=add_table    - Create SQL migration"
	@echo "  make speckit-install - Install pinned Spec Kit, extensions and Claude Code skills"
	@echo "  make speckit-skills-normalize - Rewrite Spec Kit skill invocations to /speckit-name"
	@echo "  make speckit-update-check - Check Spec Kit updates without installing them"
	@echo "  make speckit-update-test - Run the Spec Kit update-checker tests"
	@echo "  make clean  - Remove build artifacts"

run: build
	@set +e; \
	trap 'echo "run interrupted by signal (treated as normal stop)"; exit 0' INT TERM; \
	$(BIN_DIR)/$(APP_NAME); \
	status=$$?; \
	if [ $$status -eq 130 ] || [ $$status -eq 143 ]; then \
		echo "run interrupted by signal (treated as normal stop)"; \
		exit 0; \
	fi; \
	exit $$status

test:
	go test -ldflags "$(GO_EXTLDFLAGS)" ./...

build:
	mkdir -p $(BIN_DIR)
	go build -ldflags "-X main.version=$(shell git describe --tags --always --dirty 2>/dev/null || echo dev) $(GO_EXTLDFLAGS)" -o $(BIN_DIR)/$(APP_NAME) $(CMD_PATH)

fmt:
	gofmt -w $$(go list -f '{{.Dir}}' ./...)

tidy:
	go mod tidy

tools-list:
	go -C $(GOOSE_TOOL_DIR) list tool
	go -C $(SQLC_TOOL_DIR) list tool
	go -C $(TBLS_TOOL_DIR) list tool
	go -C $(GOLANGCI_TOOL_DIR) list tool
	go -C $(GORELEASER_TOOL_DIR) list tool

tools-tidy:
	go -C $(GOOSE_TOOL_DIR) mod tidy
	go -C $(SQLC_TOOL_DIR) mod tidy
	go -C $(TBLS_TOOL_DIR) mod tidy
	go -C $(GOLANGCI_TOOL_DIR) mod tidy
	go -C $(GORELEASER_TOOL_DIR) mod tidy

tools-verify:
	go -C $(GOOSE_TOOL_DIR) mod verify
	go -C $(SQLC_TOOL_DIR) mod verify
	go -C $(TBLS_TOOL_DIR) mod verify
	go -C $(GOLANGCI_TOOL_DIR) mod verify
	go -C $(GORELEASER_TOOL_DIR) mod verify

goose-install:
	mkdir -p $(TOOLS_BIN_DIR)
	GOBIN=$(TOOLS_GOBIN) go -C $(GOOSE_TOOL_DIR) install github.com/pressly/goose/v3/cmd/goose

sqlc-install:
	mkdir -p $(TOOLS_BIN_DIR)
	GOBIN=$(TOOLS_GOBIN) go -C $(SQLC_TOOL_DIR) install github.com/sqlc-dev/sqlc/cmd/sqlc

tbls-install:
	mkdir -p $(TOOLS_BIN_DIR)
	GOBIN=$(TOOLS_GOBIN) go -C $(TBLS_TOOL_DIR) install github.com/k1LoW/tbls

schema-generate:
	go run ./internal/store/sqlite/cmd/genschema -migrations $(MIGRATIONS_DIR) -out $(SCHEMA_SQL)

sqlc-generate: schema-generate sqlc-install
	$(SQLC_BIN) generate

db-doc-generate: goose-install tbls-install
	@tmp_dir=$$(mktemp -d); \
	trap 'rm -rf "$$tmp_dir"' EXIT; \
	tmp_db="$$tmp_dir/schema.db"; \
	echo "Creating clean SQLite database for docs: $$tmp_db"; \
	$(GOOSE_BIN) -dir $(MIGRATIONS_DIR) sqlite3 "$$tmp_db" up; \
	echo "Generating database documentation into $(DB_DOC_DIR)"; \
	TBLS_DSN="sqlite://$$tmp_db" TBLS_DOC_PATH="$(DB_DOC_DIR)" $(TBLS_BIN) doc --rm-dist --config .tbls.yml

db-check: sqlc-generate test

vet:
	go vet ./...

lint-install:
	mkdir -p $(TOOLS_BIN_DIR)
	GOBIN=$(TOOLS_GOBIN) go -C $(GOLANGCI_TOOL_DIR) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint

lint: lint-install
	$(GOLANGCI_BIN) run ./...

goreleaser-install:
	mkdir -p $(TOOLS_BIN_DIR)
	GOBIN=$(TOOLS_GOBIN) go -C $(GORELEASER_TOOL_DIR) install github.com/goreleaser/goreleaser/v2

goreleaser-check: goreleaser-install
	$(GORELEASER_BIN) check
	$(GORELEASER_BIN) check --config .goreleaser.darwin.yaml

goreleaser-local: goreleaser-install
	mkdir -p $(BIN_DIR)
	$(GORELEASER_BIN) build \
		--clean \
		--snapshot \
		--single-target \
		--id fallout-tracker \
		--output "$(BIN_DIR)/$(APP_NAME)-$$(go env GOOS)-$$(go env GOARCH)$$(go env GOEXE)"

goreleaser-snapshot: goreleaser-install
	$(GORELEASER_BIN) release --snapshot --clean --skip=publish

# Both updaters always run, so the log shows each verdict. The oldest updater
# runs on this host: its asset for this host is downloaded and verified
# against its own release's digest first.
release-compat-check:
	@if [ -z "$(RELEASE_JSON)" ] || [ -z "$(ASSETS_DIR)" ]; then \
		echo "usage: make release-compat-check RELEASE_JSON=<release.json> ASSETS_DIR=<dir> [VERIFY_BIN=<binary>] [SELFUPDATE_OLDEST_VERSION=<tag>]" >&2; \
		exit 2; \
	fi
	@status=0; \
	echo "==> candidate updater $(VERIFY_BIN)"; \
	"$(VERIFY_BIN)" selfupdate-verify --release "$(RELEASE_JSON)" --assets "$(ASSETS_DIR)" || status=1; \
	if [ -n "$(SELFUPDATE_OLDEST_VERSION)" ]; then \
		case "$$(uname -s)/$$(uname -m)" in \
			Darwin/*) asset=fallout-tracker-darwin-universal ;; \
			Linux/x86_64) asset=fallout-tracker-linux-amd64 ;; \
			MINGW*/x86_64|MSYS*/x86_64) asset=fallout-tracker-windows-amd64.exe ;; \
			*) echo "release-compat-check: no release asset for $$(uname -s)/$$(uname -m)" >&2; exit 1 ;; \
		esac; \
		if command -v sha256sum >/dev/null 2>&1; then sha256="sha256sum"; else sha256="shasum -a 256"; fi; \
		tmp_dir=$$(mktemp -d) || exit 1; \
		trap 'rm -rf "$$tmp_dir"' EXIT; \
		echo "==> oldest supported updater $(SELFUPDATE_OLDEST_VERSION): $$asset from $(UPDATE_REPOSITORY)"; \
		gh release download "$(SELFUPDATE_OLDEST_VERSION)" --repo "$(UPDATE_REPOSITORY)" --pattern "$$asset" --dir "$$tmp_dir" || exit 1; \
		want=$$(gh api "repos/$(UPDATE_REPOSITORY)/releases/tags/$(SELFUPDATE_OLDEST_VERSION)" --jq ".assets[] | select(.name == \"$$asset\") | .digest") || exit 1; \
		got="sha256:$$($$sha256 "$$tmp_dir/$$asset" | cut -d ' ' -f 1)"; \
		if [ "$$got" != "$$want" ]; then \
			echo "release-compat-check: $$asset of $(SELFUPDATE_OLDEST_VERSION) has digest $$got, its release lists $$want" >&2; \
			exit 1; \
		fi; \
		chmod +x "$$tmp_dir/$$asset"; \
		"$$tmp_dir/$$asset" selfupdate-verify --release "$(RELEASE_JSON)" --assets "$(ASSETS_DIR)" || status=1; \
	else \
		echo "==> SELFUPDATE_OLDEST_VERSION is empty: only the candidate's own rules were checked (FR-034)"; \
	fi; \
	exit $$status

ci-check: vet lint test build speckit-update-test

goose-status: goose-install
	$(GOOSE_BIN) -dir $(MIGRATIONS_DIR) sqlite3 $(DB) status

goose-create: goose-install
	$(GOOSE_BIN) -dir $(MIGRATIONS_DIR) create $(NAME) sql

speckit-install:
	$(SPECKIT_ENV) scripts/install-speckit.sh

speckit-skills-normalize:
	scripts/normalize-speckit-skills.sh

speckit-update-check:
	$(SPECKIT_ENV) scripts/check-speckit-updates.py

speckit-update-test:
	python3 scripts/test_check_speckit_updates.py

clean:
	rm -rf $(BIN_DIR)
