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
# This is evaluated once, only when TAG is not already set, because computing it
# takes a few seconds.
IMAGE_TAG_MK_DIR := $(dir $(lastword $(MAKEFILE_LIST)))
IMAGE_TAGS_SH    := $(IMAGE_TAG_MK_DIR)image-tags.sh
RESOLVE_IMAGES_SH := $(IMAGE_TAG_MK_DIR)resolve-images.sh

ifeq ($(origin TAG),undefined)
TAG := $(shell $(IMAGE_TAGS_SH) --image $(IMAGE))
endif
