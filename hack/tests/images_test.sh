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
# FAKE_REGISTRY: file with one "<name>:<tag>" per line. FAKE_SKOPEO_ERROR=1 makes
# every call fail with an auth error.
cat >"$TMP/skopeo" <<'EOF'
#!/usr/bin/env bash
[[ -z "${FAKE_SKOPEO_ERROR:-}" ]] || { echo "unauthorized: authentication required" >&2; exit 1; }
cmd="$1"; shift
ref=""; for a in "$@"; do case "$a" in docker://*) ref="${a#docker://}" ;; esac; done
repo="${ref%:*}"; name="${repo##*/}"
case "$cmd" in
    inspect) tag="${ref##*:}"
        if grep -qxF "$name:$tag" "$FAKE_REGISTRY"; then echo '{}'; exit 0; fi
        echo "reading manifest $tag in $repo: manifest unknown" >&2; exit 1 ;;
    list-tags) tags="$(grep "^$name:" "$FAKE_REGISTRY" | cut -d: -f2- | jq -R . | jq -s .)"
        echo "{\"Repository\":\"$repo\",\"Tags\":$tags}" ;;
esac
EOF
chmod +x "$TMP/skopeo"
export SKOPEO="$TMP/skopeo" FAKE_REGISTRY="$TMP/registry"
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

echo
echo "passed: $pass, failed: $fail"
[[ $fail -eq 0 ]]
