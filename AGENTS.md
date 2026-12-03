# Agent instructions

## Jira

- Always use the **AISERVICES** project ("AI Services on Power with Spyre") for this repo.
  Do not search other projects (CSOP, PCLOUDAI, LT2) and do not ask which project to use.
- Atlassian site: `ibm-infrastructure.atlassian.net`, cloudId `98bd5c90-533a-4cd3-b8e1-dff9c9d76515`.
  Pass it directly instead of calling `getAccessibleAtlassianResources`.
- Issue types: Epic (10000) and Story (10004). Only a summary is required.
- Create stories under an epic with `additional_fields: {"parent": {"key": "AISERVICES-<n>"}}`.
- Write descriptions in markdown (`contentFormat: "markdown"`): goal, scope, acceptance criteria.
- Search with JQL scoped to the project, for example `project = AISERVICES AND text ~ "..."`.

## Build and test (Go, under `ai-services/`)

- The build tags are `BUILDTAGS` in `ai-services/Makefile`. Read them from the Makefile
  instead of hardcoding them, and use the same tags with `CGO_ENABLED=0` for unit tests and vet
  (run from `ai-services/`):
  - Test: `CGO_ENABLED=0 go test -tags "$(make -s -pn | sed -n 's/^BUILDTAGS := //p')" ./internal/...`
  - Vet: `CGO_ENABLED=0 go vet -tags "$(make -s -pn | sed -n 's/^BUILDTAGS := //p')" ./internal/...`

  Without them the local macOS SDK fails at link time, which is not a code error.
- `make test` in `ai-services/` runs the e2e ginkgo suite, not unit tests. Do not use it for unit tests.

## Git workflow

- Remotes: `upstream` is `IBM/project-ai-services` (source of truth, PRs target its `main`);
  `origin` is the contributor's fork (push branches here). Local `main` may lag, so never branch
  from it; always branch from `upstream/main`.
- One-time setup (avoids `--set-upstream` and repo flags later):
  `git config push.autoSetupRemote true && gh repo set-default IBM/project-ai-services`.
- Start a branch: `git fetch upstream && git switch --no-track -c <branch> upstream/main`.
- Sync with upstream: `git pull --rebase upstream main`.
- Push: `git push` (the fork branch is created and tracked automatically).
  After a rebase or amend use `git push --force-with-lease`, never `--force`.
- Open a PR: `gh pr create --fill` (targets `IBM/project-ai-services` `main` from the fork branch).
- Read review feedback:
  `gh pr view <n> --comments` and `gh api repos/IBM/project-ai-services/pulls/<n>/comments`
  (inline comments are only in the latter).

## Commits

- Sign off every commit (`git commit -s`).
- Keep commits reviewable: one layer or concern per commit, each building on the one before it.
