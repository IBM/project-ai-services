# IBM Cloud API key rotation audit

Lists the IBM Cloud API keys that have not been rotated since a cutoff date (default
`2026-12-12`): keys of users (including w3 functional/application IDs) and of service IDs.

IBM Cloud has no "rotated" timestamp. Rotating a key means creating a new one and deleting the
old one, so a key whose `created_at` is before the cutoff has not been rotated since then.

Both scripts are read-only. IAM never returns the key secret, so the output holds metadata only.

| Script | Output |
|---|---|
| [`list_stale_ibmcloud_apikeys.py`](list_stale_ibmcloud_apikeys.py) | `.xlsx` (one sheet per account plus a `Summary` sheet), `.csv` or `.json` |
| [`list-stale-ibmcloud-apikeys.sh`](list-stale-ibmcloud-apikeys.sh) | table, csv or json on stdout (needs `jq` and `curl`) |

## Prerequisites

- The `ibmcloud` CLI, logged in (`ibmcloud login --sso`) as a user who can view all API keys of
  each account (IAM Identity Service Viewer or Operator, or account administrator).
- Python 3.8+ and `openpyxl` for `.xlsx` output: `pip install openpyxl`.
- To show the owner name and email of user keys the login also needs the Viewer role on the User
  Management service. Without it the keys are still listed, with the owner name empty.

## Generate the workbook for all accounts

```bash
hack/security/list_stale_ibmcloud_apikeys.py --all-accounts -o ibmcloud-stale-apikeys.xlsx
```

This reads every ACTIVE account of `ibmcloud account list`, one at a time, so it takes about
6 minutes for 15 accounts. It prints one line per account on stderr, for example:

```
account 65b64c1f1c29460e8c2e4bbfbd893c2c (Power Cloud): 650 of 655 API keys created before 2026-12-12
```

Accounts the login cannot read (HTTP 403) are skipped with a warning and listed at the end. Leave
out accounts you do not want with `--exclude`, which can be repeated:

```bash
hack/security/list_stale_ibmcloud_apikeys.py --all-accounts \
    --exclude 6efe35b964de46b0924c2e95fe410903 \
    --exclude 5d41d56ee39a4fd89657fcc7f00d41bc \
    -o ibmcloud-stale-apikeys.xlsx
```

The workbook of 2026-12-19 covered these 9 accounts (3,562 keys). Four accounts returned 403 for
this login and K8sOnZ-s390x was left out by hand, so none of them is in the file. The suspended
account `nrs-paver-sandbox` is always skipped.

| Account | Account ID |
|---|---|
| PCLOUD Hypershift | `c265c8cefda241ca9c107adcbbacaa84` |
| Power Cloud | `65b64c1f1c29460e8c2e4bbfbd893c2c` |
| PowerPublicCloudDev | `1fdf5effc3f945688c021cd0a8b45c4d` |
| ISV BlueCloud Request | `108655d3ff9e4489b1c29e83df48623d` |
| PCLOUD Upstream CI | `7cfbd5381a434af7a09289e795840d4e` |
| PCLOUD QE | `bf9f1f230466481b95a99f18739fede9` |
| TIPinfra TIP Infrastructure's Account | `b1949186bd0a43e8bc35d4eec44dd1be` |
| Power Access Cloud | `a96f0101d5ae42e5badd83dcb8046241` |
| K8sOnPower | `efa47ec6fd45473a9e1fd6b7b8363f5c` |

To reproduce exactly that set, name the accounts instead of using `--all-accounts`:

```bash
hack/security/list_stale_ibmcloud_apikeys.py -o ibmcloud-stale-apikeys.xlsx \
    c265c8cefda241ca9c107adcbbacaa84 65b64c1f1c29460e8c2e4bbfbd893c2c \
    1fdf5effc3f945688c021cd0a8b45c4d 108655d3ff9e4489b1c29e83df48623d \
    7cfbd5381a434af7a09289e795840d4e bf9f1f230466481b95a99f18739fede9 \
    b1949186bd0a43e8bc35d4eec44dd1be a96f0101d5ae42e5badd83dcb8046241 \
    efa47ec6fd45473a9e1fd6b7b8363f5c
```

## Options

| Option | Meaning |
|---|---|
| `ACCOUNT_ID ...` | Accounts to read. Default: the account `ibmcloud` currently targets. |
| `--all-accounts` | Every ACTIVE account of `ibmcloud account list`. Cannot be combined with `ACCOUNT_ID`. |
| `--exclude ACCOUNT_ID` | Leave an account out. Repeatable. |
| `--cutoff YYYY-MM-DD` | List keys created before this date, UTC. Default `2026-12-12`; a key created on the cutoff day is not listed. |
| `--type all\|user\|serviceid` | Key owner type. `user` includes w3 functional and application IDs. |
| `-o, --output FILE` | `.xlsx` (default `ibmcloud-stale-apikeys.xlsx`), `.csv` or `.json`. |

The script switches the `ibmcloud` target to each account in turn and puts your original target
back at the end. It exits with code 2 on a usage or API error, and writes no file in that case.

## What is in the workbook

`Summary` has one row per account (stale, user and service ID keys, locked, disabled, and keys with
an expiry date) and a total row. Each account sheet has one row per key, oldest first, with:

`account_id`, `account_name`, `kind` (`user` or `serviceid`), `owner_iam_id`, `owner_name`,
`owner_email`, `name`, `id`, `description`, `created_at`, `created_by`, `modified_at`,
`expires_at`, `last_authn`, `locked`, `disabled`, `leaked`, `action_when_leaked`, `crn`.

Notes on the data:

- `owner_name` and `owner_email` are empty for service ID keys. For those, `created_by` shows who
  created the key. An owner who left the account shows `(not in account)`.
- `last_authn` was empty for every key seen so far, so last use cannot be used to tell whether a
  key is still needed.
- Locked keys cannot be deleted until they are unlocked (`ibmcloud iam api-key-unlock <id> -f`).
- Keys named `cpd-apikey-IBMid-...` with the description "API key created/managed by task
  credentials" are watsonx task credentials. Rotate them from watsonx (Profile and settings, User
  API key), not by deleting them in IAM.

## Other ways to run it

```bash
# one account, as CSV
hack/security/list_stale_ibmcloud_apikeys.py -o keys.csv b1949186bd0a43e8bc35d4eec44dd1be

# service ID keys only, another cutoff
hack/security/list_stale_ibmcloud_apikeys.py --type serviceid --cutoff 2026-11-01 -o svc.xlsx

# the bash version, all accounts as JSON
hack/security/list-stale-ibmcloud-apikeys.sh --all-accounts --format json > keys.json
```

Environment variables: `IBMCLOUD_TOKEN` (an IAM bearer token) replaces the CLI for a single
account, `IAM_ENDPOINT` and `USER_MGMT_ENDPOINT` override the API endpoints.
