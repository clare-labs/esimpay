.PHONY: check check-backend check-web check-contracts dev-backend dev-web testnet-setup testnet-pay testnet-kyc unmatched

# soroban-sdk 30 only builds with stellar-cli 30+. An older or missing system CLI is left
# alone and a pinned copy is fetched under contracts/target/ instead.
STELLAR_VERSION := 30.0.1
STELLAR_SHA256 := 48c70074020e09af0a3ebbd2bf62d53c9aec47935e49a112d3cd90fb4e37658f
STELLAR_ARCHIVE := stellar-cli-$(STELLAR_VERSION)-x86_64-unknown-linux-gnu.tar.gz
STELLAR_LOCAL := $(CURDIR)/contracts/target/tools/stellar-$(STELLAR_VERSION)/stellar
STELLAR ?= $(shell stellar --version 2>/dev/null | grep -qE '^stellar [3-9][0-9]\.' && echo stellar || echo $(STELLAR_LOCAL))

check: check-backend check-web check-contracts

# gofmt comes from the toolchain go.mod selects, not whichever is first on PATH.
check-backend:
	cd backend && out="$$("$$(go env GOROOT)/bin/gofmt" -l .)" && { [ -z "$$out" ] || { echo "gofmt needed: $$out"; exit 1; }; }
	cd backend && go vet ./...
	cd backend && go test ./...

check-web:
	cd web && pnpm install --frozen-lockfile
	cd web && pnpm lint
	cd web && pnpm typecheck
	cd web && pnpm test
	cd web && pnpm build

check-contracts: $(filter $(STELLAR_LOCAL),$(STELLAR))
	cd contracts && cargo fmt --check
	cd contracts && cargo test --locked
	cd contracts && "$(STELLAR)" contract build --locked

# shortcut: only Linux x86_64 is fetched; elsewhere install stellar-cli 30+ yourself.
$(STELLAR_LOCAL):
	@[ "$$(uname -sm)" = "Linux x86_64" ] || { echo "install stellar-cli $(STELLAR_VERSION) or newer"; exit 1; }
	mkdir -p $(@D)
	curl -fsSL -o $(@D)/$(STELLAR_ARCHIVE) https://github.com/stellar/stellar-cli/releases/download/v$(STELLAR_VERSION)/$(STELLAR_ARCHIVE)
	echo "$(STELLAR_SHA256)  $(@D)/$(STELLAR_ARCHIVE)" | sha256sum -c -
	tar xzf $(@D)/$(STELLAR_ARCHIVE) -C $(@D)

dev-backend:
	cd backend && go run ./cmd/server

testnet-setup:
	cd backend && go run ./cmd/testnet-setup

# make testnet-pay ORDER=<id> [ARGS="-asset XLM | -amount 5.17 | -memo wrong"]
testnet-pay:
	cd backend && go run ./cmd/testnet-pay -order "$(ORDER)" $(ARGS)

# make testnet-kyc [ARGS="-partial | -delete | -print-token"]
testnet-kyc:
	cd backend && go run ./cmd/testnet-kyc $(ARGS)

unmatched:
	cd backend && go run ./cmd/server unmatched

dev-web:
	cd web && pnpm install --frozen-lockfile && pnpm dev

# Browser tests in headless Chromium. Not part of `check`: the live test needs network and a running
# backend (make testnet-setup, then make dev-backend). Screenshots land in web/e2e-screenshots/.
.PHONY: e2e
e2e:
	cd web && pnpm install --frozen-lockfile && pnpm exec playwright install chromium && pnpm e2e
