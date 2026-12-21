SHELL := /bin/bash

# Pinned code generation and test toolchain.
PULUMI_VERSION      := 3.282.0
PULUMI_YAML_VERSION := 1.41.0
PULUMI_JAVA_VERSION := 1.40.7
PULUMI_HCL_VERSION  := 0.21.0
SCHEMA_TOOLS_VERSION := 0.8.1
TOOLS_DIR           := $(CURDIR)/.tools
# The directory name changes with any pinned version, so a bump reinstalls.
PULUMI_DIR          := $(TOOLS_DIR)/pulumi-$(PULUMI_VERSION)-yaml$(PULUMI_YAML_VERSION)-java$(PULUMI_JAVA_VERSION)-hcl$(PULUMI_HCL_VERSION)-st$(SCHEMA_TOOLS_VERSION)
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

GO_MODULES := provider tests sdk examples/go

SDK_LANGUAGES := go nodejs python dotnet java

.PHONY: tools provider schema codegen codegen-check schema-compat lint test-unit test-provider test-languages test-dist \
	test-release-download test-published \
	$(addprefix sdk-,$(SDK_LANGUAGES)) \
	pull compat compat-matrix compat-diff fixture-clean

tools: $(PULUMI)

$(PULUMI):
	scripts/install-pulumi.sh '$(PULUMI_VERSION)' '$(PULUMI_YAML_VERSION)' '$(PULUMI_JAVA_VERSION)' \
		'$(PULUMI_HCL_VERSION)' '$(SCHEMA_TOOLS_VERSION)' '$(PULUMI_DIR)'

provider:
	cd provider && go build -trimpath -ldflags "-X main.Version=$(VERSION)" -o '$(PROVIDER_BIN)' ./cmd/$(PROVIDER)

schema.json: provider tools
	'$(PULUMI)' package get-schema '$(PROVIDER_BIN)' > schema.json.tmp
	mv schema.json.tmp schema.json

schema: schema.json

# Generated SDKs live in sdk/<language>. The Go SDK is sdk/go/seaweedfs in the
# module defined by sdk/go.mod, which is maintained by hand.
$(addprefix sdk-,$(SDK_LANGUAGES)): sdk-%: schema.json tools
	rm -rf sdk/$*
	'$(PULUMI)' package gen-sdk schema.json --language $* --out sdk

codegen: schema $(addprefix sdk-,$(SDK_LANGUAGES))
	cd sdk && go build ./... && go vet ./...

# Fail if schema.json breaks programs written against SCHEMA_BASE (a commit,
# branch, or tag), for example by removing a property, or renames a package or
# import path. Set ALLOW_BREAKING=1 for an intended breaking change, which needs
# a new major version (minor before 1.0).
PACKAGE_NAMES := {name, nodejs: .language.nodejs.packageName, python: .language.python.packageName, \
	csharp: .language.csharp.rootNamespace, java: .language.java.basePackage, go: .language.go.importBasePath}
SCHEMA_BASE ?= origin/main
schema-compat: tools
	@mkdir -p '$(BUILD_DIR)'
	git show '$(SCHEMA_BASE):schema.json' > '$(BUILD_DIR)/schema-base.json'
	@'$(PULUMI_DIR)/schema-tools' compare -p seaweedfs --old-path '$(BUILD_DIR)/schema-base.json' --new-path schema.json
	@breaking=; \
	if ! '$(PULUMI_DIR)/schema-tools' compare -p seaweedfs --old-path '$(BUILD_DIR)/schema-base.json' \
		--new-path schema.json --json --summary | jq -e '.summary | length == 0' >/dev/null; then \
		breaking=1; echo "schema.json has breaking changes against $(SCHEMA_BASE)"; fi; \
	if ! diff <(jq -S '$(PACKAGE_NAMES)' '$(BUILD_DIR)/schema-base.json') <(jq -S '$(PACKAGE_NAMES)' schema.json); then \
		breaking=1; echo "SDK package names changed against $(SCHEMA_BASE)"; fi; \
	if [ -n "$$breaking" ]; then \
		if [ '$(ALLOW_BREAKING)' = 1 ]; then echo "allowed by ALLOW_BREAKING=1"; else exit 1; fi; \
	fi

# Regenerate with the pinned tools and fail if anything committed changed.
codegen-check: codegen
	git diff --exit-code -- schema.json sdk/
	@untracked="$$(git ls-files --others --exclude-standard -- schema.json sdk/)"; \
	if [ -n "$$untracked" ]; then echo "untracked generated files:"; echo "$$untracked"; exit 1; fi

# Package each SDK under build/ from a copy of sdk/<language>, so build output
# never lands in the generated tree. Packages: build/packages (npm, wheel,
# sdist, nupkg) and build/maven (a file-based Maven repository).
BUILD_DIR      := $(CURDIR)/build
PACKAGES_DIR   := $(BUILD_DIR)/packages
MAVEN_REPO     := $(BUILD_DIR)/maven
PY_BUILD_PIN   := build==1.3.0
# Pins the isolated build backend that python -m build installs.
PY_CONSTRAINTS := $(CURDIR)/scripts/python-build-constraints.txt

.PHONY: build-sdks $(addprefix build-,nodejs python dotnet java)

build-sdks: build-nodejs build-python build-dotnet build-java

define fresh_copy
	rm -rf '$(BUILD_DIR)/$(1)' && mkdir -p '$(BUILD_DIR)' '$(PACKAGES_DIR)'
	cp -R sdk/$(1) '$(BUILD_DIR)/$(1)'
	cp LICENSE '$(BUILD_DIR)/$(1)/'
endef

build-nodejs:
	$(call fresh_copy,nodejs)
	cd '$(BUILD_DIR)/nodejs' && npm install --no-audit --no-fund --no-package-lock && npx tsc
	cp sdk/README.md LICENSE '$(BUILD_DIR)/nodejs/package.json' '$(BUILD_DIR)/nodejs/bin/'
	rm -f '$(PACKAGES_DIR)'/*.tgz
	cd '$(BUILD_DIR)/nodejs/bin' && npm pack --pack-destination '$(PACKAGES_DIR)'

build-python:
	$(call fresh_copy,python)
	cp sdk/README.md '$(BUILD_DIR)/python/README.md'
	python3 -m venv '$(BUILD_DIR)/python-venv'
	'$(BUILD_DIR)/python-venv/bin/pip' install --quiet '$(PY_BUILD_PIN)'
	rm -f '$(PACKAGES_DIR)'/*.whl '$(PACKAGES_DIR)'/*.tar.gz
	PIP_CONSTRAINT='$(PY_CONSTRAINTS)' '$(BUILD_DIR)/python-venv/bin/python' -m build --outdir '$(PACKAGES_DIR)' '$(BUILD_DIR)/python'

build-dotnet:
	$(call fresh_copy,dotnet)
	cp sdk/README.md '$(BUILD_DIR)/dotnet/README.md'
	cp scripts/dotnet-package.props '$(BUILD_DIR)/dotnet/Directory.Build.props'
	rm -f '$(PACKAGES_DIR)'/*.nupkg '$(PACKAGES_DIR)'/*.snupkg
	dotnet pack '$(BUILD_DIR)/dotnet' --configuration Release --output '$(PACKAGES_DIR)' -p:GeneratePackageOnBuild=false

# Needs JDK 11 (the generated build requests a Java 11 toolchain) and Gradle 8.
build-java:
	$(call fresh_copy,java)
	rm -rf '$(MAVEN_REPO)'
	@# pulumi-java leaves the POM's license, name, and developer empty for
	@# non-Pulumi packages; Maven Central rejects that.
	python3 scripts/java-package.py '$(BUILD_DIR)/java/build.gradle'
	cd '$(BUILD_DIR)/java' && PACKAGE_VERSION='$(VERSION)' \
		gradle --no-daemon --quiet -Dmaven.repo.local='$(MAVEN_REPO)' publishToMavenLocal

# Licenses of the Go modules compiled into the plugin, for every platform a
# release builds. MPL-2.0 is file-level copyleft; those modules are used
# unmodified. Anything else needs review before it is added here.
# github.com/mattn/go-localereader (Windows, via bubbletea) has no LICENSE
# file; its README states MIT.
GO_LICENSES_VERSION := v2.0.1
GO_LICENSES         := $(TOOLS_DIR)/go-licenses-$(GO_LICENSES_VERSION)/go-licenses
ALLOWED_LICENSES    := Apache-2.0,BSD-2-Clause,BSD-3-Clause,ISC,MIT,MPL-2.0,Unicode-DFS-2016
LICENSE_IGNORES     := github.com/moutansos/pulumi-seaweedfs github.com/mattn/go-localereader
RELEASE_PLATFORMS   := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64

$(GO_LICENSES):
	GOBIN='$(dir $(GO_LICENSES))' go install github.com/google/go-licenses/v2@$(GO_LICENSES_VERSION)

.PHONY: licenses
licenses: $(GO_LICENSES)
	@cd provider && for p in $(RELEASE_PLATFORMS); do \
		if ! out="$$(GOOS=$${p%/*} GOARCH=$${p#*/} '$(GO_LICENSES)' check \
			$(addprefix --ignore ,$(LICENSE_IGNORES)) --allowed_licenses='$(ALLOWED_LICENSES)' \
			./cmd/$(PROVIDER) 2>&1)"; then \
			echo "$$p:"; echo "$$out" | grep -v '^W[0-9]\|\.[sh]$$'; exit 1; fi; \
	done; echo "licenses: all allowed on $(RELEASE_PLATFORMS)"

# Release archives for every platform, named as the Pulumi CLI expects to
# download them: pulumi-resource-seaweedfs-v<version>-<os>-<arch>.tar.gz with the
# binary at the root, plus LICENSE, README.md, and the license texts (and, for
# MPL-2.0, the source) of Go and the modules compiled in. Archives are reproducible:
# fixed order, owner, and modification time (the last commit's).
DIST_DIR := $(BUILD_DIR)/dist
SOURCE_DATE_EPOCH ?= $(shell git log -1 --format=%ct)

.PHONY: dist
dist: $(GO_LICENSES)
	rm -rf '$(DIST_DIR)' && mkdir -p '$(DIST_DIR)'
	@set -e; for p in $(RELEASE_PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; ext=; [ "$$os" = windows ] && ext=.exe; \
		stage='$(DIST_DIR)/stage'/$$os-$$arch; mkdir -p "$$stage"; \
		echo "building $$os/$$arch"; \
		(cd provider && CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath \
			-ldflags "-s -w -X main.Version=$(VERSION)" -o "$$stage/$(PROVIDER)$$ext" ./cmd/$(PROVIDER)); \
		(cd provider && GOOS=$$os GOARCH=$$arch '$(GO_LICENSES)' save ./cmd/$(PROVIDER) \
			$(addprefix --ignore ,$(LICENSE_IGNORES)) --save_path "$$stage/THIRD_PARTY_LICENSES" \
			2>"$$stage.log") || { cat "$$stage.log"; exit 1; }; \
		third="$$stage/THIRD_PARTY_LICENSES"; mkdir -p "$$third/go"; cp "$$(cd provider && go env GOROOT)/LICENSE" "$$third/go/LICENSE"; \
		if [ "$$os" = windows ]; then mkdir -p "$$third/github.com/mattn/go-localereader"; \
			cp scripts/licenses/go-localereader.LICENSE "$$third/github.com/mattn/go-localereader/LICENSE"; fi; \
		cp LICENSE README.md "$$stage/"; \
		tar --sort=name --owner=0 --group=0 --numeric-owner --mode='u=rwX,go=rX' --mtime=@$(SOURCE_DATE_EPOCH) \
			-C "$$stage" -czf '$(DIST_DIR)'/$(PROVIDER)-v$(VERSION)-$$os-$$arch.tar.gz .; \
	done
	rm -rf '$(DIST_DIR)/stage'
	cp schema.json '$(DIST_DIR)/schema.json'
	cd '$(DIST_DIR)' && sha256sum *.tar.gz schema.json > checksums.txt

# The CLI installs the plugin from the archives of `make dist`, served locally.
test-dist: tools pull
	@test -f '$(DIST_DIR)/$(PROVIDER)-v$(VERSION)-linux-amd64.tar.gz' || { echo "run make dist first"; exit 1; }
	cd tests && SEAWEEDFS_FIXTURE_REQUIRED=1 SEAWEEDFS_IMAGE='$(SEAWEEDFS_IMAGE)' \
		PROVIDER_BIN='$(PROVIDER_BIN)' PULUMI_BIN='$(PULUMI)' \
		PLUGIN_VERSION='$(VERSION)' PLUGIN_DIST_DIR='$(DIST_DIR)' \
		go test -count=1 -v -timeout 15m -run TestPluginDownload ./provider/

# After a release: the CLI installs VERSION of the plugin from the GitHub release.
test-release-download: provider tools pull
	cd tests && SEAWEEDFS_FIXTURE_REQUIRED=1 SEAWEEDFS_IMAGE='$(SEAWEEDFS_IMAGE)' \
		PROVIDER_BIN='$(PROVIDER_BIN)' PULUMI_BIN='$(PULUMI)' \
		PLUGIN_VERSION='$(VERSION)' PLUGIN_DOWNLOAD_URL='github://api.github.com/moutansos/pulumi-seaweedfs' \
		go test -count=1 -v -timeout 15m -run TestPluginDownload ./provider/

# After a release: the examples with VERSION of every published SDK, installed
# from npm, NuGet, and the Go module proxy, with no plugin cached.
test-published: provider tools pull
	cd tests && SEAWEEDFS_FIXTURE_REQUIRED=1 SEAWEEDFS_IMAGE='$(SEAWEEDFS_IMAGE)' \
		PROVIDER_BIN='$(PROVIDER_BIN)' PULUMI_BIN='$(PULUMI)' \
		SDK_SOURCE=published SDK_VERSION='$(VERSION)' \
		go test -count=1 -v -timeout 45m -run TestLanguages ./provider/

lint:
	@for m in $(GO_MODULES); do \
		unformatted="$$(cd $$m && gofmt -l .)"; \
		if [ -n "$$unformatted" ]; then echo "gofmt needed in $$m:"; echo "$$unformatted"; exit 1; fi; \
	done
	@set -e; for m in $(GO_MODULES); do (cd $$m && go vet ./... && go mod tidy -diff); done

test-unit:
	cd scripts && python3 -m unittest -q version_test
	cd tests && go test -race -count=1 ./fixture/
	cd provider && go test -race -count=1 ./...

# Provider lifecycle tests: Pulumi CLI programs against a disposable gateway.
test-provider: provider tools pull
	cd tests && SEAWEEDFS_FIXTURE_REQUIRED=1 SEAWEEDFS_IMAGE='$(SEAWEEDFS_IMAGE)' \
		PROVIDER_BIN='$(PROVIDER_BIN)' PULUMI_BIN='$(PULUMI)' \
		go test -race -count=1 -v -timeout 30m -skip 'TestLanguages|TestPluginDownload' ./provider/

# The four-resource example in every language, against the SDK packages from
# build-sdks. Needs Node.js, Python 3, the .NET 10 SDK, JDK 11, and Gradle 8.
test-languages: provider tools pull build-sdks
	cd tests && SEAWEEDFS_FIXTURE_REQUIRED=1 SEAWEEDFS_IMAGE='$(SEAWEEDFS_IMAGE)' \
		PROVIDER_BIN='$(PROVIDER_BIN)' PULUMI_BIN='$(PULUMI)' \
		SDK_PACKAGES_DIR='$(PACKAGES_DIR)' SDK_MAVEN_REPO='$(MAVEN_REPO)' \
		go test -race -count=1 -v -timeout 45m -run TestLanguages ./provider/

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
