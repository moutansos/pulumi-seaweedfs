SHELL := /bin/bash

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

.PHONY: lint test-unit pull compat compat-matrix compat-diff fixture-clean

lint:
	@cd tests && unformatted="$$(gofmt -l .)" && \
		if [ -n "$$unformatted" ]; then echo "gofmt needed:"; echo "$$unformatted"; exit 1; fi
	cd tests && go vet ./...
	cd tests && go mod tidy -diff

test-unit:
	cd tests && go test -race -count=1 ./fixture/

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
