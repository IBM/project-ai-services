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
#   --offline        Do not read the registry, select images by changed files (see above).
#   --base-ref       With --offline: the commit the change is compared with (BASE...HEAD).
#   --changed-files  With --offline: file with the changed paths, instead of --base-ref.
#   --output         Write the plan JSON here (default: stdout).
#   --github-output  Also append matrices and flags to this file ($GITHUB_OUTPUT).
#
# Offline mode (--offline), for runs that cannot read the registry (pull requests from forks):
#   There is nothing to compare with, so the images to build are the ones whose input folders
#   (hack/images.yaml) have files in the change, plus the images built on a changed base image
#   (a service-base change builds every service). They are built and scanned but never pushed,
#   once, on the first platform of the image. The scan runs in the build job (scan: true), so the
#   image never travels through artifact storage. Only an image that others are built on
#   (service-base) is handed over as an artifact, to the images built on it (which select it too).
#   Use --base-ref (the PR base commit) or --changed-files FILE (one path per line) to say what
#   changed.
#
# Plan JSON: {"branch", "moving_tag", "base", "build", "final", "copy", "scan", "tools_manifest"}.
# "base" is service-base, "final" is the ai-services image (built last, it embeds the others),
# and "build" is everything else. Matrix entries have the fields
# name, working_directory, service, runner, arch, base (the image it is built on, or ""),
# artifact (name of the artifact that carries an unpushed image to the images built on it, or ""),
# scan (the build job scans the image: offline only).
# "scan" entries are {name, ref}: the images to scan from the registry (empty offline).

set -euo pipefail

HACK="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
EVENT=""
PUSH=true
BRANCH="${IMAGE_BRANCH:-${GITHUB_HEAD_REF:-${GITHUB_REF_NAME:-}}}"
OUTPUT=""
GH_OUTPUT=""
OFFLINE=false
BASE_REF=""
CHANGED_FILES=""

die() { echo "plan-images: $*" >&2; exit 2; }

while [[ $# -gt 0 ]]; do
    case "$1" in
        --event)         EVENT="${2:?}"; shift 2 ;;
        --push)          PUSH="${2:?}"; shift 2 ;;
        --branch)        BRANCH="${2:?}"; shift 2 ;;
        --offline)       OFFLINE=true; shift ;;
        --base-ref)      BASE_REF="${2:?}"; shift 2 ;;
        --changed-files) CHANGED_FILES="${2:?}"; shift 2 ;;
        --output)        OUTPUT="${2:?}"; shift 2 ;;
        --github-output) GH_OUTPUT="${2:?}"; shift 2 ;;
        -h|--help)       sed -n '2,/^$/p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; exit 0 ;;
        *)               die "unknown option: $1" ;;
    esac
done

[[ -n "$EVENT" ]] || die "--event is required"
[[ "$PUSH" == true || "$PUSH" == false ]] || die "--push must be true or false"
[[ "$OFFLINE" == false ]] || PUSH=false
[[ -n "$BRANCH" ]] || die "no branch: pass --branch or set GITHUB_REF_NAME"

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

if [[ "$OFFLINE" == true ]]; then
    if [[ -n "$CHANGED_FILES" ]]; then
        changed="$(cat "$CHANGED_FILES")"
    else
        [[ -n "$BASE_REF" ]] || die "--offline needs --base-ref or --changed-files"
        changed="$(git -C "$HACK" diff --name-only "$BASE_REF...HEAD")" || die "cannot diff against $BASE_REF (is the history fetched?)"
    fi
    MANIFEST_JSON="$(yq e -o=json '.' "$HACK/images.yaml")"
    jq -n --argjson m "$MANIFEST_JSON" --arg changed "$changed" --arg branch "$BRANCH" '
      ($changed | split("\n") | map(select(. != ""))) as $files
      | def own: [ (.inputs // [.dir])[] as $i | $files[] | select(. == $i or startswith($i + "/")) ] | length > 0;
        def wd: if (.value.context // .value.dir) != .value.dir then (.value.context) else .value.dir end;
        def svc: if (.value.context // .value.dir) != .value.dir then (.value.dir | split("/") | last) else "" end;
        ($m.images | to_entries | map({key, value, own: (.value | own)})) as $all
      | ([ $all[] | select(.own) | .key ]) as $own
      # A changed base image selects the images built on it (the base is one level deep).
      | [ $all[] | select(.own or ((.value.base // "") as $b | $b != "" and ($own | index($b) != null))) ] as $sel1
      # Images built on a base need that base, and the registry that would hold it cannot be read:
      # build it too, and hand it over as an artifact.
      | ([ $sel1[] | .value.base // empty ] | unique) as $needed
      | [ $all[] | select(.key as $k | ($sel1 | map(.key) | index($k) != null) or ($needed | index($k) != null)) ] as $sel
      | def entry: . as $e
          | (($e.value.platforms // [{arch: "ppc64le", runner: "ubuntu-24.04-ppc64le-p10"}])[0])
          | {name: $e.key, working_directory: ($e | wd), service: ($e | svc), runner: .runner, arch: .arch,
             base: ($e.value.base // ""),
             artifact: (if ($needed | index($e.key)) != null then "image-" + $e.key else "" end),
             scan: true};
        {
          branch: $branch,
          moving_tag: "",
          push: false,
          base:  [ $sel[] | select(.key == "service-base") | entry ],
          final: [ $sel[] | select(.key == "ai-services")  | entry ],
          build: [ $sel[] | select(.key != "service-base" and .key != "ai-services") | entry ],
          copy:  [],
          scan:  [],
          tools_manifest: false
        }' >"$WORK/plan.json"
else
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
        | {name: $e.key, working_directory: ($e | wd), service: ($e | svc), runner: .runner, arch: .arch,
           base: ($e.value.base // ""), artifact: "", scan: false};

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

fi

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

echo "plan-images: branch=$BRANCH event=$EVENT push=$PUSH offline=$OFFLINE" \
     "build=$(jq '[.base[],.build[],.final[]] | map(.name) | unique | length' "$WORK/plan.json")" \
     "copy=$(jq '[.copy[] | select(.dst != "")] | length' "$WORK/plan.json")" >&2
