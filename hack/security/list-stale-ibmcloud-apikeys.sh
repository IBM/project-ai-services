#!/usr/bin/env bash
# List IBM Cloud API keys that must be rotated: every key (user, w3 functional/application ID and
# service ID) in the given account(s) that was created before a cutoff date.
#
# IBM Cloud has no "rotated" timestamp: rotating a key means creating a new one and deleting the
# old one, so a key whose created_at is before the cutoff has not been rotated since then.
# (modified_at is not used, it also changes when only the name or description is edited.)
#
# Read-only: nothing is created, updated or deleted. The key secret is never returned by IAM, so
# the output holds only metadata. csv and json carry all fields (description, modified_at,
# expires_at, disabled, leaked, crn, ...), table a short subset.
#
# Usage: hack/security/list-stale-ibmcloud-apikeys.sh [--cutoff YYYY-MM-DD] [--format table|csv|json]
#                                                     [--type all|user|serviceid]
#                                                     [--all-accounts | ACCOUNT_ID ...]
#
#   --cutoff   keys created before this date (UTC) are listed. Default: 2026-12-12.
#   --format   table (default), csv or json.
#   --type     all (default), user (IBMid users, including w3 functional/application IDs)
#              or serviceid.
#   --all-accounts  every ACTIVE account that `ibmcloud account list` shows. Accounts that cannot be
#              read (no access, no IAM permission) are skipped with a warning and listed at the end.
#   ACCOUNT_ID one or more account IDs, default: the account `ibmcloud` is targeting.
#
# Requirements: curl, jq and the ibmcloud CLI logged in as a user who can view all API keys of
# the account (IAM Identity Service "Operator"/"Viewer" or account administrator).
# With several accounts the script runs `ibmcloud target -c <id>` for each of them and puts the
# original target back at the end. In that mode an account that fails is skipped; with a single
# account a failure is an error (exit 2).
# The owner name and email of user keys come from the account's user list (User Management API),
# which needs the "Viewer" role on the User Management service. If that call fails the keys are
# still listed, with the owner name empty. An owner who is not (or no longer) a member of the
# account shows as "(not in account)".
# Environment: IBMCLOUD_TOKEN (an IAM bearer token) skips the ibmcloud CLI, single account only.
#              IAM_ENDPOINT (default https://iam.cloud.ibm.com).
#              USER_MGMT_ENDPOINT (default https://user-management.cloud.ibm.com).
#
# Exit code: 0 on success, even if no key is found; 2 on usage or API error.

set -euo pipefail

CUTOFF="2026-12-12"
FORMAT="table"
TYPE="all"
IAM_ENDPOINT="${IAM_ENDPOINT:-https://iam.cloud.ibm.com}"
USER_MGMT_ENDPOINT="${USER_MGMT_ENDPOINT:-https://user-management.cloud.ibm.com}"
ACCOUNTS=()
ALL_ACCOUNTS=false
# Big JSON (an account can hold thousands of keys) goes through files, never through arguments.
TMP="$(mktemp -d)"

die() { echo "list-stale-ibmcloud-apikeys: $*" >&2; exit 2; }

while [[ $# -gt 0 ]]; do
    case "$1" in
        --cutoff) CUTOFF="${2:?--cutoff needs a value}"; shift 2 ;;
        --format) FORMAT="${2:?--format needs a value}"; shift 2 ;;
        --type)   TYPE="${2:?--type needs a value}"; shift 2 ;;
        --all-accounts) ALL_ACCOUNTS=true; shift ;;
        -h|--help) sed -n '2,/^$/p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
        -*) die "unknown option: $1" ;;
        *)  ACCOUNTS+=("$1"); shift ;;
    esac
done

[[ "$CUTOFF" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}$ ]] || die "--cutoff must be YYYY-MM-DD"
case "$FORMAT" in table|csv|json) ;; *) die "--format must be table, csv or json" ;; esac
case "$TYPE" in all|user|serviceid) ;; *) die "--type must be all, user or serviceid" ;; esac
command -v curl >/dev/null || die "curl is required"
command -v jq >/dev/null || die "jq is required"

if [[ -z "${IBMCLOUD_TOKEN:-}" ]]; then
    command -v ibmcloud >/dev/null || die "ibmcloud CLI is required (or set IBMCLOUD_TOKEN)"
fi

# bearer_token prints an IAM bearer token (without the "Bearer " prefix).
bearer_token() {
    if [[ -n "${IBMCLOUD_TOKEN:-}" ]]; then
        echo "${IBMCLOUD_TOKEN#Bearer }"
        return
    fi
    ibmcloud iam oauth-tokens --output json | jq -r '.iam_token | sub("^Bearer "; "")'
}

# current_account prints the ID of the account the ibmcloud CLI targets.
current_account() {
    ibmcloud target --output json | jq -r '.account.guid // empty'
}

# account_table prints "<guid>\t<state>\t<name>" for every account the logged-in user can see.
account_table() {
    ibmcloud account list 2>/dev/null \
        | sed -nE 's/^([0-9a-f]{32}) +([0-9]+ +)?(.*[^ ]) +([A-Z_]+) +[^ ]+ *$/\1\t\4\t\3/p'
}

# list_keys ACCOUNT_ID TOKEN [TYPE] prints one JSON array with all API keys of the account,
# following the pagination.
list_keys() {
    local account="$1" token="$2" type="${3:-}" url page_token="" body
    local pages
    pages="$(mktemp "$TMP/pages.XXXXXX")"
    while :; do
        url="$IAM_ENDPOINT/v1/apikeys?account_id=$account&scope=account&pagesize=100"
        [[ -n "$type" ]] && url+="&type=$type"
        [[ -n "$page_token" ]] && url+="&pagetoken=$page_token"
        body="$(curl -sS --fail-with-body -H "Authorization: Bearer $token" "$url")" || {
            echo "listing API keys of account $account failed: $(jq -r '.errors[0].message // empty' <<<"$body" 2>/dev/null)" >&2
            rm -f "$pages"
            return 1
        }
        jq -c '.apikeys // []' <<<"$body" >>"$pages"
        # "next" is a URL carrying the pagetoken of the following page, absent on the last one.
        page_token="$(jq -r '(.next // "") | capture("pagetoken=(?<t>[^&]+)").t // empty' <<<"$body")"
        [[ -n "$page_token" ]] || break
    done
    jq -sc 'add // []' "$pages"
    rm -f "$pages"
}

# list_users ACCOUNT_ID TOKEN prints a JSON object {iam_id: {name, email}} with the members of the
# account, following the pagination. Returns 1 (and prints nothing) if the list is not readable.
list_users() {
    local account="$1" token="$2" url start="" body
    local pages
    pages="$(mktemp "$TMP/users.XXXXXX")"
    while :; do
        url="$USER_MGMT_ENDPOINT/v2/accounts/$account/users?limit=100"
        [[ -n "$start" ]] && url+="&start=$start"
        body="$(curl -sS --fail-with-body -H "Authorization: Bearer $token" "$url")" || return 1
        jq -c '[ (.resources // [])[]
                 | { key: .iam_id,
                     value: { name: ([.firstname, .lastname] | map(select(. != null and . != "")) | join(" ")),
                              email: (.email // .user_id // "") } } ]' <<<"$body" >>"$pages" || return 1
        # "next_url" carries the "start" token of the following page, absent on the last one.
        start="$(jq -r '(.next_url // "") | capture("[?&]start=(?<t>[^&]+)").t // empty' <<<"$body")"
        [[ -n "$start" ]] || break
    done
    jq -sc 'add // [] | from_entries' "$pages"
    rm -f "$pages"
}

# stale_keys ACCOUNT_ID KEYS_FILE USERS_FILE ACCOUNT_NAME prints the keys created before the cutoff, oldest
# first, as a JSON array of flat objects.
stale_keys() {
    jq -c --arg account "$1" --arg cutoff "${CUTOFF}T00:00:00" --slurpfile users_file "$3" --arg account_name "$4" '
        ($users_file[0]) as $users
        | [ .[]
          | select(.created_at[0:19] < $cutoff)
          | (.iam_id | startswith("iam-ServiceId")) as $svc
          | { account_id: $account,
              account_name: $account_name,
              kind: (if $svc then "serviceid" else "user" end),
              owner_iam_id: .iam_id,
              owner_name: (if $svc or ($users | length) == 0 then ""
                           else ($users[.iam_id].name // "(not in account)") end),
              owner_email: (if $svc then "" else ($users[.iam_id].email // "") end),
              name: .name,
              id: .id,
              created_at: .created_at,
              description: (.description // ""),
              created_by: .created_by,
              modified_at: (.modified_at // ""),
              expires_at: (.expires_at // ""),
              last_authn: (.last_authn // ""),
              locked: (.locked // false),
              disabled: (.disabled // false),
              leaked: (.leaked // false),
              action_when_leaked: (.action_when_leaked // ""),
              crn: (.crn // "") } ]
        | sort_by(.created_at)' "$2"
}

# has_user_keys KEYS_FILE succeeds if any key belongs to a user rather than a service ID.
has_user_keys() {
    jq -e 'any(.[]; .iam_id | startswith("iam-ServiceId") | not)' "$1" >/dev/null
}

if [[ "$ALL_ACCOUNTS" == true ]]; then
    [[ ${#ACCOUNTS[@]} -eq 0 ]] || die "--all-accounts cannot be combined with ACCOUNT_ID"
    [[ -z "${IBMCLOUD_TOKEN:-}" ]] || die "--all-accounts needs the ibmcloud CLI, not IBMCLOUD_TOKEN"
fi

# ACCOUNT_TABLE holds "<guid>\t<state>\t<name>" lines (CLI mode only); name_of looks a name up.
ACCOUNT_TABLE=""
name_of() { awk -F'\t' -v g="$1" '$1 == g { print $3 }' <<<"$ACCOUNT_TABLE"; }
if [[ -z "${IBMCLOUD_TOKEN:-}" ]]; then
    ORIG_ACCOUNT="$(current_account)"
    ACCOUNT_TABLE="$(account_table)"
    while IFS=$'\t' read -r guid state name; do
        [[ -n "$guid" ]] || continue
        if [[ "$ALL_ACCOUNTS" == true ]]; then
            if [[ "$state" == ACTIVE ]]; then
                ACCOUNTS+=("$guid")
            else
                echo "skipping account $guid ($name): state $state" >&2
            fi
        fi
    done <<<"$ACCOUNT_TABLE"
fi

if [[ ${#ACCOUNTS[@]} -eq 0 ]]; then
    if [[ -n "${IBMCLOUD_TOKEN:-}" ]]; then
        ACCOUNTS=("$(jq -R 'split(".")[1] | gsub("-";"+") | gsub("_";"/") | . + "=" * ((4 - length % 4) % 4) | @base64d | fromjson | .account.bss' -r <<<"${IBMCLOUD_TOKEN#Bearer }")")
    else
        ACCOUNTS=("$ORIG_ACCOUNT")
    fi
    [[ -n "${ACCOUNTS[0]}" ]] || die "cannot determine the account: pass an ACCOUNT_ID"
fi
[[ -z "${IBMCLOUD_TOKEN:-}" || ${#ACCOUNTS[@]} -eq 1 ]] || die "IBMCLOUD_TOKEN works for a single account only"

# Put the CLI target back and remove the temporary files, whatever happens.
cleanup() {
    if [[ -n "${ORIG_ACCOUNT:-}" ]]; then
        ibmcloud target -c "$ORIG_ACCOUNT" >/dev/null 2>&1 || true
    fi
    rm -rf "$TMP"
}
trap cleanup EXIT

MULTI=false
[[ ${#ACCOUNTS[@]} -gt 1 ]] && MULTI=true
SKIPPED=()

# skip_or_die ACCOUNT_ID REASON ends the run for a single account, skips the account otherwise.
skip_or_die() {
    [[ "$MULTI" == true ]] || exit 2
    echo "warning: skipping account $1: $2" >&2
    SKIPPED+=("$1 ($(name_of "$1")) - $2")
}

RESULT="$TMP/result.ndjson"
: >"$RESULT"
for account in "${ACCOUNTS[@]}"; do
    if [[ -z "${IBMCLOUD_TOKEN:-}" && "$account" != "$(current_account)" ]]; then
        if ! ibmcloud target -c "$account" >/dev/null 2>&1; then
            skip_or_die "$account" "cannot target the account"
            continue
        fi
    fi
    token="$(bearer_token)"
    keys="$TMP/keys.json"
    users="$TMP/users.json"
    if ! list_keys "$account" "$token" "$([[ "$TYPE" == all ]] || echo "$TYPE")" >"$keys"; then
        skip_or_die "$account" "cannot list the API keys"
        continue
    fi
    total="$(jq 'length' "$keys")"
    echo '{}' >"$users"
    if has_user_keys "$keys"; then
        list_users "$account" "$token" >"$users.new" && mv "$users.new" "$users" || {
            echo "warning: cannot read the users of account $account (needs the User Management" \
                 "Viewer role), owner names are left empty" >&2
        }
    fi
    name="$(name_of "$account")"
    stale="$TMP/stale.json"
    stale_keys "$account" "$keys" "$users" "$name" >"$stale"
    echo "account $account${name:+ ($name)}: $(jq 'length' "$stale") of $total API keys created before $CUTOFF" >&2
    cat "$stale" >>"$RESULT"
done
# one JSON array with the keys of all accounts
jq -sc 'add // []' "$RESULT" >"$TMP/all.json"

if [[ ${#SKIPPED[@]} -gt 0 ]]; then
    echo "skipped ${#SKIPPED[@]} account(s):" >&2
    printf '  %s\n' "${SKIPPED[@]}" >&2
fi

case "$FORMAT" in
    json)
        jq . "$TMP/all.json" ;;
    csv)
        jq -r '(["account_id","account_name","kind","owner_iam_id","owner_name","owner_email","name","id","description","created_at","created_by","modified_at","expires_at","last_authn","locked","disabled","leaked","action_when_leaked","crn"]),
               (.[] | [.account_id,.account_name,.kind,.owner_iam_id,.owner_name,.owner_email,.name,.id,.description,.created_at,.created_by,.modified_at,.expires_at,.last_authn,.locked,.disabled,.leaked,.action_when_leaked,.crn])
               | @csv' "$TMP/all.json" ;;
    table)
        jq -r 'def d: if . == "" then "-" else . end;
               (["ACCOUNT","ACCOUNT_NAME","KIND","OWNER","OWNER_NAME","OWNER_EMAIL","NAME","KEY_ID","CREATED_AT","LAST_USED","LOCKED"]),
               (.[] | [.account_id,(.account_name|d),.kind,.owner_iam_id,(.owner_name|d),(.owner_email|d),.name,.id,.created_at,(.last_authn|d),.locked])
               | @tsv' "$TMP/all.json" | column -t -s "$(printf '\t')" ;;
esac
