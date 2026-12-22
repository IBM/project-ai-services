include ../hack/image-labels.mk
REGISTRY ?= icr.io/ai-services-private
IMAGE = ai-services
include ../hack/image-tag.mk
CONTAINER_BUILDER ?= podman
CREDS_ARG := $(if $(and $(REGISTRY_USER),$(REGISTRY_PASSWORD)),--creds="$(REGISTRY_USER):$(REGISTRY_PASSWORD)")

GO := go
# Build tags
BUILDTAGS := exclude_graphdriver_btrfs containers_image_openpgp remote
BIN = ./bin

# This will be overridden when we build and upload binary to artifact
VERSION ?= $(shell git describe --tags --always)
GITCOMMIT ?= $(shell git rev-parse --short HEAD)
BUILDDATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)

# Multi-architecture build configuration
# Supported OS: darwin, linux
# Supported architectures: amd64 (x86), ppc64le, arm64
GOOS ?= $(shell go env GOOS)
GOARCH ?= $(shell go env GOARCH)

# Define all target platforms
PLATFORMS := \
	darwin/amd64 \
	darwin/arm64 \
	linux/amd64 \
	linux/ppc64le

# Container images embedded in the binary are not pinned in git. They are resolved from the content
# of each image's folder (hack/image-tags.sh) and looked up in the registry (hack/resolve-images.sh).
# make-overlay.sh then writes a `go build -overlay` that substitutes the resolved references for the
# embedded values.yaml files, so the working tree is never modified.
#
#   IMAGE_RESOLVE=false     plain go build. Untagged images fall back to :main at run time.
#   IMAGE_FALLBACK=main     use the moving :main tag for images that are not in the registry yet
#                           (local builds of unpushed changes).
#   IMAGE_BRANCH=<branch>   branch prefix for detached checkouts, e.g. a release tag.
#   IMAGE_CANDIDATES=a,b    branch prefixes to try in order (default: current branch, PR base, main).
#   IMAGE_ANY_BRANCH=true   accept an image of the right content under any branch prefix (the PR preview
#                           knows a commit, not a branch name).
#   IMAGE_ALLOW_MISSING=    set empty (releases) to fail when ai-services itself is not in the registry.
#                           By default it may be missing: it is the image being built right now.
IMAGE_RESOLVE ?= true
IMAGE_FALLBACK ?= none
IMAGE_ALLOW_MISSING ?= ai-services
IMAGE_ANY_BRANCH ?= false
OVERLAY_DIR := .overlay
IMAGE_RESOLVED ?= $(OVERLAY_DIR)/resolved.json
ifeq ($(IMAGE_RESOLVE),true)
OVERLAY_FLAG = -overlay $(abspath $(OVERLAY_DIR))/overlay.json
TOOL_IMAGE_LDFLAG = -X 'github.com/project-ai-services/ai-services/internal/pkg/vars.ToolImage=$$(cat $(OVERLAY_DIR)/tool-image)'
endif

# $(call go_build,<os>,<arch>)
go_build = CGO_ENABLED=0 GOOS=$(1) GOARCH=$(2) $(GO) build -trimpath $(BUILDFLAGS) $(OVERLAY_FLAG) \
     -o $(BIN)/ai-services-$(1)-$(2) \
     -tags "$(BUILDTAGS)" \
     -ldflags " \
    -X 'github.com/project-ai-services/ai-services/cmd/ai-services/cmd/version.Version=$(VERSION)' \
    -X 'github.com/project-ai-services/ai-services/cmd/ai-services/cmd/version.GitCommit=$(GITCOMMIT)' \
    -X 'github.com/project-ai-services/ai-services/cmd/ai-services/cmd/version.BuildDate=$(BUILDDATE)' \
    $(TOOL_IMAGE_LDFLAG) \
     " \
     ./cmd/ai-services

BUILD_CMD = $(call go_build,$(GOOS),$(GOARCH))

REPORT_DIR := tests/e2e/reports
RUN_ID := $(shell date +%s)
export RUN_ID

TEST_BASE = ginkgo -r --procs=1 --tags "$(BUILDTAGS)"
TEST_PKG = ./tests/e2e
TEST_ARGS ?=
# Exclude the standalone catalog-configure suite from the full e2e run.
# Run it independently with: ginkgo --label-filter="catalog-configure" ./tests/e2e
TEST_FILTER = --label-filter="!catalog-configure"
JUNIT_FLAG  = --junit-report=report-$(RUN_ID).xml --output-dir=$(REPORT_DIR)

# Shared passthrough args (app-name, delete-app, runtime)
TEST_PASSTHROUGH = -- $(if $(APP_NAME),--app-name=$(APP_NAME),) \
                      $(if $(DELETE_APP),--delete-app=$(DELETE_APP),) \
                      $(if $(APP_RUNTIME),--runtime=$(APP_RUNTIME),)

TEST_CMD = $(TEST_BASE) $(TEST_FILTER) $(TEST_ARGS) $(TEST_PKG) $(TEST_PASSTHROUGH)

.PHONY: default
default:
ifdef TEST
	$(TEST_CMD)
else
	$(MAKE) bin
endif

# Resolve the images to embed and write the Go overlay. Always re-run: the result depends on the
# git tree and on what is in the registry.
.PHONY: resolve-images
resolve-images:
ifeq ($(IMAGE_RESOLVE),true)
	@mkdir -p $(OVERLAY_DIR)
	@IMAGE_BRANCH="$(IMAGE_BRANCH)" ../hack/resolve-images.sh \
		$(if $(IMAGE_CANDIDATES),--candidates $(IMAGE_CANDIDATES),) \
		--fallback $(IMAGE_FALLBACK) $(if $(filter true,$(IMAGE_ANY_BRANCH)),--any-branch) \
		$(if $(IMAGE_ALLOW_MISSING),--allow-missing $(IMAGE_ALLOW_MISSING),) \
		--output $(IMAGE_RESOLVED)
	@../hack/make-overlay.sh --resolved $(IMAGE_RESOLVED) --assets assets --out $(OVERLAY_DIR)
else
	@echo "IMAGE_RESOLVE=false: embedded images are not resolved"
endif

.PHONY: bin
bin: resolve-images
	$(BUILD_CMD)

# Build binaries for all supported platforms
.PHONY: binaries
binaries: resolve-images
	@echo "Building ai-services for all platforms..."
	@mkdir -p $(BIN)
	@$(foreach platform,$(PLATFORMS), \
		$(eval OS := $(word 1,$(subst /, ,$(platform)))) \
		$(eval ARCH := $(word 2,$(subst /, ,$(platform)))) \
		echo "Building for $(OS)/$(ARCH)..." && \
		$(call go_build,$(OS),$(ARCH)) || exit 1; \
	)
	@echo "All binaries built successfully in $(BIN)/"
	@ls -lh $(BIN)/

# Build binary for specific OS and architecture
# Usage: make binary GOOS=linux GOARCH=ppc64le
.PHONY: binary
binary: resolve-images
	@echo "Building ai-services for $(GOOS)/$(GOARCH)..."
	@mkdir -p $(BIN)
	$(BUILD_CMD)
	@echo "Binary built: $(BIN)/ai-services-$(GOOS)-$(GOARCH)"

# Container image build. The overlay is generated on the host (it needs git and the registry) and
# is part of the build context (.overlay), so the Containerfile only runs go build.
build: resolve-images
	@echo "Building container image with catalog API enabled"
	$(CONTAINER_BUILDER) build $(IMAGE_LABEL_ARGS) --build-arg CMD_VERSION=$(VERSION) \
    --build-arg GITCOMMIT=$(GITCOMMIT) --build-arg BUILDDATE=$(BUILDDATE) \
    --build-arg BUILDTAGS="$(BUILDTAGS)" --build-arg IMAGE_RESOLVE=$(IMAGE_RESOLVE) \
    -t $(REGISTRY)/$(IMAGE):$(TAG) .
.PHONY: build

push:
	$(CONTAINER_BUILDER) push $(CREDS_ARG) $(REGISTRY)/$(IMAGE):$(TAG)
ifneq ($(strip $(BRANCH_TAG)),)
	$(CONTAINER_BUILDER) tag $(REGISTRY)/$(IMAGE):$(TAG) $(REGISTRY)/$(IMAGE):$(BRANCH_TAG)
	$(CONTAINER_BUILDER) push $(CREDS_ARG) $(REGISTRY)/$(IMAGE):$(BRANCH_TAG)
endif
.PHONY: push

test:
	$(TEST_CMD)

test-generate-report:
	@echo "Using RUN_ID=$(RUN_ID)"
	$(TEST_BASE) $(TEST_FILTER) $(TEST_ARGS) $(JUNIT_FLAG) $(TEST_PKG) $(TEST_PASSTHROUGH)

.PHONY: swagger
swagger:
	@echo "Generating Swagger documentation..."
	@swag init -g internal/pkg/catalog/apiserver/apiserver.go -o docs --parseDependency --parseInternal
	@echo "Swagger docs generated at docs/"

.PHONY: swagger-fmt
swagger-fmt:
	@echo "Formatting Swagger comments..."
	@swag fmt --exclude tests

image-tag:
	@echo $(TAG)
