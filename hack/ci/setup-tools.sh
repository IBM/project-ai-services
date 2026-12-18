#!/usr/bin/env bash
# Make sure the tools used by hack/image-tags.sh, hack/resolve-images.sh and
# hack/make-overlay.sh are available on a CI runner: git, jq, yq (mikefarah v4) and
# skopeo. jq and skopeo come from the runner image or the distribution; yq is
# downloaded with a pinned version and checksum when it is missing.
#
# Usage: hack/ci/setup-tools.sh

set -euo pipefail

YQ_VERSION="v4.44.3"
declare -A YQ_SHA256=(
    [amd64]="a2c097180dd884a8d50c956ee16a9cec070f30a7947cf4ebf87d5f36213e9ed7"
    [arm64]="0e7e1524f68d91b3ff9b089872d185940ab0fa020a5a9052046ef10547023156"
    [ppc64le]="785b7cef4109301347fc94b71b6797b65c4c503bd151428c33255b049b212e7e"
)

sudo_cmd() { if [[ $EUID -eq 0 ]]; then "$@"; else sudo "$@"; fi; }

install_packages() {
    local pkgs=("$@")
    [[ ${#pkgs[@]} -gt 0 ]] || return 0
    if command -v apt-get >/dev/null; then
        sudo_cmd apt-get update -qq && sudo_cmd apt-get install -y -qq "${pkgs[@]}"
    elif command -v dnf >/dev/null; then
        sudo_cmd dnf install -y -q "${pkgs[@]}"
    elif command -v yum >/dev/null; then
        sudo_cmd yum install -y -q "${pkgs[@]}"
    else
        echo "setup-tools: no supported package manager to install: ${pkgs[*]}" >&2
        exit 1
    fi
}

missing=()
for tool in git jq skopeo; do
    command -v "$tool" >/dev/null || missing+=("$tool")
done
install_packages "${missing[@]}"

if ! yq --version 2>/dev/null | grep -q 'mikefarah'; then
    case "$(uname -m)" in
        x86_64)  arch=amd64 ;;
        aarch64) arch=arm64 ;;
        ppc64le) arch=ppc64le ;;
        *) echo "setup-tools: unsupported architecture $(uname -m)" >&2; exit 1 ;;
    esac
    tmp="$(mktemp)"
    curl -fsSL --retry 3 -o "$tmp" "https://github.com/mikefarah/yq/releases/download/${YQ_VERSION}/yq_linux_${arch}"
    echo "${YQ_SHA256[$arch]}  $tmp" | sha256sum -c - >/dev/null
    sudo_cmd install -m 0755 "$tmp" /usr/local/bin/yq
    rm -f "$tmp"
fi

for tool in git jq yq skopeo; do
    command -v "$tool" >/dev/null || { echo "setup-tools: $tool is still missing" >&2; exit 1; }
done
echo "setup-tools: git, jq, yq, skopeo are available"
