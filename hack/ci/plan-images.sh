#!/usr/bin/env bash
# Decide what CI has to do for every image in hack/images.yaml, from the registry state.
#
# For each image the content hash H is looked up in the registry (see
# hack/resolve-images.sh). The result is one action per image:
#
#   reuse  an image with this content already exists for the current branch (or, on a
#          pull request, the PR target or main). Nothing to build.
#   copy   push to main / release-*: no <branch>-<H> tag yet, but the same content was
#          built on another branch (typically the PR). Copy that tag instead of rebuilding.
#          Not for ai-services: it embeds its siblings' tags, so it is rebuilt on the branch
#          and then refers to <branch>-<H> tags, which outlive the pull request's tags.
#   build  the content was never built. Build it, and push it when pushing is enabled.
#
# On pushes to main / release-*, the moving <branch> tag is also pointed at every image
# (built, copied or reused), so the :main fallback always matches the latest content. The
# "copy" list holds one entry per image for that: src is the content tag, dst is the
# <branch>-<H> tag to create first (only for images copied from another branch), and moving
# is the moving tag.
#
# Usage:
#   hack/ci/plan-images.sh --event push|pull_request [--push true|false] [--branch NAME]
#                          [--output FILE] [--github-output FILE]
#
#   --event          What triggered the run. "push" only looks for <branch>-<H> and may copy
#                    from another branch. Anything else uses the PR candidates.
#   --push           Whether this run may push to the registry (default true). False for
#                    pull requests from forks, which have no secrets.
#   --branch         Branch name (default: $IMAGE_BRANCH, $GITHUB_HEAD_REF, $GITHUB_REF_NAME).
#   --output         Write the plan JSON here (default: stdout).
#   --github-output  Also append matrices and flags to this file ($GITHUB_OUTPUT).
#
# Plan JSON: {"branch", "moving_tag", "base", "build", "final", "copy", "scan", "tools_manifest"}.
# "base" is service-base, "final" is the ai-services image (built last, it embeds the others),
# and "build" is everything else. Matrix entries have the fields
# name, working_directory, service, runner, arch. "scan" entries are {name, ref}: the images
# this run built, which the scanner pulls from the registry.

set -euo pipefail

HACK="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
EVENT=""
PUSH=true
BRANCH="${IMAGE_BRANCH:-${GITHUB_HEAD_REF:-${GITHUB_REF_NAME:-}}}"
OUTPUT=""
GH_OUTPUT=""

die() { echo "plan-images: $*" >&2; exit 2; }

while [[ $# -gt 0 ]]; do
    case "$1" in
        --event)         EVENT="${2:?}"; shift 2 ;;
        --push)          PUSH="${2:?}"; shift 2 ;;
        --branch)        BRANCH="${2:?}"; shift 2 ;;
        --output)        OUTPUT="${2:?}"; shift 2 ;;
        --github-output) GH_OUTPUT="${2:?}"; shift 2 ;;
        -h|--help)       sed -n '2,/^$/p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; exit 0 ;;
        *)               die "unknown option: $1" ;;
    esac
done

[[ -n "$EVENT" ]] || die "--event is required"
[[ "$PUSH" == true || "$PUSH" == false ]] || die "--push must be true or false"
[[ -n "$BRANCH" ]] || die "no branch: pass --branch or set GITHUB_REF_NAME"

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

args=(--fallback plan --quiet --output "$WORK/resolved.json")
if [[ "$EVENT" == push ]]; then
    args+=(--candidates "$BRANCH" --any-branch)
elif [[ -n "${IMAGE_CANDIDATES:-}" ]]; then
    args+=(--candidates "$IMAGE_CANDIDATES")
fi
IMAGE_BRANCH="$BRANCH" "$HACK/resolve-images.sh" "${args[@]}" || die "resolve-images.sh failed"

MANIFEST_JSON="$(yq e -o=json '.' "$HACK/images.yaml")"
REGISTRY="$(jq -r '.registry' <<<"$MANIFEST_JSON")"

# Moving branch tag that is kept up to date on pushes to main and release branches.
MOVING=""
if [[ "$EVENT" == push && "$PUSH" == true && ( "$BRANCH" == main || "$BRANCH" == release-* ) ]]; then
    MOVING="$(printf '%s' "$BRANCH" | tr '/' '-')"
fi

jq -n \
    --slurpfile m <(echo "$MANIFEST_JSON") \
    --slurpfile r "$WORK/resolved.json" \
    --arg event "$EVENT" --arg push "$PUSH" --arg branch "$BRANCH" --arg moving "$MOVING" --arg registry "$REGISTRY" '
  ($m[0].images) as $images | ($r[0].images) as $res |
  def wd: if (.value.context // .value.dir) != .value.dir then (.value.context) else .value.dir end;
  def svc: if (.value.context // .value.dir) != .value.dir then (.value.dir | split("/") | last) else "" end;
  def entries:
    . as $e
    | (($e.value.platforms // [{arch: "ppc64le", runner: "ubuntu-24.04-ppc64le-p10"}]) | .[])
    | {name: $e.key, working_directory: ($e | wd), service: ($e | svc), runner: .runner, arch: .arch};

  [ $images | to_entries[]
    | {key, value, res: $res[.key]}
    | . + {action:
        (if .res.source == "missing" then "build"
         elif .res.source == "any-branch" and $event == "push" then
           (if .value.embeds then "build" else "copy" end)
         else "reuse" end)} ] as $plan
  | {
      branch: $branch,
      moving_tag: $moving,
      push: ($push == "true"),
      base:  [ $plan[] | select(.key == "service-base" and .action == "build") | entries ],
      final: [ $plan[] | select(.key == "ai-services"  and .action == "build") | entries ],
      build: [ $plan[] | select(.action == "build" and .key != "service-base" and .key != "ai-services") | entries ],
      copy:  [ $plan[]
               | select($moving != "")
               | {name: .key,
                  src: (if .action == "build" then ($registry + "/" + .key + ":" + $moving + "-" + .res.hash) else .res.ref end),
                  dst: (if .action == "copy" then ($registry + "/" + .key + ":" + $moving + "-" + .res.hash) else "" end),
                  moving: ($registry + "/" + .key + ":" + $moving)} ],
      scan:  [ $plan[] | select(.action == "build")
               | {name: .key, ref: .res.ref} ],
      tools_manifest: ([ $plan[] | select(.key == "tools" and .action == "build") ] | length > 0)
    }' >"$WORK/plan.json"

if [[ -n "$OUTPUT" ]]; then cp "$WORK/plan.json" "$OUTPUT"; else cat "$WORK/plan.json"; fi

if [[ -n "$GH_OUTPUT" ]]; then
    {
        for k in base build final copy scan; do
            echo "$k=$(jq -c --arg k "$k" '.[$k]' "$WORK/plan.json")"
            echo "has_$k=$(jq -r --arg k "$k" '.[$k] | length > 0' "$WORK/plan.json")"
        done
        echo "tools_manifest=$(jq -r '.tools_manifest' "$WORK/plan.json")"
        echo "moving_tag=$(jq -r '.moving_tag' "$WORK/plan.json")"
        echo "branch=$BRANCH"
        echo "push=$(jq -r '.push' "$WORK/plan.json")"
    } >>"$GH_OUTPUT"
fi

echo "plan-images: branch=$BRANCH event=$EVENT push=$PUSH" \
     "build=$(jq '[.base[],.build[],.final[]] | map(.name) | unique | length' "$WORK/plan.json")" \
     "copy=$(jq '[.copy[] | select(.dst != "")] | length' "$WORK/plan.json")" >&2
