# Shared make snippet that derives TAG from the content of the image's folder.
#
# Include it after IMAGE is defined:
#   IMAGE=chatbot-ui
#   include ../../hack/image-tag.mk
#
# TAG is "<branch>-<12 hex of the content hash>", computed by hack/image-tags.sh
# from hack/images.yaml. Nobody bumps it by hand. Override it on the command line
# (make build TAG=dev) for a one-off local image.
#
# TAG is computed lazily and only once: targets that never use it (make swagger,
# make test, ...) do not pay the few seconds it takes.
IMAGE_TAG_MK_DIR := $(dir $(lastword $(MAKEFILE_LIST)))
IMAGE_TAGS_SH    := $(IMAGE_TAG_MK_DIR)image-tags.sh

ifeq ($(origin TAG),undefined)
TAG = $(eval TAG := $$(shell $(IMAGE_TAGS_SH) --image $(IMAGE)))$(TAG)
endif
