#!/usr/bin/env bash
# Promote the images of a release from the CI registry to the production registry.
#
# Every owned image of hack/images.yaml is looked up by content (hack/resolve-images.sh, release
# branch first, then main), so the images promoted are exactly the ones the release binaries
# embed. Each one is copied with hack/promote-images.sh (which also copies its signature) under
# its content tag, <branch>-<hash>, then given a human-readable <version> alias on the same
# digest. Deployments use the content tag. The alias is for people.
#
# Promotion is idempotent: a tag that already points at the same digest is skipped, and a tag
# that points at a different digest is an error.
#
# Usage:
#   hack/promote-release.sh --version v0.5.0 [--dest-registry icr.io/ai-services]
#                           [--exclude NAME]... [--dry-run]
#
# Environment: REGISTRY_USER (default iamapikey) and REGISTRY_PASSWORD (required unless
# --dry-run), SKOPEO (default skopeo), PROMOTE_IMAGES (default hack/promote-images.sh).

set -euo pipefail

HACK="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SKOPEO="${SKOPEO:-skopeo}"
PROMOTE_IMAGES="${PROMOTE_IMAGES:-$HACK/promote-images.sh}"
USER_NAME="${REGISTRY_USER:-iamapikey}"
VERSION=""
DEST_REGISTRY="icr.io/ai-services"
EXCLUDE=()
DRY_RUN=false

die() { echo "promote-release: $*" >&2; exit 2; }

while [[ $# -gt 0 ]]; do
    case "$1" in
        --version)       VERSION="${2:?--version needs a value}"; shift 2 ;;
        --dest-registry) DEST_REGISTRY="${2:?--dest-registry needs a value}"; shift 2 ;;
        --exclude)       EXCLUDE+=("${2:?--exclude needs a value}"); shift 2 ;;
        --dry-run)       DRY_RUN=true; shift ;;
        -h|--help)       sed -n '2,/^$/p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; exit 0 ;;
        *)               die "unknown option: $1" ;;
    esac
done
[[ -n "$VERSION" ]] || die "--version is required"
BRANCH="$("$HACK/ci/release-branch.sh" "$VERSION")"
[[ "$DRY_RUN" == true || -n "${REGISTRY_PASSWORD:-}" ]] || die "REGISTRY_PASSWORD is required"
for tool in jq "$SKOPEO"; do command -v "$tool" >/dev/null || die "missing required tool: $tool"; done

creds=()
[[ -z "${REGISTRY_PASSWORD:-}" ]] || creds=(--creds "$USER_NAME:$REGISTRY_PASSWORD")

# Resolve every image. A missing one is an error: a release must not ship a partial set.
RESOLVED="$(mktemp)"
trap 'rm -f "$RESOLVED"' EXIT
IMAGE_BRANCH="$BRANCH" "$HACK/resolve-images.sh" --candidates "$BRANCH,main" --quiet --output "$RESOLVED" \
    || die "not every image of $VERSION is in the registry yet. Run the images workflow on $BRANCH first."

digest_of() { # digest_of <ref>: sha256 of the raw manifest, empty when the tag does not exist
    local out
    out="$("$SKOPEO" inspect --raw --no-tags "${creds[@]+"${creds[@]}"}" "docker://$1" 2>/dev/null)" || return 0
    printf '%s' "$out" | shasum -a 256 | cut -d' ' -f1
}

failures=0
while IFS='|' read -r name src_ref tag; do
    skip=false
    for e in "${EXCLUDE[@]+"${EXCLUDE[@]}"}"; do [[ "$e" != "$name" ]] || skip=true; done
    [[ "$skip" == false ]] || { echo "promote-release: $name: excluded"; continue; }

    dest="$DEST_REGISTRY/$name:$tag"
    alias_ref="$DEST_REGISTRY/$name:$VERSION"
    src_digest="$(digest_of "$src_ref")"
    [[ -n "$src_digest" ]] || { echo "promote-release: ERROR $name: $src_ref does not exist" >&2; failures=$((failures + 1)); continue; }

    dest_digest="$(digest_of "$dest")"
    if [[ -z "$dest_digest" ]]; then
        echo "promote-release: $name: $src_ref -> $dest"
        if [[ "$DRY_RUN" == false ]]; then
            "$PROMOTE_IMAGES" -s "$src_ref" -d "$dest" -u "$USER_NAME" -p "$REGISTRY_PASSWORD" --on-conflict fail \
                || { failures=$((failures + 1)); continue; }
        fi
    elif [[ "$dest_digest" == "$src_digest" ]]; then
        echo "promote-release: $name: $dest is already promoted"
    else
        echo "promote-release: ERROR $name: $dest exists with a different digest, refusing to overwrite" >&2
        failures=$((failures + 1)); continue
    fi

    alias_digest="$(digest_of "$alias_ref")"
    if [[ "$alias_digest" == "$src_digest" ]]; then
        echo "promote-release: $name: $alias_ref is up to date"
    elif [[ -n "$alias_digest" ]]; then
        echo "promote-release: ERROR $name: $alias_ref exists with a different digest, refusing to overwrite" >&2
        failures=$((failures + 1))
    else
        echo "promote-release: $name: $dest -> $alias_ref"
        if [[ "$DRY_RUN" == false ]]; then
            "$SKOPEO" copy --all --src-creds "$USER_NAME:$REGISTRY_PASSWORD" --dest-creds "$USER_NAME:$REGISTRY_PASSWORD" \
                "docker://$dest" "docker://$alias_ref" || failures=$((failures + 1))
        fi
    fi
done < <(jq -r '.images | to_entries[] | [.key, .value.ref, .value.tag] | join("|")' "$RESOLVED")

[[ $failures -eq 0 ]] || die "$failures image(s) failed to promote"
echo "promote-release: $VERSION promoted to $DEST_REGISTRY (content tags from $BRANCH, alias $VERSION)"
