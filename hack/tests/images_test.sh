#!/usr/bin/env bash
# Tests for hack/image-tags.sh, hack/resolve-images.sh and hack/make-overlay.sh.
# They use a fake skopeo, so no network or registry access is needed.
#
# Usage: hack/tests/images_test.sh

set -uo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
HACK="$(cd "$HERE/.." && pwd)"
REPO="$(git -C "$HACK" rev-parse --show-toplevel)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

pass=0; fail=0
ok()   { pass=$((pass + 1)); echo "  ok   $1"; }
bad()  { fail=$((fail + 1)); echo "  FAIL $1"; }
check() { # check <description> <command...>
    local d="$1"; shift
    if "$@" >/dev/null 2>&1; then ok "$d"; else bad "$d"; fi
}
expect_rc() { # expect_rc <rc> <description> <command...>
    local want="$1" d="$2"; shift 2
    "$@" >/dev/null 2>&1; local rc=$?
    if [[ $rc -eq $want ]]; then ok "$d"; else bad "$d (exit $rc, want $want)"; fi
}

# --- fake skopeo -------------------------------------------------------------
# See hack/tests/fake-skopeo. FAKE_SKOPEO_ERROR=1 makes every call fail with an auth error.
export SKOPEO="$HERE/fake-skopeo" FAKE_REGISTRY="$TMP/registry"
: >"$FAKE_REGISTRY"
RES="$HACK/resolve-images.sh"

hash_of() { "$HACK/image-tags.sh" --hash --image "$1"; }
CHAT_H="$(hash_of chatbot-ui)"

echo "image-tags.sh"
check "hash does not depend on the branch" \
    test "$("$HACK/image-tags.sh" --hash --image chatbot-service --branch main)" = "$("$HACK/image-tags.sh" --hash --image chatbot-service --branch feat/x)"
check "tag is <branch>-<12 hex>" \
    bash -c "'$HACK/image-tags.sh' --image chatbot-ui --branch main | grep -qE '^main-[0-9a-f]{12}$'"
check "branch is sanitised to a valid tag" \
    bash -c "'$HACK/image-tags.sh' --image chatbot-ui --branch 'Feature/Fix_X with spaces' | grep -qE '^feature-fix_x-with-spaces-[0-9a-f]{12}$'"
check "branch is truncated to 40 characters" \
    bash -c "t=\$('$HACK/image-tags.sh' --image chatbot-ui --branch \"\$(printf 'a%.0s' {1..60})\"); [ \${#t} -le 53 ]"
check "base image hash is folded into services" \
    test "$(hash_of chatbot-service)" != "$(hash_of translate-service)"
check "json output has hash, dirty and ref for every image" \
    bash -c "'$HACK/image-tags.sh' --branch main | jq -e 'length == 18 and all(.[]; .hash and (.dirty|type==\"boolean\") and .ref)'"

echo "resolve-images.sh"
expect_rc 1 "fails when nothing is in the registry" "$RES" --candidates main --quiet
expect_rc 2 "aborts on a registry error instead of reporting missing" env FAKE_SKOPEO_ERROR=1 "$RES" --candidates main --quiet
expect_rc 3 "--check exits 3 when the image is missing" "$RES" --image chatbot-ui --candidates main --check

echo "chatbot-ui:main-$CHAT_H" >"$FAKE_REGISTRY"
check "finds the image under the base branch" \
    test "$("$RES" --image chatbot-ui --candidates feat-x,main --print-ref --quiet)" = "icr.io/ai-services-cicd/chatbot-ui:main-$CHAT_H"
echo "chatbot-ui:feat-x-$CHAT_H" >>"$FAKE_REGISTRY"
check "prefers the first candidate" \
    test "$("$RES" --image chatbot-ui --candidates feat-x,main --print-ref --quiet)" = "icr.io/ai-services-cicd/chatbot-ui:feat-x-$CHAT_H"
check "ignores a tag with a different content hash" \
    bash -c "echo 'catalog-ui:main-000000000000' >> '$FAKE_REGISTRY'; ! '$RES' --image catalog-ui --candidates main --quiet"
echo "chatbot-ui:release-0.5-$CHAT_H" >"$FAKE_REGISTRY"
expect_rc 1 "does not use another branch without --any-branch" "$RES" --image chatbot-ui --candidates main --quiet
check "--any-branch accepts another branch's image" \
    test "$("$RES" --image chatbot-ui --candidates main --any-branch --print-ref --quiet)" = "icr.io/ai-services-cicd/chatbot-ui:release-0.5-$CHAT_H"
check "--fallback main uses the moving tag" \
    test "$("$RES" --image caddy --candidates main --fallback main --print-ref --quiet)" = "icr.io/ai-services-cicd/caddy:main"
check "--fallback plan names the tag CI will build" \
    bash -c "'$RES' --image caddy --candidates feat-x,main --fallback plan --print-ref --quiet | grep -qE ':feat-x-[0-9a-f]{12}\$'"
check "--allow-missing plans the tag when the image is not pushed yet" \
    bash -c "'$RES' --image ai-services --candidates feat-x --allow-missing ai-services --print-ref --quiet | grep -qE ':feat-x-[0-9a-f]{12}\$'"
CADDY_H="$(hash_of caddy)"; echo "caddy:main-$CADDY_H" >>"$FAKE_REGISTRY"
check "--allow-missing still prefers an image that exists" \
    test "$("$RES" --image caddy --candidates feat-x,main --allow-missing caddy --print-ref --quiet)" = "icr.io/ai-services-cicd/caddy:main-$CADDY_H"

echo "make-overlay.sh"
"$RES" --candidates feat-x --fallback plan --quiet --output "$TMP/resolved.json"
ASSETS="$REPO/ai-services/assets"
BEFORE="$(git -C "$REPO" status --porcelain -- ai-services/assets)"
( cd "$REPO/ai-services" && "$HACK/make-overlay.sh" --resolved "$TMP/resolved.json" --out "$TMP/ovl" >/dev/null 2>&1 )
check "overlay.json is written" test -s "$TMP/ovl/overlay.json"
check "--resolved may live inside --out" \
    bash -c "mkdir -p '$TMP/inside' && cp '$TMP/resolved.json' '$TMP/inside/resolved.json' && cd '$REPO/ai-services' && '$HACK/make-overlay.sh' --resolved '$TMP/inside/resolved.json' --out '$TMP/inside' && test -s '$TMP/inside/resolved.json'"
check "the source assets are not modified" \
    test "$(git -C "$REPO" status --porcelain -- ai-services/assets)" = "$BEFORE"
check "owned images get the resolved tag" \
    bash -c "grep -rhE 'image:.*icr.io/ai-services-cicd/catalog-ui' '$TMP/ovl/files' | grep -qE 'catalog-ui:feat-x-[0-9a-f]{12}'"
check "ai-services is not confused with ai-services-mcp" \
    bash -c "! grep -rhE 'ai-services-mcp:.*ai-services' '$TMP/ovl/files'; grep -rh 'ai-services-mcp:' '$TMP/ovl/files' | grep -qE 'ai-services-mcp:feat-x-[0-9a-f]{12}'"
check "external images keep their pinned tag (their values.yaml is not overlaid)" \
    bash -c "! jq -e '.Replace | keys[] | select(test(\"opensearch\"))' '$TMP/ovl/overlay.json'"
check "no overlaid file rewrites an opensearch image" \
    bash -c "! grep -rhE 'image:.*opensearch' '$TMP/ovl/files' | grep -qE 'feat-x'"
check "tool image reference is written" \
    bash -c "grep -qE 'tools:feat-x-[0-9a-f]{12}\$' '$TMP/ovl/tool-image'"
check "an owned image missing from the resolved set is an error" \
    bash -c "cd '$REPO/ai-services' && jq 'del(.images.caddy)' '$TMP/resolved.json' > '$TMP/partial.json' && ! '$HACK/make-overlay.sh' --resolved '$TMP/partial.json' --out '$TMP/ovl2'"

# --- plan-images.sh and retag-images.sh ---------------------------------------
PLAN="$HACK/ci/plan-images.sh"; RETAG="$HACK/ci/retag-images.sh"
seed() { # seed <branch>: put every image of the current tree into the fake registry under <branch>
    "$HACK/image-tags.sh" --branch "$1" | jq -r 'to_entries[] | .key + ":" + .value.tag' >"$FAKE_REGISTRY"
}
count() { jq -r "$1" "$TMP/plan.json"; }

echo "plan-images.sh"
: >"$FAKE_REGISTRY"
IMAGE_CANDIDATES=feat-x,main "$PLAN" --event pull_request --branch feat-x --output "$TMP/plan.json" 2>/dev/null
check "empty registry: service-base and ai-services are built in their own stages" \
    test "$(count '[.base[].name, .final[].name] | join(",")')" = "service-base,ai-services"
check "empty registry: every other image is in the build matrix (tools once per arch)" \
    test "$(count '[.build[].name] | unique | length')" = 16 -a "$(count '[.build[] | select(.name == "tools")] | length')" = 3
check "pull request: no moving tag work" test "$(count '.copy | length')" = 0

seed main
IMAGE_CANDIDATES=feat-x,main "$PLAN" --event pull_request --branch feat-x --output "$TMP/plan.json" 2>/dev/null
check "pull request with every image on main: nothing to build" \
    test "$(count '[.base[], .build[], .final[]] | length')" = 0
IMAGE_CANDIDATES=feat-x,main "$PLAN" --event pull_request --branch feat-x --push false --output "$TMP/plan.json" 2>/dev/null
check "fork pull request: nothing is pushed" test "$(count '.push')" = false

sed -i.bak '/^chatbot-ui:/d' "$FAKE_REGISTRY"; rm -f "$FAKE_REGISTRY.bak"
IMAGE_CANDIDATES=feat-x,main "$PLAN" --event pull_request --branch feat-x --output "$TMP/plan.json" 2>/dev/null
check "one changed image: only that image is built" \
    test "$(count '[.base[], .build[], .final[]] | map(.name) | join(",")')" = "chatbot-ui"

seed feat-x
"$PLAN" --event push --branch main --output "$TMP/plan.json" 2>/dev/null
check "push to main after the PR built the images: only ai-services is rebuilt" \
    test "$(count '[.base[], .build[], .final[]] | map(.name) | join(",")')" = "ai-services"
check "push to main: the PR images are copied to main-<hash>, ai-services is not" \
    test "$(count '[.copy[] | select(.dst != "")] | length')" = 17
check "push to main: the moving tag of ai-services follows its own build" \
    test "$(count '.copy[] | select(.name == "ai-services") | .src')" = "icr.io/ai-services-cicd/ai-services:main-$(hash_of ai-services)"
check "push to main: the moving tag is main" test "$(count '.moving_tag')" = main
"$PLAN" --event push --branch feat-x --output "$TMP/plan.json" 2>/dev/null
check "push to a feature branch: no moving tag" test "$(count '.copy | length')" = 0

echo "retag-images.sh"
"$PLAN" --event push --branch main --output "$TMP/plan.json" 2>/dev/null
"$RETAG" --plan "$TMP/plan.json" --phase copy >/dev/null 2>&1
check "copy phase creates main-<hash> from the PR tag" \
    bash -c "grep -qE '^chatbot-ui:main-$CHAT_H ' '$FAKE_REGISTRY'"
check "copy phase keeps the digest of the source" \
    test "$(grep -E "^chatbot-ui:main-$CHAT_H " "$FAKE_REGISTRY" | cut -d' ' -f2)" = "feat-x-$CHAT_H"
check "the moving tag is not touched by the copy phase" \
    bash -c "! grep -qE '^chatbot-ui:main( |\$)' '$FAKE_REGISTRY'"
"$PLAN" --event push --branch main --output "$TMP/plan.json" 2>/dev/null
check "after the copy phase the next plan has nothing to copy" \
    test "$(count '[.copy[] | select(.dst != "")] | length')" = 0
"$RETAG" --plan "$TMP/plan.json" --phase moving >/dev/null 2>&1
check "moving phase points main at the content" \
    bash -c "grep -qE '^chatbot-ui:main feat-x-$CHAT_H\$' '$FAKE_REGISTRY'"
check "moving phase is idempotent" \
    bash -c "'$RETAG' --plan '$TMP/plan.json' --phase moving 2>&1 | grep -q 'up to date'"
check "--dry-run changes nothing" \
    bash -c "before=\$(cat '$FAKE_REGISTRY'); sed -i.bak '/^chatbot-ui:main /d' '$FAKE_REGISTRY'; rm -f '$FAKE_REGISTRY.bak'; b=\$(cat '$FAKE_REGISTRY'); '$RETAG' --plan '$TMP/plan.json' --phase moving --dry-run >/dev/null 2>&1; [ \"\$b\" = \"\$(cat '$FAKE_REGISTRY')\" ]"
sed -i.bak "/^chatbot-ui:/d" "$FAKE_REGISTRY"; rm -f "$FAKE_REGISTRY.bak"
expect_rc 2 "a missing source image fails the run" "$RETAG" --plan "$TMP/plan.json" --phase moving

echo "release-branch.sh and promote-release.sh"
RB="$HACK/ci/release-branch.sh"
check "release tag maps to its release branch" test "$("$RB" v0.5.0)" = release-0.5
check "a release candidate maps to the same branch" test "$("$RB" v0.5.0-rc.4)" = release-0.5
expect_rc 2 "a non-version is rejected" "$RB" main

# A fake promote-images.sh: copies the image like the real one, minus cosign.
cat >"$TMP/fake-promote" <<'EOS'
#!/usr/bin/env bash
while [[ $# -gt 0 ]]; do case "$1" in -s) s="$2"; shift 2 ;; -d) d="$2"; shift 2 ;; *) shift ;; esac; done
"$SKOPEO" copy --all "docker://$s" "docker://$d"
EOS
chmod +x "$TMP/fake-promote"
PROMOTE="$HACK/promote-release.sh"
export PROMOTE_IMAGES="$TMP/fake-promote" REGISTRY_PASSWORD=x
seed release-0.5
sed -i.bak '/^chatbot-ui:/d' "$FAKE_REGISTRY"; rm -f "$FAKE_REGISTRY.bak"
echo "chatbot-ui:main-$CHAT_H" >>"$FAKE_REGISTRY"
check "an image only on main is found for a release" "$PROMOTE" --version v0.5.0 --dry-run
"$PROMOTE" --version v0.5.0 >/dev/null 2>&1
check "the content tag is promoted with the digest of its source" \
    bash -c "grep -qE '^prod-chatbot-ui:main-$CHAT_H main-$CHAT_H\$' '$FAKE_REGISTRY'"
check "the release alias points at the same digest" \
    bash -c "grep -qE '^prod-chatbot-ui:v0.5.0 main-$CHAT_H\$' '$FAKE_REGISTRY'"
check "every image is promoted" test "$(grep -c '^prod-.*:v0.5.0 ' "$FAKE_REGISTRY")" = 18
check "promoting again is a no-op" "$PROMOTE" --version v0.5.0
echo "prod-caddy:v0.5.0 deadbeef" >>"$FAKE_REGISTRY"
sed -i.bak '/^prod-caddy:v0.5.0 [0-9a-f]\{12\}$/d;/^prod-caddy:v0.5.0 release/d' "$FAKE_REGISTRY"; rm -f "$FAKE_REGISTRY.bak"
expect_rc 2 "an alias that points elsewhere is not overwritten" "$PROMOTE" --version v0.5.0
sed -i.bak '/^chatbot-ui:/d' "$FAKE_REGISTRY"; rm -f "$FAKE_REGISTRY.bak"
expect_rc 2 "a release with a missing image is refused" "$PROMOTE" --version v0.5.1
unset PROMOTE_IMAGES REGISTRY_PASSWORD

echo "plan-images.sh --offline (no registry access)"
offline() { # offline <changed path>...: plan names for a change touching these paths
    printf '%s\n' "$@" >"$TMP/changed"
    "$PLAN" --event pull_request --branch feat-x --offline --changed-files "$TMP/changed" --output "$TMP/plan.json" 2>/dev/null
}
names() { jq -r '[.base[], .build[], .final[]] | map(.name) | join(",")' "$TMP/plan.json"; }
: >"$FAKE_REGISTRY"
offline ui/chatbot/src/app.tsx docs/x.md
check "a changed UI builds only that UI" test "$(names)" = chatbot-ui
check "offline never pushes" test "$(count '.push')" = false
check "offline never looks at the registry (an unreadable one does not matter)" \
    env SKOPEO=/nonexistent "$PLAN" --event pull_request --branch feat-x --offline --changed-files "$TMP/changed" --output "$TMP/plan.json"
offline README.md docs/proposals/x.md
check "a change outside every image builds nothing" test -z "$(names)"
offline services/chatbot/app.py
check "a changed service builds the service and its base image" test "$(names)" = "service-base,chatbot-service"
offline services/common/util.py
check "a change to shared service code builds the services and the base" \
    test "$(count '[.build[] | select(.name | endswith("-service"))] | length')" = 7 -a "$(count '.base | length')" = 1
offline images/service-base/Containerfile
check "a changed base image builds the services built on it" \
    test "$(count '[.build[] | select(.base == "service-base")] | length')" = 7
check "the base is handed to the services as an artifact" test "$(count '.base[0].artifact')" = image-service-base
check "only the base image is an artifact" \
    test "$(count '[.base[], .build[], .final[] | select(.artifact != "")] | length')" = 1
check "every selected image is scanned in its own build job" \
    test "$(count '[.base[], .build[], .final[] | select(.scan)] | length')" = "$(count '[.base[], .build[], .final[]] | length')"
check "offline has nothing to scan from the registry" test "$(count '.scan | length')" = 0
offline ui/chatbot/src/app.tsx
check "an image nothing is built on is not an artifact" test "$(count '.build[0].artifact')" = ""
offline images/tools/Containerfile
check "a multi-arch image is built once, on its first platform" \
    test "$(count '[.build[] | select(.name == "tools")] | length')" = 1 -a "$(count '.tools_manifest')" = false
offline ai-services/cmd/main.go
check "a changed ai-services builds ai-services" test "$(names)" = ai-services
expect_rc 2 "offline needs a base ref or a list of changed files" "$PLAN" --event pull_request --branch feat-x --offline

echo
echo "passed: $pass, failed: $fail"
[[ $fail -eq 0 ]]
