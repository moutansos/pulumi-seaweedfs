SHELL := /bin/bash

# Pinned code generation and test toolchain.
PULUMI_VERSION      := 3.282.0
PULUMI_YAML_VERSION := 1.41.0
TOOLS_DIR           := $(CURDIR)/.tools
PULUMI_DIR          := $(TOOLS_DIR)/pulumi-$(PULUMI_VERSION)
PULUMI              := $(PULUMI_DIR)/pulumi
# The pinned CLI must find its own language hosts before any on PATH.
export PATH := $(PULUMI_DIR):$(PATH)

# Provider version embedded in the plugin, schema, and SDKs. Releases override it.
VERSION     ?= 0.0.1-alpha.0
PROVIDER    := pulumi-resource-seaweedfs
PROVIDER_BIN := $(CURDIR)/bin/$(PROVIDER)

IMAGES_FILE := tests/fixture/images.txt
RELEASES    := $(shell awk '$$1 !~ /^[#]/ && NF == 2 { print $$1 }' $(IMAGES_FILE))
image_of     = $(shell awk -v r='$(1)' '$$1 == r { print $$2 }' $(IMAGES_FILE))

# RELEASE selects a pinned image from $(IMAGES_FILE); the first entry is the default.
# An explicit RELEASE always wins over SEAWEEDFS_IMAGE from the environment.
# SEAWEEDFS_IMAGE on the command line tests an image that is not pinned.
ifneq ($(origin SEAWEEDFS_IMAGE),command line)
ifneq ($(origin RELEASE),undefined)
SEAWEEDFS_IMAGE := $(call image_of,$(RELEASE))
endif
endif
RELEASE           ?= $(firstword $(RELEASES))
SEAWEEDFS_IMAGE   ?= $(call image_of,$(RELEASE))
COMPAT_REPORT_DIR ?= $(CURDIR)/tests/compat/results

GO_MODULES := provider tests sdk examples/bucket-go

.PHONY: tools provider schema sdk-go codegen codegen-check lint test-unit test-provider \
	pull compat compat-matrix compat-diff fixture-clean

tools: $(PULUMI)

$(PULUMI):
	scripts/install-pulumi.sh '$(PULUMI_VERSION)' '$(PULUMI_YAML_VERSION)' '$(PULUMI_DIR)'

provider:
	cd provider && go build -trimpath -ldflags "-X main.Version=$(VERSION)" -o '$(PROVIDER_BIN)' ./cmd/$(PROVIDER)

schema.json: provider tools
	'$(PULUMI)' package get-schema '$(PROVIDER_BIN)' > schema.json.tmp
	mv schema.json.tmp schema.json

schema: schema.json

# The Go SDK lives in sdk/go/seaweedfs; sdk/go.mod is maintained by hand.
sdk-go: schema.json tools
	rm -rf sdk/go
	'$(PULUMI)' package gen-sdk schema.json --language go --out sdk
	cd sdk && go build ./... && go vet ./...

codegen: schema sdk-go

# Regenerate with the pinned tools and fail if anything committed changed.
codegen-check: codegen
	git diff --exit-code -- schema.json sdk/
	@untracked="$$(git ls-files --others --exclude-standard -- schema.json sdk/)"; \
	if [ -n "$$untracked" ]; then echo "untracked generated files:"; echo "$$untracked"; exit 1; fi

lint:
	@for m in $(GO_MODULES); do \
		unformatted="$$(cd $$m && gofmt -l .)"; \
		if [ -n "$$unformatted" ]; then echo "gofmt needed in $$m:"; echo "$$unformatted"; exit 1; fi; \
	done
	@set -e; for m in $(GO_MODULES); do (cd $$m && go vet ./... && go mod tidy -diff); done

test-unit:
	cd tests && go test -race -count=1 ./fixture/
	cd provider && go test -race -count=1 ./...

# Provider lifecycle tests: Pulumi CLI programs against a disposable gateway.
test-provider: provider tools pull
	cd tests && SEAWEEDFS_FIXTURE_REQUIRED=1 SEAWEEDFS_IMAGE='$(SEAWEEDFS_IMAGE)' \
		PROVIDER_BIN='$(PROVIDER_BIN)' PULUMI_BIN='$(PULUMI)' \
		go test -race -count=1 -v -timeout 30m ./provider/

pull:
	@test -n '$(SEAWEEDFS_IMAGE)' || { echo "unknown RELEASE '$(RELEASE)'; known: $(RELEASES)"; exit 1; }
	docker pull '$(SEAWEEDFS_IMAGE)'

# Run the API compatibility suite against one pinned release.
compat: pull
	cd tests && SEAWEEDFS_FIXTURE_REQUIRED=1 COMPAT_REPORT_DIR='$(COMPAT_REPORT_DIR)' \
		SEAWEEDFS_IMAGE='$(SEAWEEDFS_IMAGE)' \
		go test -race -count=1 -v -timeout 15m ./compat/

# Run the suite against every pinned release and refresh the recorded results.
compat-matrix:
	@set -e; for r in $(RELEASES); do $(MAKE) compat RELEASE="$$r"; done

# Compare each check's outcome, HTTP status, and error code in NEW_RESULTS with the
# committed results, so upstream behavior changes show up even when the suite passes.
# Details are not compared, because many contain random resource names.
NEW_RESULTS ?= $(COMPAT_REPORT_DIR)
compat-diff:
	@shopt -s nullglob; files=('$(NEW_RESULTS)'/*.json); \
	if [ $${#files[@]} -eq 0 ]; then echo "no reports in $(NEW_RESULTS)"; exit 1; fi; \
	status=0; for f in "$${files[@]}"; do \
		base="tests/compat/results/$$(basename "$$f")"; \
		[ -f "$$base" ] || { echo "new report: $$(basename "$$f")"; continue; }; \
		filter='.observations[] | select(.check | test("name\\[|returned|latency|duration|version") | not) | "\(.check) \(.outcome) \(.httpStatus // "") \(.errorCode // "")"'; \
		if ! diff -u <(jq -r "$$filter" "$$base" | sort -u) <(jq -r "$$filter" "$$f" | sort -u); then status=1; fi; \
	done; exit $$status

# Remove fixture containers left behind by interrupted runs. Set RUN to limit
# the cleanup to one test process (see the dev.pulumi-seaweedfs.run label).
fixture-clean:
	@filter='label=dev.pulumi-seaweedfs.fixture'; \
	if [ -n '$(RUN)' ]; then filter='label=dev.pulumi-seaweedfs.run=$(RUN)'; fi; \
	ids="$$(docker ps -aq --filter "$$filter")"; \
	if [ -n "$$ids" ]; then docker rm --force --volumes $$ids; fi
