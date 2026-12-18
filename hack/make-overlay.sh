#!/usr/bin/env bash
# Generate a Go build overlay that replaces the image references embedded in the
# ai-services assets with the references resolved by hack/resolve-images.sh.
#
# The source tree is never modified. For every values.yaml under the assets
# directory that references an image built from this repo, a rewritten copy is
# written below <out>/files and recorded in <out>/overlay.json, which is passed to
# `go build -overlay`. The reference of the tools image is written to
# <out>/tool-image, for `-ldflags -X ...vars.ToolImage=`.
#
# Paths in overlay.json are relative to the current directory, so run this and
# `go build` from the same directory (the ai-services module root).
#
# Usage:
#   hack/make-overlay.sh --resolved FILE [--assets DIR] [--out DIR]
#
#   --resolved FILE  JSON written by hack/resolve-images.sh
#   --assets DIR     Directory holding the embedded assets (default: assets)
#   --out DIR        Output directory (default: bin/.overlay)

set -euo pipefail

ASSETS=assets
OUT=bin/.overlay
RESOLVED=""

die() { echo "make-overlay: $*" >&2; exit 1; }

while [[ $# -gt 0 ]]; do
    case "$1" in
        --resolved) RESOLVED="${2:?--resolved needs a value}"; shift 2 ;;
        --assets)   ASSETS="${2:?--assets needs a value}"; shift 2 ;;
        --out)      OUT="${2:?--out needs a value}"; shift 2 ;;
        -h|--help)  sed -n '2,/^$/p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; exit 0 ;;
        *)          die "unknown option: $1" ;;
    esac
done

[[ -n "$RESOLVED" && -f "$RESOLVED" ]] || die "--resolved FILE is required and must exist"
[[ -d "$ASSETS" ]] || die "assets directory not found: $ASSETS"
for tool in jq sed grep; do command -v "$tool" >/dev/null || die "missing required tool: $tool"; done

REGISTRY="$(jq -r '.registry' "$RESOLVED")"
[[ -n "$REGISTRY" && "$REGISTRY" != null ]] || die "$RESOLVED has no registry"
REGISTRY_RE="${REGISTRY//./\\.}"

# Only remove what this script generates: --resolved may live inside --out.
rm -rf "$OUT/files" "$OUT/overlay.json" "$OUT/tool-image" "$OUT/rewrite.sed"
mkdir -p "$OUT/files"

# sed script: one expression per resolved image. The reference may be untagged or
# tagged; the character after the name must end the reference, so that "ai-services"
# does not match "ai-services-mcp".
SED_SCRIPT="$OUT/rewrite.sed"
: >"$SED_SCRIPT"
while IFS=$'\t' read -r name ref; do
    printf 's#(image:[[:space:]]*"?)%s/%s(:[^"[:space:]]*)?("|[[:space:]]|$)#\\1%s\\3#\n' \
        "$REGISTRY_RE" "$name" "$ref" >>"$SED_SCRIPT"
done < <(jq -r '.images | to_entries[] | [.key, .value.ref] | @tsv' "$RESOLVED")

overlay="{}"
count=0
while IFS= read -r file; do
    rel="${file#"$ASSETS"/}"
    dest="$OUT/files/$rel"
    mkdir -p "$(dirname "$dest")"
    sed -E -f "$SED_SCRIPT" "$file" >"$dest"
    if cmp -s "$file" "$dest"; then rm -f "$dest"; continue; fi
    overlay="$(jq --arg k "$file" --arg v "$dest" '.Replace[$k] = $v' <<<"$overlay")"
    count=$((count + 1))
done < <(grep -rlE "image:[[:space:]]*\"?${REGISTRY_RE}/" "$ASSETS" --include=values.yaml | sort)

# An owned image that is still referenced after the rewrite means the resolver did not
# return it (a subset was requested, or the image is missing from hack/images.yaml).
unresolved="$(
    for f in $(jq -r '.Replace | keys[]' <<<"$overlay"); do
        grep -nE "image:[[:space:]]*\"?${REGISTRY_RE}/" "$OUT/files/${f#"$ASSETS"/}" || true
    done | grep -vE "${REGISTRY_RE}/opensearch" \
         | grep -vE "${REGISTRY_RE}/[a-z0-9-]+:([a-z0-9._-]*-[0-9a-f]{12}|main)(\"|\$)" || true
)"
[[ -z "$unresolved" ]] || die "references not rewritten:
$unresolved"

echo "$overlay" | jq '{Replace: .Replace}' >"$OUT/overlay.json"
jq -r '.images.tools.ref // empty' "$RESOLVED" >"$OUT/tool-image"
rm -f "$SED_SCRIPT"

echo "make-overlay: rewrote image references in $count file(s) -> $OUT/overlay.json" >&2
