#!/usr/bin/env bash
# Compute content-addressed image tags for every image in hack/images.yaml.
#
#   tag = <branch>-<H>
#   H   = first 12 hex chars of sha256 over the git tree hashes of the image's
#         input folders, the H of its base image and, for images that embed
#         the others (ai-services), the H of every other image.
#
# The branch is not part of H, so identical content has the same H on every
# branch. See docs/proposals/content-addressed-image-tags.md.
#
# Usage:
#   hack/image-tags.sh                      # JSON for all images
#   hack/image-tags.sh --image chatbot-ui   # print only that image's tag
#   hack/image-tags.sh --format text        # "<image> <tag>" lines
#   hack/image-tags.sh --hash --image NAME  # print only H (no branch prefix)
#
# Options:
#   --branch NAME   Branch used as tag prefix. Default: $IMAGE_BRANCH, else
#                   $GITHUB_HEAD_REF, else $GITHUB_REF_NAME, else the current
#                   git branch. Set IMAGE_BRANCH for detached checkouts such as
#                   a release tag (for example IMAGE_BRANCH=release-0.5).
#   --manifest FILE Manifest to read. Default: hack/images.yaml.
#
# A component with uncommitted changes gets "-dirty" appended to its tag. Such
# a tag is never published, so callers must treat it as "build locally".

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(git -C "$SCRIPT_DIR" rev-parse --show-toplevel)"
MANIFEST="$SCRIPT_DIR/images.yaml"
FORMAT=json
ONLY_IMAGE=""
HASH_ONLY=false
BRANCH=""

die() { echo "image-tags: $*" >&2; exit 1; }

while [[ $# -gt 0 ]]; do
    case "$1" in
        --image)    ONLY_IMAGE="${2:?--image needs a value}"; shift 2 ;;
        --format)   FORMAT="${2:?--format needs a value}"; shift 2 ;;
        --branch)   BRANCH="${2:?--branch needs a value}"; shift 2 ;;
        --manifest) MANIFEST="${2:?--manifest needs a value}"; shift 2 ;;
        --hash)     HASH_ONLY=true; shift ;;
        -h|--help)  sed -n '2,/^$/p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; exit 0 ;;
        *)          die "unknown option: $1" ;;
    esac
done

case "$FORMAT" in json|text) ;; *) die "--format must be json or text" ;; esac
for tool in git jq yq shasum; do
    command -v "$tool" >/dev/null || die "missing required tool: $tool"
done

cd "$REPO_ROOT"
MANIFEST_JSON="$(yq e -o=json '.' "$MANIFEST")"

mf() { jq -r "$1" <<<"$MANIFEST_JSON"; }

# Read the manifest once: one line per image "name|inputs (space separated)|base|embeds".
IMAGE_NAMES=()
while IFS='|' read -r n i b e; do
    IMAGE_NAMES+=("$n")
    k="${n//[^A-Za-z0-9]/_}"
    printf -v "INPUTS_$k" '%s' "$i"
    printf -v "BASE_$k" '%s' "$b"
    printf -v "EMBEDS_$k" '%s' "$e"
done < <(jq -r '.images | to_entries | sort_by(.key)[] |
    "\(.key)|\((.value.inputs // [.value.dir]) | join(" "))|\(.value.base // "")|\(.value.embeds // false)"' <<<"$MANIFEST_JSON")

# --- branch prefix -----------------------------------------------------------

sanitize_branch() {
    local b="$1"
    b="$(printf '%s' "$b" | tr '[:upper:]' '[:lower:]' | sed -E 's#[^a-z0-9_.-]+#-#g; s#^[.-]+##')"
    b="${b:0:40}"
    b="$(printf '%s' "$b" | sed -E 's#[.-]+$##')"
    [[ -n "$b" ]] || b="detached"
    printf '%s' "$b"
}

if [[ -z "$BRANCH" ]]; then
    BRANCH="${IMAGE_BRANCH:-${GITHUB_HEAD_REF:-}}"
    [[ -n "$BRANCH" ]] || BRANCH="${GITHUB_REF_NAME:-}"
    [[ -n "$BRANCH" ]] || BRANCH="$(git branch --show-current 2>/dev/null || true)"
fi
BRANCH="$(sanitize_branch "$BRANCH")"

# --- tree hashes -------------------------------------------------------------

TMP_INDEX="$(mktemp)"
trap 'rm -f "$TMP_INDEX"' EXIT

# Prints "<tree-hash> <clean|dirty>" for a repo-relative folder.
tree_of() {
    local path="$1"
    [[ -d "$path" ]] || die "input folder not found: $path"
    if [[ -z "$(git status --porcelain --untracked-files=all -- "$path")" ]]; then
        echo "$(git rev-parse "HEAD:$path") clean"
        return
    fi
    # Hash the working tree of that folder using a throwaway index.
    cp "$(git rev-parse --git-path index)" "$TMP_INDEX"
    GIT_INDEX_FILE="$TMP_INDEX" git add -A -- "$path"
    local root
    root="$(GIT_INDEX_FILE="$TMP_INDEX" git write-tree)"
    echo "$(git rev-parse "$root:$path") dirty"
}

# --- hash computation (memoised via H_<name> / D_<name> variables) -----------

var_key() { printf '%s' "${1//[^A-Za-z0-9]/_}"; }

# get_var <H|D> <image>: value of the memoised H_<key> / D_<key> variable.
get_var() { local v="$1_$(var_key "$2")"; printf '%s' "${!v-}"; }

image_exists() { local v="INPUTS_$(var_key "$1")"; [[ -n "${!v+x}" ]]; }

# compute_hash <image>; sets H_<key> and D_<key> (dirty flag).
compute_hash() {
    local name="$1" key
    key="$(var_key "$name")"
    [[ -z "$(get_var H "$name")" ]] || return 0
    image_exists "$name" || die "image '$name' is not in the manifest"

    local dirty=false material="image $name"$'\n'
    local path line tree state
    while IFS= read -r path; do
        line="$(tree_of "$path")"
        tree="${line% *}"; state="${line#* }"
        [[ "$state" == "dirty" ]] && dirty=true
        material+="input $path $tree"$'\n'
    done < <(printf '%s\n' $(get_var INPUTS "$name"))

    local base
    base="$(get_var BASE "$name")"
    if [[ -n "$base" ]]; then
        compute_hash "$base"
        material+="base $base $(get_var H "$base")"$'\n'
        [[ "$(get_var D "$base")" == "true" ]] && dirty=true
    fi

    if [[ "$(get_var EMBEDS "$name")" == "true" ]]; then
        local other
        while IFS= read -r other; do
            [[ "$other" == "$name" ]] && continue
            compute_hash "$other"
            material+="embed $other $(get_var H "$other")"$'\n'
            [[ "$(get_var D "$other")" == "true" ]] && dirty=true
        done < <(printf '%s\n' "${IMAGE_NAMES[@]}")
    fi

    local h
    h="$(printf '%s' "$material" | shasum -a 256 | cut -c1-12)"
    printf -v "H_$key" '%s' "$h"
    printf -v "D_$key" '%s' "$dirty"
}

tag_for() {
    compute_hash "$1"
    local h d
    h="$(get_var H "$1")"; d="$(get_var D "$1")"
    if [[ "$HASH_ONLY" == "true" ]]; then
        printf '%s' "$h"
    elif [[ "$d" == "true" ]]; then
        printf '%s-%s-dirty' "$BRANCH" "$h"
    else
        printf '%s-%s' "$BRANCH" "$h"
    fi
}

# --- output ------------------------------------------------------------------

if [[ -n "$ONLY_IMAGE" ]]; then
    tag_for "$ONLY_IMAGE"; echo
    exit 0
fi

REGISTRY="$(mf '.registry')"
out="{}"
while IFS= read -r name; do
    compute_hash "$name"   # in this shell, so H_/D_ are visible to get_var below
    tag="$(tag_for "$name")"
    if [[ "$FORMAT" == "text" ]]; then
        echo "$name $tag"
    else
        h="$(get_var H "$name")"; d="$(get_var D "$name")"
        out="$(jq --arg n "$name" --arg t "$tag" --arg r "$REGISTRY" --arg h "$h" \
            --arg b "$BRANCH" --argjson d "$d" \
            '. + {($n): {tag: $t, hash: $h, branch: $b, dirty: $d, ref: ($r + "/" + $n + ":" + $t)}}' <<<"$out")"
    fi
done < <(printf '%s\n' "${IMAGE_NAMES[@]}")

[[ "$FORMAT" == "text" ]] || echo "$out"
