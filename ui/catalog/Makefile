include ../../hack/image-labels.mk
REGISTRY ?= icr.io/ai-services-private
IMAGE ?= catalog-ui
include ../../hack/image-tag.mk
CREDS_ARG := $(if $(and $(REGISTRY_USER),$(REGISTRY_PASSWORD)),--creds="$(REGISTRY_USER):$(REGISTRY_PASSWORD)")

CONTAINER_BUILDER ?= podman

FULL_IMAGE := $(REGISTRY)/$(IMAGE):$(TAG)

.PHONY: build push run stop rm logs clean image-tag

build:
	$(CONTAINER_BUILDER) build $(IMAGE_LABEL_ARGS) -t $(FULL_IMAGE) .

push:
	$(CONTAINER_BUILDER) push $(CREDS_ARG) $(FULL_IMAGE)
ifneq ($(strip $(BRANCH_TAG)),)
	$(CONTAINER_BUILDER) tag $(FULL_IMAGE) $(REGISTRY)/$(IMAGE):$(BRANCH_TAG)
	$(CONTAINER_BUILDER) push $(CREDS_ARG) $(REGISTRY)/$(IMAGE):$(BRANCH_TAG)
endif

run:
	$(CONTAINER_BUILDER) run -d \
		--name $(IMAGE) \
		-p 8081:8081 \
		$(FULL_IMAGE)

stop:
	-$(CONTAINER_BUILDER) stop $(IMAGE)

rm:
	-$(CONTAINER_BUILDER) rm $(IMAGE)

logs:
	$(CONTAINER_BUILDER) logs -f $(IMAGE)

clean: stop rm
	-$(CONTAINER_BUILDER) rmi $(FULL_IMAGE)

image-tag:
	@echo $(TAG)
