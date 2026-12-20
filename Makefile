SEAWEEDFS_IMAGE_PRIMARY   := chrislusf/seaweedfs:4.58@sha256:f26673b1a6c7545d8b68f70513ebe07b71d2c5d1173357039e5b679bcb5ea168
SEAWEEDFS_IMAGE_SECONDARY := chrislusf/seaweedfs:4.57@sha256:ac75168c58bd25cb9a01ae7e41647373c53a20894ed5696f3aa2d17f12a29e6f

SEAWEEDFS_IMAGE   ?= $(SEAWEEDFS_IMAGE_PRIMARY)
COMPAT_REPORT_DIR ?= $(CURDIR)/tests/compat/results

.PHONY: lint compat compat-matrix fixture-clean

lint:
	cd tests && test -z "$$(gofmt -l .)" && go vet ./...

# Run the API compatibility suite against one image (default: the primary pin).
compat:
	cd tests && SEAWEEDFS_FIXTURE_REQUIRED=1 COMPAT_REPORT_DIR=$(COMPAT_REPORT_DIR) \
		SEAWEEDFS_IMAGE=$(SEAWEEDFS_IMAGE) \
		go test ./compat/ -count=1 -v -timeout 15m

# Run the suite against both pinned releases and refresh the recorded results.
compat-matrix:
	$(MAKE) compat SEAWEEDFS_IMAGE=$(SEAWEEDFS_IMAGE_PRIMARY)
	$(MAKE) compat SEAWEEDFS_IMAGE=$(SEAWEEDFS_IMAGE_SECONDARY)

# Remove fixture containers left behind by an interrupted run.
fixture-clean:
	@ids="$$(docker ps -aq --filter label=dev.pulumi-seaweedfs.fixture)"; \
	if [ -n "$$ids" ]; then docker rm --force --volumes $$ids; fi
