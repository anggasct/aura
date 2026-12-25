GO        ?= go
NPM       ?= npm
BINARY    := aura
PKG       := github.com/anggasct/aura/internal/app
APP_PKG   := github.com/anggasct/aura/internal/channels/app
CAPS_PKG  := github.com/anggasct/aura/internal/platform/capability
VERSION   ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT    ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE      ?= $(shell if [ -n "$$SOURCE_DATE_EPOCH" ]; then date -u -d "@$$SOURCE_DATE_EPOCH" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -r "$$SOURCE_DATE_EPOCH" +%Y-%m-%dT%H:%M:%SZ; else date -u +%Y-%m-%dT%H:%M:%SZ; fi)
AURA_SERVICES_HOST ?= aura-relay.kirana.dev
# Default builds automatically include all capabilities supported by the target OS
# (native-linux with all 10 built-in capabilities on Linux; core with web
# capabilities on macOS/Windows). Set PROFILE and/or CAPABILITIES explicitly to
# produce a restricted build.
PROFILE   ?=
CAPABILITIES ?=
PROFILE_LDFLAGS := $(if $(PROFILE),-X $(CAPS_PKG).buildProfile=$(PROFILE))
CAPABILITIES_LDFLAGS := $(if $(CAPABILITIES),-X $(CAPS_PKG).buildCapabilities=$(CAPABILITIES))
SERVICES_LDFLAGS := $(if $(AURA_SERVICES_HOST),-X $(APP_PKG).DefaultPublicRelayURL=wss://$(AURA_SERVICES_HOST) -X $(APP_PKG).OfficialServicesHost=$(AURA_SERVICES_HOST))
LDFLAGS   := -s -w -X $(PKG).version=$(VERSION) -X $(PKG).commit=$(COMMIT) -X $(PKG).date=$(DATE) $(PROFILE_LDFLAGS) $(CAPABILITIES_LDFLAGS) $(SERVICES_LDFLAGS)

PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64
PROFILES  := core exec-linux browser-linux native-linux

# Source must read as a standalone product: no internal tracking IDs, doc
# paths, or process vocabulary in shipped code.
INTERNAL_REFS := (AC|IMP|CAP|ADR)-[0-9]+|feat-[a-z0-9-]+|specs?/|project-docs|development-plan|delivery queue|delivery os|hermes|kanban

.PHONY: web-build web-test build build-all build-profiles build-voice-native test-voice-native plugin-gmail plugin-github plugin-google-calendar plugin-google-sheets plugin-google-drive plugin-google-contacts plugin-google-tasks plugins-google plugin-caldav plugin-carddav plugins-dav test test-shard e2e vet fmt-check lint refs-check model-registry-check arch-check contract-check update-contracts tokens-check update-tokens web-bundle-check static-check static-check-darwin verify security eval load soak integration durable-turns durable-workflows fuzz-smoke fuzz-one release-snapshot exec-container-check release-check catalog-freshness-check install deploy-station rollback-station clean

web-build:
	@if [ "$(SKIP_WEB_BUILD)" = "1" ]; then \
		echo "skipping web-build (SKIP_WEB_BUILD=1)"; \
	else \
		if [ ! -d web/workspace/node_modules ]; then $(NPM) --prefix web/workspace ci; fi; \
		$(NPM) --prefix web/workspace run build; \
	fi

web-test:
	@if [ ! -d web/workspace/node_modules ]; then $(NPM) --prefix web/workspace ci; fi
	$(NPM) --prefix web/workspace test

build: web-build
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/aura

build-all: web-build
	mkdir -p dist
	@for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; \
		echo "building $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o dist/$(BINARY)-$$os-$$arch ./cmd/aura || exit 1; \
	done

build-profiles: web-build
	@for profile in $(PROFILES); do \
		echo "building and testing profile $$profile"; \
		ldflags="-s -w -X $(PKG).version=$(VERSION) -X $(PKG).commit=$(COMMIT) -X $(PKG).date=$(DATE) -X $(CAPS_PKG).buildProfile=$$profile -X $(CAPS_PKG).buildCapabilities=$(CAPABILITIES) $(SERVICES_LDFLAGS)"; \
		CGO_ENABLED=0 GOOS=linux $(GO) build -trimpath -ldflags "$$ldflags" -o /dev/null ./cmd/aura || exit 1; \
		$(GO) test -race -count=1 -ldflags "-X $(CAPS_PKG).buildProfile=$$profile" ./internal/platform/capability/... || exit 1; \
	done

build-voice-native: web-build
	CGO_ENABLED=1 $(GO) build -trimpath -tags voice_native -ldflags "-s -w -X $(PKG).version=$(VERSION) -X $(PKG).commit=$(COMMIT) -X $(PKG).date=$(DATE) -X $(CAPS_PKG).buildProfile=native-linux -X $(CAPS_PKG).buildCapabilities=voice-native $(SERVICES_LDFLAGS)" -o dist/$(BINARY)-voice-native ./cmd/aura

test-voice-native:
	CGO_ENABLED=1 $(GO) test -race -tags voice_native -count=1 ./internal/platform/speech/... ./internal/channels/discord/voice/... ./internal/modules/voice/...

plugin-gmail:
	rm -rf dist/plugins/gmail
	mkdir -p dist/plugins/gmail/bin
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w" -o dist/plugins/gmail/bin/aura-connector-gmail ./cmd/aura-connector-gmail
	cp plugins/gmail/plugin.yaml dist/plugins/gmail/plugin.yaml

plugin-github:
	rm -rf dist/plugins/github
	mkdir -p dist/plugins/github/bin
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w" -o dist/plugins/github/bin/aura-connector-github ./cmd/aura-connector-github
	cp plugins/github/plugin.yaml dist/plugins/github/plugin.yaml

plugin-google-calendar:
	rm -rf dist/plugins/google-calendar
	mkdir -p dist/plugins/google-calendar/bin
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w" -o dist/plugins/google-calendar/bin/aura-connector-google-calendar ./cmd/aura-connector-google-calendar
	cp plugins/google-calendar/plugin.yaml dist/plugins/google-calendar/plugin.yaml

plugin-google-sheets:
	rm -rf dist/plugins/google-sheets
	mkdir -p dist/plugins/google-sheets/bin
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w" -o dist/plugins/google-sheets/bin/aura-connector-google-sheets ./cmd/aura-connector-google-sheets
	cp plugins/google-sheets/plugin.yaml dist/plugins/google-sheets/plugin.yaml

plugin-google-drive:
	rm -rf dist/plugins/google-drive
	mkdir -p dist/plugins/google-drive/bin
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w" -o dist/plugins/google-drive/bin/aura-connector-google-drive ./cmd/aura-connector-google-drive
	cp plugins/google-drive/plugin.yaml dist/plugins/google-drive/plugin.yaml

plugin-google-contacts:
	rm -rf dist/plugins/google-contacts
	mkdir -p dist/plugins/google-contacts/bin
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w" -o dist/plugins/google-contacts/bin/aura-connector-google-contacts ./cmd/aura-connector-google-contacts
	cp plugins/google-contacts/plugin.yaml dist/plugins/google-contacts/plugin.yaml

plugin-google-tasks:
	rm -rf dist/plugins/google-tasks
	mkdir -p dist/plugins/google-tasks/bin
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w" -o dist/plugins/google-tasks/bin/aura-connector-google-tasks ./cmd/aura-connector-google-tasks
	cp plugins/google-tasks/plugin.yaml dist/plugins/google-tasks/plugin.yaml

plugins-google: plugin-google-calendar plugin-google-sheets plugin-google-drive plugin-google-contacts plugin-google-tasks

plugin-caldav:
	rm -rf dist/plugins/caldav
	mkdir -p dist/plugins/caldav/bin
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w" -o dist/plugins/caldav/bin/aura-connector-caldav ./cmd/aura-connector-caldav
	cp plugins/caldav/plugin.yaml dist/plugins/caldav/plugin.yaml

plugin-carddav:
	rm -rf dist/plugins/carddav
	mkdir -p dist/plugins/carddav/bin
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w" -o dist/plugins/carddav/bin/aura-connector-carddav ./cmd/aura-connector-carddav
	cp plugins/carddav/plugin.yaml dist/plugins/carddav/plugin.yaml

plugins-dav: plugin-caldav plugin-carddav

# internal/app aggregates the composition-root integration suites and approaches
# 15m on a loaded runner; keep explicit headroom under the 35m CI job limit
# instead of failing intermittently.
test: web-build
	$(GO) test -race -timeout 25m ./...
	$(GO) test -race -tags e2e -count=1 ./internal/channels/terminal/...

test-shard: web-build
	GO=$(GO) bash scripts/ci-test-shard.sh "$(SHARD)"

e2e:
	$(GO) test -race -tags e2e -count=1 ./internal/channels/terminal/...

durable-turns:
	$(GO) test -v -race -tags durable -count=1 -run '^TestDurableTurn' ./internal/app/

durable-workflows:
	$(GO) test -v -race -tags durable -count=1 -run '^TestDurable(Workflow|Child)' ./internal/app/

vet:
	$(GO) vet ./...
	$(GO) vet -tags durable,integration,e2e,load,soak ./...

fmt-check:
	@unformatted="$$(gofmt -l .)"; \
	if [ -n "$$unformatted" ]; then \
		echo "Unformatted files found:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

lint:
	$(GO) tool golangci-lint run --build-tags e2e ./...

arch-check:
	$(GO) run ./scripts/archcheck

contract-check:
	$(GO) run ./scripts/export-contracts -check

update-contracts:
	$(GO) run ./scripts/export-contracts -write

tokens-check:
	$(GO) run ./scripts/design-tokens -check

update-tokens:
	$(GO) run ./scripts/design-tokens -write

refs-check:
	@found="$$(grep -rInEi '$(INTERNAL_REFS)' --include='*.go' \
		--exclude-dir=.worktree --exclude-dir=dist . || true)"; \
	if [ -n "$$found" ]; then \
		echo "Internal references found in source:"; \
		echo "$$found"; \
		exit 1; \
	fi

model-registry-check:
	@found="$$(git grep -nE 'google\.golang\.org/(adk|genai)' -- '*.go' || true)"; \
	if [ -n "$$found" ]; then \
		echo "Forbidden ADK/genai import found in source:"; \
		echo "$$found"; \
		exit 1; \
	fi

web-bundle-check: web-build
	bash scripts/check-web-bundle.sh

static-check: fmt-check vet lint refs-check model-registry-check arch-check contract-check tokens-check web-bundle-check release-check

static-check-darwin:
	GOOS=darwin $(GO) vet ./...
	GOOS=darwin $$($(GO) tool -n golangci-lint) run --build-tags e2e ./...

verify: build-all static-check test

security:
	$(GO) tool govulncheck ./...

eval:
	$(GO) test -race ./internal/modules/eval/...
	$(GO) test -race -run 'TestPersonaPolicySuites|TestPersonaCaptureSeedsOwnerDataOnlyForTheOwner' ./internal/app/

load:
	$(GO) test -tags load -race -run TestLoad ./internal/platform/turn/engine/

AURA_SOAK_DURATION ?= 15s
soak: export AURA_SOAK_DURATION := $(AURA_SOAK_DURATION)
soak:
	$(GO) test -tags soak -race -count=1 -run '^TestSoak' ./internal/app/

# Containment integration suite: the runner needs a cgroup v2 subtree with
# the pids and memory controllers enabled for the test process. Service-
# managed hosts delegate controllers to no session by default, and the
# no-internal-process rule forbids enabling them under a live session, so
# the suite runs from the kernel-exempt root cgroup, whose controllers are
# already enabled. Requires Linux with cgroup v2 mounted writable and
# passwordless sudo; fails closed anywhere else.
integration:
ifeq ($(shell uname -s),Linux)
	@sudo -n env PATH="$(PATH)" bash -ec 'echo $$$$ > /sys/fs/cgroup/cgroup.procs && cd "$(CURDIR)" && $(GO) test -tags=integration -race -count=1 ./internal/platform/sandbox/... && $(GO) test -tags=integration -race -count=1 -run "^TestIntegration" ./internal/app/'
else
	@echo "integration: containment suite is Linux-only; nothing to run on $(shell uname -s)"
endif

FUZZTIME ?= 10s
FUZZ_ATTEMPTS ?= 3
fuzz-smoke:
	@$(MAKE) --no-print-directory fuzz-one FUZZ_TARGET=FuzzEventPayload FUZZ_PKG=./internal/platform/turn/store/
	@$(MAKE) --no-print-directory fuzz-one FUZZ_TARGET=FuzzConfigDecode FUZZ_PKG=./internal/app/config/
	@$(MAKE) --no-print-directory fuzz-one FUZZ_TARGET=FuzzHTMLToMarkdown FUZZ_PKG=./internal/modules/fetch/
	@$(MAKE) --no-print-directory fuzz-one FUZZ_TARGET=FuzzParseManifest FUZZ_PKG=./internal/modules/codeexec/interpreter/
	@$(MAKE) --no-print-directory fuzz-one FUZZ_TARGET=FuzzExtractArchive FUZZ_PKG=./internal/modules/codeexec/interpreter/
	@$(MAKE) --no-print-directory fuzz-one FUZZ_TARGET=FuzzCodeExecuteOutputFiles FUZZ_PKG=./internal/modules/codeexec/
	@$(MAKE) --no-print-directory fuzz-one FUZZ_TARGET=FuzzCodeExecuteRequest FUZZ_PKG=./internal/modules/codeexec/
	@$(MAKE) --no-print-directory fuzz-one FUZZ_TARGET=FuzzEncodeBoundedResult FUZZ_PKG=./internal/modules/codeexec/

# The fuzzer can report the end of its own time budget as
# "context deadline exceeded" instead of a clean pass. Retry only that
# shape; any crasher marker fails immediately.
fuzz-one:
	@attempt=1; \
	while [ $$attempt -le $(FUZZ_ATTEMPTS) ]; do \
		echo "fuzz attempt $$attempt/$(FUZZ_ATTEMPTS): $(FUZZ_TARGET) $(FUZZ_PKG)"; \
		out=$$(mktemp); \
		if $(GO) test -fuzz=$(FUZZ_TARGET) -fuzztime=$(FUZZTIME) $(FUZZ_PKG) >$$out 2>&1; then \
			cat $$out; rm -f $$out; exit 0; \
		fi; \
		cat $$out; \
		if grep -q "Failing input written to" $$out || grep -q "failure while testing seed corpus" $$out || grep -q "minimizing.*failing input" $$out || grep -q "panic:" $$out || grep -q "DATA RACE" $$out; then \
			rm -f $$out; exit 1; \
		fi; \
		fails=$$(grep -c "^--- FAIL:" $$out || true); \
		deadlines=$$(grep -c "context deadline exceeded" $$out || true); \
		progressed=$$(grep -c "fuzz: elapsed:" $$out || true); \
		if [ "$$fails" = "1" ] && [ "$$deadlines" = "1" ] && [ "$$progressed" -ge "1" ]; then \
			echo "transient fuzzer budget expiry, retrying"; \
			rm -f $$out; attempt=$$((attempt+1)); \
			if [ $$attempt -gt $(FUZZ_ATTEMPTS) ]; then \
				echo "fuzzer budget expiry persisted without a crasher, accepting as pass"; \
				exit 0; \
			fi; \
			continue; \
		fi; \
		rm -f $$out; exit 1; \
	done

GORELEASER_VERSION ?= v2.17.1
SYFT_VERSION       ?= v1.42.3
release-check:
	$(GO) run github.com/goreleaser/goreleaser/v2@$(GORELEASER_VERSION) check

catalog-freshness-check:
	$(GO) test -tags release_check -count=1 -run '^TestCatalogFreshnessForRelease$$' ./internal/platform/model/...

release-snapshot: web-build
	$(GO) install github.com/anchore/syft/cmd/syft@$(SYFT_VERSION)
	$(GO) run github.com/goreleaser/goreleaser/v2@$(GORELEASER_VERSION) release --snapshot --clean --skip=sign

exec-container-check:
	scripts/check-exec-container.sh

DEPLOY_HOST    ?= station
DEPLOY_PROFILE ?= native-linux
DEPLOY_REF     ?= HEAD

install: build
	bash scripts/install-aura-server.sh --binary "./$(BINARY)"

deploy-station:
	bash scripts/deploy-station.sh --host "$(DEPLOY_HOST)" --profile "$(DEPLOY_PROFILE)" --ref "$(DEPLOY_REF)"

rollback-station:
	bash scripts/deploy-station.sh --host "$(DEPLOY_HOST)" --rollback

clean:
	rm -f $(BINARY)
	rm -rf dist
