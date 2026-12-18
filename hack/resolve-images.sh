#!/usr/bin/env bash
# Resolve the registry reference to use for each image in hack/images.yaml.
#
# For every image the content hash H comes from hack/image-tags.sh. The image is
# then looked up in the registry as <registry>/<name>:<candidate>-<H> for each
# candidate branch, in order. The first tag that exists wins. Because H depends
# only on content, any branch's image with the same H is equivalent.
#
# Usage:
#   hack/resolve-images.sh [options]
#
# Options:
#   --image NAME        Resolve only this image (repeatable). Default: all.
#   --candidates LIST   Comma separated branch prefixes, tried in order.
#                       Default: $IMAGE_BRANCH or the current branch, then
#                       $GITHUB_BASE_REF, then main.
#   --any-branch        If no candidate matches, accept the tag of any branch
#                       that ends in -<H> (prefers main-, then release-).
#   --fallback MODE     What to do for an image that cannot be resolved:
#                         none  fail (default)
#                         main  use the moving <registry>/<name>:main tag
#                         plan  use the tag <first candidate>-<H> that does not exist
#                               yet (source "missing"), for CI to build and push
#   --allow-missing NAME  Look NAME up like any image, but when it is not found use
#                       the tag <first candidate>-<H> instead of failing. For the
#                       image that is being built right now and is therefore not
#                       pushed yet (repeatable).
#   --output FILE       Write the resolved JSON here (default: stdout).
#   --print-ref         Print only the resolved ref (needs exactly one --image).
#   --check             Like --print-ref, but exit 3 (and print nothing) when the
#                       image is not found, instead of failing or falling back.
#   --quiet             No progress table on stderr.
#
# Environment:
#   SKOPEO              skopeo binary (default: skopeo)
#   REGISTRY_USER / REGISTRY_PASSWORD   optional registry credentials
#
# Exit codes: 0 ok, 1 unresolved images, 2 registry or usage error, 3 --check miss.
#
# "Not found" is only a registry answer of manifest/name unknown. Any other
# registry error (auth, network, rate limit) aborts with exit 2, so an outage is
# never mistaken for a missing image.

set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SKOPEO="${SKOPEO:-skopeo}"

IMAGES=()
ALLOW_MISSING=()
CANDIDATES=""
ANY_BRANCH=false
FALLBACK=none
OUTPUT=""
MODE=json
QUIET=false

die() { echo "resolve-images: $*" >&2; exit 2; }

while [[ $# -gt 0 ]]; do
    case "$1" in
        --image)      IMAGES+=("${2:?--image needs a value}"); shift 2 ;;
        --candidates) CANDIDATES="${2:?--candidates needs a value}"; shift 2 ;;
        --any-branch) ANY_BRANCH=true; shift ;;
        --fallback)   FALLBACK="${2:?--fallback needs a value}"; shift 2 ;;
        --allow-missing) ALLOW_MISSING+=("${2:?--allow-missing needs a value}"); shift 2 ;;
        --output)     OUTPUT="${2:?--output needs a value}"; shift 2 ;;
        --print-ref)  MODE=ref; shift ;;
        --check)      MODE=check; shift ;;
        --quiet)      QUIET=true; shift ;;
        -h|--help)    sed -n '2,/^$/p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; exit 0 ;;
        *)            die "unknown option: $1" ;;
    esac
done

case "$FALLBACK" in none|main|plan) ;; *) die "--fallback must be none, main or plan" ;; esac
if [[ "$MODE" != json && ${#IMAGES[@]} -ne 1 ]]; then
    die "--print-ref and --check need exactly one --image"
fi
for tool in jq yq "$SKOPEO"; do
    command -v "$tool" >/dev/null || die "missing required tool: $tool"
done

# --- candidates and content hashes -------------------------------------------

sanitize() { printf '%s' "$1" | tr '[:upper:]' '[:lower:]' | sed -E 's#[^a-z0-9_.-]+#-#g; s#^[.-]+##; s#[.-]+$##'; }

if [[ -z "$CANDIDATES" ]]; then
    cur="${IMAGE_BRANCH:-${GITHUB_HEAD_REF:-${GITHUB_REF_NAME:-$(git -C "$SCRIPT_DIR" branch --show-current 2>/dev/null || true)}}}"
    CANDIDATES="$cur"
    [[ -z "${GITHUB_BASE_REF:-}" ]] || CANDIDATES="$CANDIDATES,$GITHUB_BASE_REF"
    CANDIDATES="$CANDIDATES,main"
fi
CAND=()
while IFS= read -r c; do
    c="$(sanitize "$c")"; c="${c:0:40}"; c="$(printf '%s' "$c" | sed -E 's#[.-]+$##')"
    [[ -n "$c" ]] || continue
    [[ " ${CAND[*]-} " == *" $c "* ]] || CAND+=("$c")
done < <(tr ',' '\n' <<<"$CANDIDATES")
[[ ${#CAND[@]} -gt 0 ]] || die "no usable candidate branch"

TAGS_JSON="$("$SCRIPT_DIR/image-tags.sh" --branch "${CAND[0]}")" || die "image-tags.sh failed"
REGISTRY="$(yq e '.registry' "$SCRIPT_DIR/images.yaml")"

if [[ ${#IMAGES[@]} -eq 0 ]]; then
    while IFS= read -r n; do IMAGES+=("$n"); done < <(jq -r 'keys[]' <<<"$TAGS_JSON")
fi

# --- registry access ---------------------------------------------------------

creds=()
[[ -z "${REGISTRY_USER:-}" || -z "${REGISTRY_PASSWORD:-}" ]] || creds=(--creds "$REGISTRY_USER:$REGISTRY_PASSWORD")

# registry_call <skopeo args...>: prints stdout; returns 0 ok, 3 not found, 2 other error.
registry_call() {
    local out err rc
    err="$(mktemp)"
    out="$("$SKOPEO" "$@" "${creds[@]+"${creds[@]}"}" --retry-times 3 2>"$err")"; rc=$?
    if [[ $rc -eq 0 ]]; then
        rm -f "$err"; printf '%s' "$out"; return 0
    fi
    if grep -qiE 'manifest unknown|name unknown|not found|404' "$err"; then
        rm -f "$err"; return 3
    fi
    echo "resolve-images: registry error: $(tr '\n' ' ' <"$err")" >&2
    rm -f "$err"; return 2
}

ref_exists() { registry_call inspect --raw --no-tags "docker://$1" >/dev/null; }

# any_branch_tag <name> <H>: tag of any branch ending in -<H>, preferring main-, release-.
any_branch_tag() {
    local out rc
    out="$(registry_call list-tags "docker://$REGISTRY/$1")"; rc=$?
    [[ $rc -eq 0 ]] || return $rc
    jq -r --arg h "-$2" '[.Tags[] | select(endswith($h))] |
        sort_by(if startswith("main-") then 0 elif startswith("release-") then 1 else 2 end, .) | .[0] // empty' <<<"$out"
}

# --- resolution (one background job per image) -------------------------------

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

resolve_one() {
    local name="$1" h dirty tag="" source="" rc
    h="$(jq -r --arg n "$name" '.[$n].hash // empty' <<<"$TAGS_JSON")"
    dirty="$(jq -r --arg n "$name" '.[$n].dirty // empty' <<<"$TAGS_JSON")"
    [[ -n "$h" ]] || { echo "unknown image: $name" >"$WORK/$name.err"; echo 2 >"$WORK/$name.rc"; return; }

    if [[ "$dirty" == "true" ]]; then
        source=dirty
    else
        local c
        for c in "${CAND[@]}"; do
            ref_exists "$REGISTRY/$name:$c-$h"; rc=$?
            if [[ $rc -eq 0 ]]; then tag="$c-$h"; source="$c"; break; fi
            [[ $rc -eq 3 ]] || { echo "$rc" >"$WORK/$name.rc"; return; }
        done
        if [[ -z "$tag" && "$ANY_BRANCH" == true ]]; then
            tag="$(any_branch_tag "$name" "$h")"; rc=$?
            [[ $rc -eq 0 || $rc -eq 3 ]] || { echo "$rc" >"$WORK/$name.rc"; return; }
            [[ -z "$tag" ]] || source=any-branch
        fi
    fi

    if [[ -z "$tag" && " ${ALLOW_MISSING[*]-} " == *" $name "* ]]; then
        tag="${CAND[0]}-$h"; source=planned
    fi

    if [[ -z "$tag" ]]; then
        printf '%s' "${source:-missing}" >"$WORK/$name.miss"
        echo 3 >"$WORK/$name.rc"; return
    fi
    jq -n --arg n "$name" --arg t "$tag" --arg r "$REGISTRY/$name:$tag" --arg s "$source" --arg h "$h" \
        '{($n): {tag: $t, ref: $r, source: $s, hash: $h}}' >"$WORK/$name.json"
    echo 0 >"$WORK/$name.rc"
}

for n in "${IMAGES[@]}"; do resolve_one "$n" & done
wait

# --- collect -----------------------------------------------------------------

resolved="{}"; missing=()
for n in "${IMAGES[@]}"; do
    rc="$(cat "$WORK/$n.rc" 2>/dev/null || echo 2)"
    case "$rc" in
        0) resolved="$(jq -s '.[0] * .[1]' <(echo "$resolved") "$WORK/$n.json")" ;;
        3) if [[ "$MODE" == check ]]; then exit 3; fi
           if [[ "$FALLBACK" == plan ]]; then
               ph="$(jq -r --arg n "$n" '.[$n].hash' <<<"$TAGS_JSON")"
               resolved="$(jq --arg n "$n" --arg t "${CAND[0]}-$ph" --arg r "$REGISTRY/$n:${CAND[0]}-$ph" --arg h "$ph" \
                   '. + {($n): {tag: $t, ref: $r, source: "missing", hash: $h}}' <<<"$resolved")"
           elif [[ "$FALLBACK" == main ]]; then
               resolved="$(jq --arg n "$n" --arg r "$REGISTRY/$n:main" --arg s "fallback ($(cat "$WORK/$n.miss"))" \
                   '. + {($n): {tag: "main", ref: $r, source: $s}}' <<<"$resolved")"
           else
               missing+=("$n ($(cat "$WORK/$n.miss"))")
           fi ;;
        *) [[ ! -f "$WORK/$n.err" ]] || cat "$WORK/$n.err" >&2
           die "registry lookup failed for $n" ;;
    esac
done

if [[ "$QUIET" != true && "$MODE" == json ]]; then
    jq -r 'to_entries[] | "  \(.key)\t\(.value.ref)\t[\(.value.source)]"' <<<"$resolved" | column -t -s $'\t' >&2
fi

if [[ ${#missing[@]} -gt 0 ]]; then
    echo "resolve-images: no image found in $REGISTRY (candidates: ${CAND[*]}) for:" >&2
    printf '  %s\n' "${missing[@]}" >&2
    echo "Push the branch so CI builds them, or use IMAGE_FALLBACK=main for a local build." >&2
    exit 1
fi

case "$MODE" in
    ref|check) jq -r --arg n "${IMAGES[0]}" '.[$n].ref' <<<"$resolved" ;;
    json)
        out="$(jq --arg r "$REGISTRY" '{registry: $r, images: .}' <<<"$resolved")"
        if [[ -n "$OUTPUT" ]]; then mkdir -p "$(dirname "$OUTPUT")"; echo "$out" >"$OUTPUT"; else echo "$out"; fi ;;
esac
