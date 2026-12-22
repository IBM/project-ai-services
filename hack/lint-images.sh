#!/usr/bin/env bash
# Lint the image manifest and report hand-maintained image tags.
#
# Errors (always fail):
#   - manifest image whose dir, inputs or Containerfile do not exist
#   - manifest image whose Makefile IMAGE= does not match the manifest key
#   - image under the manifest registry referenced from ai-services/assets that is
#     neither in the manifest nor listed under `external`
#
# Findings (warnings now, errors with --strict once the cutover has happened):
#   - Makefile with a literal TAG
#   - assets values.yaml image of an owned image that carries a tag
#   - Containerfile with a hardcoded FROM <registry>/...
#
# Usage: hack/lint-images.sh [--strict]

set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(git -C "$SCRIPT_DIR" rev-parse --show-toplevel)"
MANIFEST="$SCRIPT_DIR/images.yaml"
STRICT=false
[[ "${1:-}" == "--strict" ]] && STRICT=true

for tool in git jq yq grep; do
    command -v "$tool" >/dev/null || { echo "lint-images: missing required tool: $tool" >&2; exit 2; }
done

cd "$REPO_ROOT"
M="$(yq e -o=json '.' "$MANIFEST")"
REGISTRY="$(jq -r '.registry' <<<"$M")"

errors=0
warnings=0
err()  { echo "ERROR: $*"; errors=$((errors + 1)); }
warn() { echo "WARN:  $*"; warnings=$((warnings + 1)); }

# --- manifest sanity ---------------------------------------------------------

while IFS=$'\t' read -r name dir context cfile inputs; do
    [[ -d "$dir" ]] || { err "[$name] dir '$dir' does not exist"; continue; }
    for p in $inputs; do
        [[ -d "$p" ]] || err "[$name] input '$p' does not exist"
    done
    [[ -f "$context/$cfile" ]] || err "[$name] Containerfile '$context/$cfile' does not exist"

    mk="$dir/Makefile"
    if [[ -f "$mk" ]]; then
        mk_image="$(sed -nE 's/^IMAGE[[:space:]]*\??=[[:space:]]*([^[:space:]#]+).*/\1/p' "$mk" | head -1)"
        [[ "$mk_image" == "$name" ]] || err "[$name] $mk has IMAGE=$mk_image, manifest key is $name"
        if grep -qE '^TAG[[:space:]]*\??=[[:space:]]*[A-Za-z0-9]' "$mk"; then
            warn "[$name] $mk defines a literal TAG"
        fi
    else
        err "[$name] $mk does not exist"
    fi
done < <(jq -r '.images | to_entries[] |
    [.key, .value.dir, (.value.context // .value.dir), (.value.containerfile // "Containerfile"),
     ((.value.inputs // [.value.dir]) | join(" "))] | @tsv' <<<"$M")

# base images must exist in the manifest
while IFS=$'\t' read -r name base; do
    [[ "$(jq -r --arg b "$base" '.images | has($b)' <<<"$M")" == "true" ]] \
        || err "[$name] base image '$base' is not in the manifest"
done < <(jq -r '.images | to_entries[] | select(.value.base) | [.key, .value.base] | @tsv' <<<"$M")

# --- assets references -------------------------------------------------------

known="$(jq -r '(.images | keys[]), (.external // [])[]' <<<"$M")"
owned="$(jq -r '.images | keys[]' <<<"$M")"

while IFS=: read -r file lineno rest; do
    ref="$(sed -E 's/.*image:[[:space:]]*"?([^"[:space:]]+)"?.*/\1/' <<<"$rest")"
    path="${ref#"$REGISTRY"/}"
    img="${path%%:*}"
    tag=""
    [[ "$path" == *:* ]] && tag="${path#*:}"

    if ! grep -qxF "$img" <<<"$known"; then
        err "$file:$lineno references '$img', which is not in hack/images.yaml"
        continue
    fi
    if grep -qxF "$img" <<<"$owned" && [[ -n "$tag" ]]; then
        warn "$file:$lineno owned image '$img' has a literal tag '$tag'"
    fi
done < <(grep -rnE "image:[[:space:]]*\"?${REGISTRY//./\\.}/" ai-services/assets --include=values.yaml)

# --- Containerfiles ----------------------------------------------------------

while IFS=: read -r file lineno rest; do
    warn "$file:$lineno hardcoded base image: ${rest}"
done < <(grep -rnE "^FROM[[:space:]]+${REGISTRY//./\\.}/" services ui images mcp ai-services --include=Containerfile 2>/dev/null)

# --- summary -----------------------------------------------------------------

echo
echo "lint-images: $errors error(s), $warnings warning(s)"
if (( errors > 0 )); then exit 1; fi
if [[ "$STRICT" == "true" && $warnings -gt 0 ]]; then
    echo "lint-images: --strict, warnings are failures"
    exit 1
fi
exit 0
