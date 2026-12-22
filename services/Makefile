include ../hack/image-labels.mk
REGISTRY?=icr.io/ai-services-private
CONTAINER_BUILDER?=podman
CREDS_ARG := $(if $(and $(REGISTRY_USER),$(REGISTRY_PASSWORD)),--creds="$(REGISTRY_USER):$(REGISTRY_PASSWORD)")

SERVICE_MAKEFILE := $(SERVICE)/Makefile

ifeq ($(strip $(SERVICE)),)
$(error SERVICE is required. Usage: make build SERVICE=chatbot)
endif

ifeq ($(wildcard $(SERVICE_MAKEFILE)),)
$(error Unknown service '$(SERVICE)'. Expected services/<name>/Makefile)
endif

include $(SERVICE_MAKEFILE)
include ../hack/image-tag.mk

# The service images are built on service-base. Its reference is resolved from the content of
# images/service-base (an existing <branch>-<hash> tag of this branch, the PR base or main), so
# nobody has to bump it in the Containerfiles. Override it with BASE_IMAGE=<ref>, or set
# BASE_FALLBACK=main to use the moving :main tag when the base has not been published yet.
BASE_FALLBACK ?= none
ifeq ($(origin BASE_IMAGE),undefined)
BASE_IMAGE = $(eval BASE_IMAGE := $$(shell ../hack/resolve-images.sh --image service-base --fallback $(BASE_FALLBACK) --print-ref --quiet))$(BASE_IMAGE)
endif

build:
	@test -n "$(BASE_IMAGE)" || { echo "Could not resolve the service-base image. Build and push it first, or set BASE_IMAGE=<ref> or BASE_FALLBACK=main." >&2; exit 1; }
	$(CONTAINER_BUILDER) build $(call image_labels,$(SERVICE)/Containerfile) $(CREDS_ARG) --build-arg BASE_IMAGE=$(BASE_IMAGE) -f $(SERVICE)/Containerfile -t $(REGISTRY)/$(IMAGE):$(TAG) .
.PHONY: build

push:
	$(CONTAINER_BUILDER) push $(CREDS_ARG) $(REGISTRY)/$(IMAGE):$(TAG)
ifneq ($(strip $(BRANCH_TAG)),)
	$(CONTAINER_BUILDER) tag $(REGISTRY)/$(IMAGE):$(TAG) $(REGISTRY)/$(IMAGE):$(BRANCH_TAG)
	$(CONTAINER_BUILDER) push $(CREDS_ARG) $(REGISTRY)/$(IMAGE):$(BRANCH_TAG)
endif
.PHONY: push

image-tag:
	@echo $(TAG)
.PHONY: image-tag
