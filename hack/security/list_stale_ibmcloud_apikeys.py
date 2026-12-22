#!/usr/bin/env python3
"""List IBM Cloud API keys that must be rotated and write them to an Excel workbook.

Every key (user, w3 functional/application ID and service ID) that was created before a cutoff
date is listed. IBM Cloud has no "rotated" timestamp: rotating a key means creating a new one and
deleting the old one, so a key whose created_at is before the cutoff has not been rotated since
then. (modified_at is not used, it also changes when only the name or description is edited.)

Read-only: nothing is created, updated or deleted. IAM never returns the key secret, so the output
holds metadata only.

The workbook has a "Summary" sheet (totals per account) and one sheet per account. A .csv or
.json output file (chosen by the extension of --output) holds the same rows in one table.

Examples:
    hack/security/list_stale_ibmcloud_apikeys.py --all-accounts
    hack/security/list_stale_ibmcloud_apikeys.py -o keys.xlsx --exclude <ACCOUNT_ID> ACC1 ACC2
    hack/security/list_stale_ibmcloud_apikeys.py --type serviceid --cutoff 2026-12-12 -o keys.csv

Requirements: Python 3.8+, `pip install openpyxl` (only for .xlsx), and the ibmcloud CLI logged in
as a user who can view all API keys of the account(s) (IAM Identity Service Viewer/Operator or
account administrator). With several accounts the script runs `ibmcloud target -c <id>` for each
and puts the original target back at the end; an account that cannot be read is skipped with a
warning (with one account that is an error, exit code 2).
Owner names and emails of user keys come from the account's user list (User Management API,
Viewer role). If that call fails the keys are still listed, with the owner name empty; an owner who
is not (or no longer) in the account shows as "(not in account)".

Environment: IBMCLOUD_TOKEN (an IAM bearer token) replaces the ibmcloud CLI, single account only.
             IAM_ENDPOINT (default https://iam.cloud.ibm.com)
             USER_MGMT_ENDPOINT (default https://user-management.cloud.ibm.com)
"""

import argparse
import base64
import csv
import json
import os
import re
import subprocess
import sys
import urllib.error
import urllib.parse
import urllib.request

IAM_ENDPOINT = os.environ.get("IAM_ENDPOINT", "https://iam.cloud.ibm.com")
USER_MGMT_ENDPOINT = os.environ.get("USER_MGMT_ENDPOINT", "https://user-management.cloud.ibm.com")

COLUMNS = [
    "account_id", "account_name", "kind", "owner_iam_id", "owner_name", "owner_email", "name", "id",
    "description", "created_at", "created_by", "modified_at", "expires_at", "last_authn", "locked",
    "disabled", "leaked", "action_when_leaked", "crn",
]
WIDTHS = {
    "account_id": 34, "account_name": 30, "kind": 11, "owner_iam_id": 24, "owner_name": 24,
    "owner_email": 34, "name": 45, "id": 45, "description": 50, "created_at": 22, "created_by": 24,
    "modified_at": 22, "expires_at": 22, "last_authn": 12, "locked": 8, "disabled": 9, "leaked": 8,
    "action_when_leaked": 12, "crn": 60,
}


class Error(Exception):
    """A failure that ends the run (or skips the account when several are processed)."""


def log(msg):
    print(msg, file=sys.stderr)


# ---------------------------------------------------------------------------------------------
# ibmcloud CLI and HTTP helpers
# ---------------------------------------------------------------------------------------------

def cli(*args):
    try:
        done = subprocess.run(["ibmcloud", *args], capture_output=True, text=True, check=False)
    except FileNotFoundError:
        raise Error("ibmcloud CLI is required (or set IBMCLOUD_TOKEN)")
    if done.returncode != 0:
        raise Error(f"ibmcloud {' '.join(args)} failed: {(done.stderr or done.stdout).strip()}")
    return done.stdout


def current_account():
    return json.loads(cli("target", "--output", "json")).get("account", {}).get("guid", "")


def account_table():
    """Return [(guid, state, name)] for every account the logged-in user can see."""
    rows = []
    pattern = re.compile(r"^([0-9a-f]{32}) +(?:[0-9]+ +)?(.*[^ ]) +([A-Z_]+) +[^ ]+ *$")
    for line in cli("account", "list").splitlines():
        m = pattern.match(line)
        if m:
            rows.append((m.group(1), m.group(3), m.group(2)))
    return rows


def bearer_token():
    env = os.environ.get("IBMCLOUD_TOKEN")
    if env:
        return re.sub(r"^Bearer ", "", env)
    return re.sub(r"^Bearer ", "", json.loads(cli("iam", "oauth-tokens", "--output", "json"))["iam_token"])


def token_account(token):
    """The account ID in the 'account.bss' claim of an IAM token."""
    payload = token.split(".")[1]
    payload += "=" * (-len(payload) % 4)
    return json.loads(base64.urlsafe_b64decode(payload)).get("account", {}).get("bss", "")


def get_json(url, token):
    req = urllib.request.Request(url, headers={"Authorization": f"Bearer {token}"})
    try:
        with urllib.request.urlopen(req, timeout=60) as resp:
            return json.load(resp)
    except urllib.error.HTTPError as e:
        message = ""
        try:
            message = json.load(e)["errors"][0]["message"]
        except Exception:  # not a JSON error body
            pass
        raise Error(f"HTTP {e.code} {message}".strip())
    except urllib.error.URLError as e:
        raise Error(f"request failed: {e.reason}")


def list_keys(account, token, key_type):
    keys, page_token = [], ""
    while True:
        query = {"account_id": account, "scope": "account", "pagesize": "100"}
        if key_type != "all":
            query["type"] = key_type
        if page_token:
            query["pagetoken"] = page_token
        body = get_json(f"{IAM_ENDPOINT}/v1/apikeys?{urllib.parse.urlencode(query)}", token)
        keys.extend(body.get("apikeys") or [])
        # "next" is a URL carrying the pagetoken of the following page, absent on the last one.
        page_token = urllib.parse.parse_qs(urllib.parse.urlparse(body.get("next") or "").query).get(
            "pagetoken", [""])[0]
        if not page_token:
            return keys


def list_users(account, token):
    """{iam_id: (name, email)} of the account members."""
    users, start = {}, ""
    while True:
        query = {"limit": "100"}
        if start:
            query["start"] = start
        body = get_json(
            f"{USER_MGMT_ENDPOINT}/v2/accounts/{account}/users?{urllib.parse.urlencode(query)}", token)
        for u in body.get("resources") or []:
            name = " ".join(p for p in (u.get("firstname"), u.get("lastname")) if p)
            users[u.get("iam_id")] = (name, u.get("email") or u.get("user_id") or "")
        start = urllib.parse.parse_qs(urllib.parse.urlparse(body.get("next_url") or "").query).get(
            "start", [""])[0]
        if not start:
            return users


# ---------------------------------------------------------------------------------------------
# Data
# ---------------------------------------------------------------------------------------------

def stale_rows(account, account_name, keys, users, cutoff):
    """Keys created before the cutoff, oldest first, as flat rows."""
    rows = []
    for k in keys:
        if (k.get("created_at") or "")[:10] >= cutoff:
            continue
        owner = k.get("iam_id") or ""
        is_service = owner.startswith("iam-ServiceId")
        name, email = "", ""
        if not is_service:
            if users:
                name, email = users.get(owner, ("(not in account)", ""))
        rows.append({
            "account_id": account,
            "account_name": account_name,
            "kind": "serviceid" if is_service else "user",
            "owner_iam_id": owner,
            "owner_name": name,
            "owner_email": email,
            "name": k.get("name") or "",
            "id": k.get("id") or "",
            "description": k.get("description") or "",
            "created_at": k.get("created_at") or "",
            "created_by": k.get("created_by") or "",
            "modified_at": k.get("modified_at") or "",
            "expires_at": k.get("expires_at") or "",
            "last_authn": k.get("last_authn") or "",
            "locked": bool(k.get("locked")),
            "disabled": bool(k.get("disabled")),
            "leaked": bool(k.get("leaked")),
            "action_when_leaked": k.get("action_when_leaked") or "",
            "crn": k.get("crn") or "",
        })
    rows.sort(key=lambda r: r["created_at"])
    return rows


def collect(args):
    """Return (rows, skipped) for the requested accounts."""
    use_cli = not os.environ.get("IBMCLOUD_TOKEN")
    names, accounts = {}, list(args.accounts)
    original = ""
    if use_cli:
        original = current_account()
        for guid, state, name in account_table():
            names[guid] = name
            if args.all_accounts:
                if state == "ACTIVE":
                    accounts.append(guid)
                else:
                    log(f"skipping account {guid} ({name}): state {state}")
    if not accounts:
        accounts = [original if use_cli else token_account(bearer_token())]
        if not accounts[0]:
            raise Error("cannot determine the account: pass an ACCOUNT_ID")
    accounts = [a for a in dict.fromkeys(accounts) if a not in args.exclude]
    if not accounts:
        raise Error("no account left to process")
    if not use_cli and len(accounts) > 1:
        raise Error("IBMCLOUD_TOKEN works for a single account only")
    multi = len(accounts) > 1

    rows, skipped = [], []

    def skip(account, reason):
        if not multi:
            raise Error(reason)
        log(f"warning: skipping account {account} ({names.get(account, '')}): {reason}")
        skipped.append((account, names.get(account, ""), reason))

    try:
        for account in accounts:
            name = names.get(account, "")
            try:
                if use_cli and account != current_account():
                    cli("target", "-c", account)
                token = bearer_token()
            except Error as e:
                skip(account, f"cannot target the account: {e}")
                continue
            try:
                keys = list_keys(account, token, args.type)
            except Error as e:
                skip(account, f"cannot list the API keys: {e}")
                continue
            users = {}
            if any(not (k.get("iam_id") or "").startswith("iam-ServiceId") for k in keys):
                try:
                    users = list_users(account, token)
                except Error as e:
                    log(f"warning: cannot read the users of account {account} ({e}); needs the "
                        "User Management Viewer role, owner names are left empty")
            found = stale_rows(account, name, keys, users, args.cutoff)
            log(f"account {account}{f' ({name})' if name else ''}: {len(found)} of {len(keys)} "
                f"API keys created before {args.cutoff}")
            rows.extend(found)
    finally:
        if use_cli and original:
            try:
                cli("target", "-c", original)
            except Error:
                log(f"warning: could not restore the ibmcloud target {original}")
    return rows, skipped


# ---------------------------------------------------------------------------------------------
# Output
# ---------------------------------------------------------------------------------------------

def write_xlsx(path, rows):
    try:
        from openpyxl import Workbook
        from openpyxl.styles import Alignment, Font, PatternFill
        from openpyxl.utils import get_column_letter
    except ImportError:
        raise Error("openpyxl is required for .xlsx output: pip install openpyxl (or use .csv/.json)")

    header_fill = PatternFill("solid", fgColor="1F4E79")
    header_font = Font(bold=True, color="FFFFFF")

    by_account = {}
    for r in rows:
        by_account.setdefault((r["account_id"], r["account_name"]), []).append(r)

    wb = Workbook()
    summary = wb.active
    summary.title = "Summary"
    used = {"summary"}
    sheets = []
    for (account_id, account_name), account_rows in sorted(by_account.items(), key=lambda kv: -len(kv[1])):
        title = re.sub(r"[\\/*?:\[\]]", "_", account_name or account_id)[:31] or "account"
        base, n = title, 2
        while title.lower() in used:
            title = f"{base[:28]}_{n}"
            n += 1
        used.add(title.lower())
        sheets.append((title, account_id, account_name, account_rows))

        ws = wb.create_sheet(title)
        ws.append(COLUMNS)
        for cell in ws[1]:
            cell.fill, cell.font, cell.alignment = header_fill, header_font, Alignment(vertical="center")
        for r in account_rows:
            ws.append([r[c] for c in COLUMNS])
        for i, c in enumerate(COLUMNS, 1):
            ws.column_dimensions[get_column_letter(i)].width = WIDTHS[c]
        ws.freeze_panes = "A2"
        ws.auto_filter.ref = ws.dimensions

    summary.append(["Account", "Account ID", "Sheet", "Stale keys", "User keys", "Service ID keys",
                    "Locked", "Disabled", "Expiring (has expires_at)"])
    for cell in summary[1]:
        cell.fill, cell.font = header_fill, header_font
    for title, account_id, account_name, account_rows in sheets:
        summary.append([
            account_name, account_id, title, len(account_rows),
            sum(r["kind"] == "user" for r in account_rows),
            sum(r["kind"] == "serviceid" for r in account_rows),
            sum(r["locked"] for r in account_rows),
            sum(r["disabled"] for r in account_rows),
            sum(bool(r["expires_at"]) for r in account_rows),
        ])
    last = len(sheets) + 1
    summary.append(["TOTAL", "", ""] + [f"=SUM({get_column_letter(i)}2:{get_column_letter(i)}{last})"
                                        for i in range(4, 10)])
    for cell in summary[summary.max_row]:
        cell.font = Font(bold=True)
    for i, w in enumerate([42, 34, 31, 12, 11, 15, 9, 10, 24], 1):
        summary.column_dimensions[get_column_letter(i)].width = w
    summary.freeze_panes = "A2"
    wb.save(path)


def write_output(path, rows):
    ext = os.path.splitext(path)[1].lower()
    if ext == ".xlsx":
        write_xlsx(path, rows)
    elif ext == ".csv":
        with open(path, "w", newline="", encoding="utf-8") as f:
            w = csv.DictWriter(f, fieldnames=COLUMNS)
            w.writeheader()
            # lowercase true/false, as the JSON output and the bash version write them
            w.writerows({k: str(v).lower() if isinstance(v, bool) else v for k, v in r.items()}
                        for r in rows)
    elif ext == ".json":
        with open(path, "w", encoding="utf-8") as f:
            json.dump(rows, f, indent=2)
            f.write("\n")
    else:
        raise Error("--output must end in .xlsx, .csv or .json")


def main():
    parser = argparse.ArgumentParser(
        description="List IBM Cloud API keys created before a cutoff date (read-only).",
        epilog="See the top of this file for requirements and environment variables.")
    parser.add_argument("accounts", nargs="*", metavar="ACCOUNT_ID",
                        help="account IDs (default: the account ibmcloud is targeting)")
    parser.add_argument("--all-accounts", action="store_true",
                        help="every ACTIVE account of `ibmcloud account list`")
    parser.add_argument("--exclude", action="append", default=[], metavar="ACCOUNT_ID",
                        help="leave this account out (repeatable)")
    parser.add_argument("--cutoff", default="2026-12-12", metavar="YYYY-MM-DD",
                        help="list keys created before this date, UTC (default: %(default)s)")
    parser.add_argument("--type", choices=["all", "user", "serviceid"], default="all",
                        help="key owner type (default: all; user includes w3 functional IDs)")
    parser.add_argument("-o", "--output", default="ibmcloud-stale-apikeys.xlsx",
                        help=".xlsx (one sheet per account), .csv or .json (default: %(default)s)")
    args = parser.parse_args()

    try:
        if not re.fullmatch(r"\d{4}-\d{2}-\d{2}", args.cutoff):
            raise Error("--cutoff must be YYYY-MM-DD")
        if args.all_accounts and args.accounts:
            raise Error("--all-accounts cannot be combined with ACCOUNT_ID")
        if args.all_accounts and os.environ.get("IBMCLOUD_TOKEN"):
            raise Error("--all-accounts needs the ibmcloud CLI, not IBMCLOUD_TOKEN")
        if os.path.splitext(args.output)[1].lower() not in (".xlsx", ".csv", ".json"):
            raise Error("--output must end in .xlsx, .csv or .json")
        rows, skipped = collect(args)
        write_output(args.output, rows)
    except Error as e:
        log(f"list_stale_ibmcloud_apikeys: {e}")
        return 2

    if skipped:
        log(f"skipped {len(skipped)} account(s):")
        for account, name, reason in skipped:
            log(f"  {account} ({name}) - {reason}")
    log(f"wrote {len(rows)} keys to {args.output}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
