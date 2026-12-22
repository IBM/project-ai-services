#!/usr/bin/env bash
# Apply the tag changes of a plan from hack/ci/plan-images.sh once the images are built.
#
# Two phases over the plan's "copy" list:
#   copy    for entries with dst set: create <branch>-<H> from src (the same content built on
#           another branch, typically the pull request that was just merged), unless it exists.
#           Run it before building ai-services, which looks its siblings up as <branch>-<H>.
#   moving  point the moving tag (main, release-N) at src, unless it has the same digest
#           already. Run it last, once every image of the run, ai-services included, is pushed.
#
# Tags are copied with `skopeo copy --all`, so the digests are identical: no layers are
# rebuilt or re-pushed, only a manifest is written.
#
# Usage: hack/ci/retag-images.sh --plan FILE --phase copy|moving [--dry-run]
#
# Environment: SKOPEO (default skopeo), REGISTRY_USER / REGISTRY_PASSWORD (write access).

set -euo pipefail

PLAN=""
PHASE=""
DRY_RUN=false
SKOPEO="${SKOPEO:-skopeo}"

die() { echo "retag-images: $*" >&2; exit 2; }

while [[ $# -gt 0 ]]; do
    case "$1" in
        --plan)    PLAN="${2:?--plan needs a value}"; shift 2 ;;
        --phase)   PHASE="${2:?--phase needs a value}"; shift 2 ;;
        --dry-run) DRY_RUN=true; shift ;;
        -h|--help) sed -n '2,/^$/p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; exit 0 ;;
        *)         die "unknown option: $1" ;;
    esac
done
[[ -f "$PLAN" ]] || die "--plan FILE is required and must exist"
[[ "$PHASE" == copy || "$PHASE" == moving ]] || die "--phase must be copy or moving"
command -v jq >/dev/null || die "missing required tool: jq"
command -v "$SKOPEO" >/dev/null || die "missing required tool: $SKOPEO"

creds=()
[[ -z "${REGISTRY_USER:-}" || -z "${REGISTRY_PASSWORD:-}" ]] || creds=(--creds "$REGISTRY_USER:$REGISTRY_PASSWORD")
copy_creds=()
[[ ${#creds[@]} -eq 0 ]] || copy_creds=(--src-creds "$REGISTRY_USER:$REGISTRY_PASSWORD" --dest-creds "$REGISTRY_USER:$REGISTRY_PASSWORD")

# digest_of <ref>: manifest digest, or empty when the tag does not exist.
digest_of() {
    { "$SKOPEO" inspect --raw --no-tags "${creds[@]+"${creds[@]}"}" "docker://$1" 2>/dev/null || true; } | shasum -a 256 | cut -d' ' -f1
}
exists() { "$SKOPEO" inspect --raw --no-tags "${creds[@]+"${creds[@]}"}" "docker://$1" >/dev/null 2>&1; }

copy_tag() { # copy_tag <src> <dst>
    echo "retag-images: $1 -> $2"
    [[ "$DRY_RUN" == true ]] || "$SKOPEO" copy --all "${copy_creds[@]+"${copy_creds[@]}"}" "docker://$1" "docker://$2"
}

failures=0
while IFS='|' read -r name src dst moving; do
    [[ -n "$moving" ]] || continue
    # Nothing to do before the build for images that are not copied from another branch.
    [[ "$PHASE" == moving || -n "$dst" ]] || continue
    if ! exists "$src"; then
        echo "retag-images: ERROR $name: source $src does not exist" >&2
        failures=$((failures + 1)); continue
    fi
    if [[ "$PHASE" == copy ]]; then
        if [[ -n "$dst" ]] && ! exists "$dst"; then
            copy_tag "$src" "$dst" || failures=$((failures + 1))
        fi
        continue
    fi
    if [[ "$(digest_of "$moving")" == "$(digest_of "$src")" ]]; then
        echo "retag-images: $name: $moving is up to date"
        continue
    fi
    copy_tag "$src" "$moving" || failures=$((failures + 1))
done < <(jq -r '.copy[] | [.name, .src, .dst, .moving] | join("|")' "$PLAN")

[[ $failures -eq 0 ]] || die "$failures tag operation(s) failed"
