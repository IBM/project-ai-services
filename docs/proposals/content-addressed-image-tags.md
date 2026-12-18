# Content-addressed image tags and build-time image resolution

Status: Proposal (design decisions agreed, retention policy open)
Scope: image build/promotion CI, `ai-services` binary and container build, embedded assets

## 1. Problem

Every image has a hand-bumped tag, and that tag is copied by hand into other places.

| Where the tag lives | Example | Count |
|---|---|---|
| Component Makefiles | `services/chatbot/Makefile: TAG?=v0.0.48` | 18 |
| Embedded templates | `ai-services/assets/**/values.yaml: image: icr.io/ai-services-cicd/chatbot-service:v0.0.48` | 59 references in 21 files (includes `opensearch`, which this repo does not build) |
| Go source | `vars.ToolImage = "icr.io/ai-services-cicd/tools:0.18"` | 1 |
| Containerfiles | `FROM icr.io/ai-services-cicd/service-base:v0.0.53` | 7 |
| Consistency checks | `check_makefile_version_bump.py`, `check_image_names.py` (each keeps its own component list) | 2 |

Consequences:

- Every change to an image needs two or more follow-up edits: bump `TAG`, then update every `values.yaml` that references it. A CI job fails the PR if someone forgets.
- Concurrent PRs conflict on the same tag lines.
- The tag says nothing about what is inside the image. Two commits can claim the same version, or a version can be bumped with no content change.

## 2. Goals and non-goals

Goals:

1. No one edits a `TAG` or an image reference in `assets/` when changing an image or building the binary.
2. Every image built from this repo is tagged by the content of its folder (and declared dependencies).
3. An unchanged image is not rebuilt and not re-pushed.
4. The `ai-services` binary and container always embed the exact image tags that match the source it was built from.
5. The source tree in git is never modified by a build (no generated commits, no dirty working tree).

Non-goals:

- Third-party images that this repo does not build (`opensearch`, `vllm-ppc64le`, `tritonserver`) stay pinned as they are.
- Upstream software versions inside Containerfiles (postgres, caddy, litellm, vllm) are unchanged.
- Changing the registry layout, signing, or the promotion mechanics beyond what is stated here.

## 3. Design overview

```mermaid
flowchart TD
    subgraph git["Git (source of truth, never rewritten by builds)"]
        M["hack/images.yaml<br/>image manifest"]
        V["assets/**/values.yaml<br/>image: registry/name (no tag)"]
        C["component folders<br/>services/*, ui/*, images/*, mcp, ai-services"]
    end

    M --> T["hack/image-tags.sh<br/>compute tag per image"]
    C --> T
    T --> TAGS["image-tags.json<br/>{ name: branch-xxxxxxxxxxxx }"]

    TAGS --> CI["CI: build and publish<br/>skip if tag exists"]
    CI --> REG[("Registry<br/>icr.io/ai-services-cicd")]

    TAGS --> OV["hack/make-overlay.sh<br/>render tagged values.yaml into a temp dir"]
    V --> OV
    OV --> OJ["overlay.json"]

    OJ --> GB["go build -overlay overlay.json<br/>-ldflags -X vars.ToolImage=..."]
    GB --> BIN["ai-services binary<br/>and ai-services image"]
    REG -. "verify every tag exists" .-> GB
```

Key idea: the tag is a pure function of the git content. CI (when publishing) and the binary build (when embedding) both call the same script, so they cannot disagree. The tag never has to be written into a file in the repository.

## 4. Component 1: the image manifest

One file, `hack/images.yaml`, replaces the two component lists in the Python scripts.

```yaml
registry: icr.io/ai-services-cicd
images:
  service-base:
    context: images/service-base
    containerfile: Containerfile

  chatbot-service:
    context: services
    containerfile: chatbot/Containerfile
    inputs:                       # folders that affect the image content
      - services/chatbot
      - services/common
    base: service-base            # resolved tag is passed as BASE_IMAGE build arg
    values:                       # where the binary embeds this image
      - {file: ai-services/assets/services/chat/podman/values.yaml,    key: backend.image}
      - {file: ai-services/assets/services/chat/openshift/values.yaml, key: backend.image}

  ai-services:
    context: ai-services
    inputs: [ai-services]
    embeds: all-owned-images      # tag also depends on every image it embeds
    values: [ ... ]               # backend / worker entries
```

`inputs` are repository folders. Third-party pinned images are not listed.

## 5. Component 2: tag computation

### 5.1 Tag format

`<branch>-<first 12 hex chars of H>`, for example `main-3f2a9c1d7e4b` or `release-1.0-3f2a9c1d7e4b`.

- `<branch>` is the branch the image was built on, sanitised the same way the existing workflow does (`/` becomes `-`) and also lower-cased and truncated to 40 characters so the whole tag stays valid (`[A-Za-z0-9_.-]`, must not start with `.` or `-`). For pull requests it is the PR head branch (`GITHUB_HEAD_REF`), for pushes it is `GITHUB_REF_NAME`.
- `H` is the content hash described below. It does not contain the branch.

### 5.2 Input to the hash

Git tree hashes (`git rev-parse HEAD:<folder>`) are used instead of commit SHAs. A tree hash depends only on content, so rebases, squash merges, empty commits and commits that touch other folders do not change it.

```mermaid
flowchart LR
    subgraph H["H(chatbot-service)"]
        A["tree(services/chatbot)"]
        B["tree(services/common)"]
        C["H(service-base)"]
        D["Containerfile build-arg values"]
    end
    A --> HASH(["sha256, first 12 hex"])
    B --> HASH
    C --> HASH
    D --> HASH
    HASH --> TAG["tag = branch-H"]
```

The branch is deliberately left out of `H`, and parent images contribute their `H`, not their full tag. Otherwise the same content built on a PR branch and on `main` would hash differently all the way up the dependency chain.

### 5.3 Branch prefix and tag lookup

Because the branch is part of the tag, identical content built on two branches has two tags (`feature-x-3f2a…` and `main-3f2a…`). Both point to equivalent images, but a build must still be able to find the image that already exists. Resolution therefore tries candidates in order and uses the first one that exists in the registry:

```mermaid
flowchart TD
    S["need image for H"] --> C1{"current-branch-H<br/>exists?"}
    C1 -- yes --> USE["use it"]
    C1 -- no --> C2{"base-branch-H exists?<br/>(PR target: main or release-N)"}
    C2 -- yes --> USE
    C2 -- no --> C3{"main-H exists?"}
    C3 -- yes --> USE
    C3 -- no --> NONE["not found"]
    NONE --> B["CI: build and push current-branch-H"]
    NONE --> F["binary build: fail with the missing image name"]
```

- **CI on a PR:** if any candidate exists, the image is not rebuilt. A PR that touches only `ai-services` reuses the existing `main-<H>` service images and builds just `feature-x-<H>` for `ai-services` itself.
- **CI on `main` / `release-*`:** only `<this-branch>-<H>` counts as existing. The PR built `feature-x-<H>`, so the first push to `main` after a merge builds `main-<H>` for every image the PR changed. To avoid that rebuild, CI can instead copy the PR tag with `skopeo copy` when `feature-x-<H>` exists. That needs the PR branch name, which is not known after a squash merge, so it is left as an optional optimisation.
- **Binary build:** the embedded reference is the candidate that was found, so `values.yaml` can name `main-…` for one image and `feature-x-…` for another in the same binary.
- **Releases:** a `v*` tag push has no branch. The candidate list is `release-<N>` (derived from the tag), then `main`.
- **Retention:** branch-prefixed tags make it easy to garbage-collect PR branch images by prefix. The registry cleanup policy must keep `main-*` and `release-*` tags.

### 5.4 Dependency graph

```mermaid
flowchart TD
    SB[service-base] --> CB[chatbot-service]
    SB --> DG[digitize-service]
    SB --> EX[extract-service]
    SB --> FC[forecast-service]
    SB --> SM[similarity-service]
    SB --> SU[summarize-service]
    SB --> TR[translate-service]
    COM[services/common] --> CB
    COM --> DG
    COM --> EX
    COM --> SM
    COM --> SU
    COM --> TR

    CB --> AIS
    DG --> AIS
    EX --> AIS
    FC --> AIS
    SM --> AIS
    SU --> AIS
    TR --> AIS
    CUI[chatbot-ui] --> AIS
    DUI[digitize-ui] --> AIS
    CAT[catalog-ui] --> AIS
    MCP[ai-services-mcp] --> AIS
    PG[postgres] --> AIS
    CAD[caddy] --> AIS
    LL[litellm] --> AIS
    VR[vllm-rocm] --> AIS
    TL[tools] --> AIS
    AIS["ai-services<br/>(binary + container)"]
```

Rules:

- A node's tag depends on its own folder plus the tags of its parents, so a `service-base` change cascades to every service, and any embedded image change cascades to `ai-services`.
- `ai-services` embeds references to the others. Its tag therefore includes the resolved tags of every owned image its assets reference. This guarantees a new `ai-services` image whenever any embedded reference would change.
- There is no cycle. The hash input for `ai-services` is the pristine git tree (where `values.yaml` has no tag) plus the other images' tags. Its own tag is excluded and is injected into the embedded files afterwards.

### 5.5 Dirty working trees (local builds)

`image-tags.sh` checks `git status --porcelain` for each input folder. If a folder is dirty, the tag becomes `<branch>-<hash>-dirty` computed from the working-tree contents. That tag is never in the registry, so:

- `make bin` fails with a clear message ("component X has local changes; build it locally with `make build` or commit first"), or
- with `ALLOW_DIRTY=1` it falls back to the `main-<H>` candidate, or to the moving `main` tag if none exists.

CI always runs on clean checkouts.

## 6. Component 3: CI build and publish

### 6.1 Flow

```mermaid
sequenceDiagram
    autonumber
    participant Dev as PR / push
    participant CI as GitHub Actions
    participant Tags as hack/image-tags.sh
    participant Reg as icr.io/ai-services-cicd

    Dev->>CI: push / pull_request
    CI->>Tags: compute tags for changed images
    Tags-->>CI: image-tags.json
    loop for each image in dependency order
        CI->>Reg: skopeo inspect image:branch-H (then base-branch-H, main-H on PRs)
        alt tag exists
            Reg-->>CI: manifest found
            CI->>CI: skip build and push
        else tag missing
            CI->>CI: make build TAG=branch-H BASE_IMAGE=...
            CI->>Reg: push image:branch-H
            CI->>Reg: push image:BRANCH_TAG (main / release-N only)
        end
    end
    CI->>CI: build ai-services binary with overlay
```

### 6.2 Changes to `build-and-publish-image.yml`

- New first step: compute the tag and check the registry. Output `exists=true|false`.
- Build and push steps get `if: steps.check.outputs.exists == 'false'`.
- Push `image:<branch>-<H>` for every run where secrets are available (push events and same-repo PRs). Fork PRs keep the current behaviour (build only, no push).
- Keep the moving `BRANCH_TAG` push (`main`, `release-N`, no hash) on `main` and `release-*`. It is the dev fallback described in section 8.
- Remove the push of the old semver tag.

### 6.3 Build order

Per-component workflows can keep their `paths:` filters as a cost optimisation, but ordering matters because `service-base` must exist before dependent services build. Two options:

| Option | Description | Trade-off |
|---|---|---|
| A (recommended) | One orchestrator workflow with jobs ordered by `needs:`: `tags` → `service-base` → `services, ui, images` (matrix) → `ai-services` | Simple ordering. Single place to maintain |
| B | Keep per-component workflows, make dependents wait on the base image existing | More moving parts, race conditions |

The existing `scanner.yml` workflow builds the image again to scan it. It should build with the same tag logic so scans test the exact published content.

### 6.4 Containerfile changes

```dockerfile
ARG BASE_IMAGE
FROM ${BASE_IMAGE}
```

Make passes `--build-arg BASE_IMAGE=$(registry)/service-base:$(tag)`. Local default (when unset): the moving `main` tag of `service-base`.

### 6.5 Makefile changes

Each component Makefile keeps `IMAGE=` and drops `TAG?=`. Shared logic moves into one include:

```makefile
# hack/image-tag.mk
TAG ?= $(shell $(REPO_ROOT)/hack/image-tags.sh --image $(IMAGE))
```

`make image-tag` stays and prints the computed tag, so the PR-preview Jenkinsfile keeps working unchanged. `TAG=...` on the command line still overrides it.

## 7. Component 4: resolving images at binary build time

### 7.1 Why an overlay

The embedded `values.yaml` files are read in many places (`catalog.go`, `templates/embed.go`, the bundle validators). Patching each reader in Go would be invasive. Rewriting the files in place would dirty the working tree. `go build -overlay` substitutes file contents at compile time and leaves the source untouched.

Spike result (done while writing this plan): with Go 1.25.5, `go build -trimpath -overlay overlay.json` embedded the replaced content for a `//go:embed` file, and the source file on disk was unchanged. The project uses Go 1.26.x, and `-overlay` has existed since Go 1.16.

### 7.2 Flow

```mermaid
flowchart TD
    S1["1. image-tags.sh<br/>writes image-tags.json"] --> S2
    S2["2. verify each tag exists in registry<br/>(skopeo inspect)"] -->|"any missing"| FAIL["fail build with list of missing images"]
    S2 -->|"all present"| S3
    S3["3. make-overlay.sh<br/>for each values.yaml in manifest:<br/>set image = registry/name:tag<br/>write to $TMP/..."] --> S4
    S4["4. emit overlay.json<br/>{Replace: {abs/source/values.yaml: $TMP/values.yaml}}"] --> S5
    S5["5. go build -overlay overlay.json<br/>-ldflags -X vars.ToolImage=registry/tools:tag"] --> OUT["bin/ai-services-OS-ARCH"]
```

### 7.3 Two scripts, so the container build can reuse them

Splitting avoids needing `.git` inside the container build:

| Script | Needs git | Needs registry | Input | Output |
|---|---|---|---|---|
| `hack/image-tags.sh` | yes | no | repo + manifest | `image-tags.json` |
| `hack/make-overlay.sh` | no | no | `image-tags.json` + manifest + source tree | `overlay.json` + temp files |
| registry check (`skopeo inspect`) | no | yes | `image-tags.json` | exit code |

For the `ai-services` container image, CI runs `image-tags.sh` and the registry check on the host, copies `image-tags.json` into the build context, and the Containerfile runs `make-overlay.sh` with absolute container paths before `go build`. This avoids duplicating logic in the Containerfile.

### 7.4 Makefile targets

| Target | Behaviour |
|---|---|
| `make bin`, `binary`, `binaries` | run the full chain above (default `IMAGE_RESOLVE=true`) |
| `make bin IMAGE_RESOLVE=false` | plain `go build`, embedded images stay untagged (dev only) |
| `make bin ALLOW_DIRTY=1` | dirty components fall back to the `main-<H>` candidate, or the moving `main` tag |
| `make resolve-images` | print the resolved image table, no build |

`release.yml` already calls `make binaries`, so it picks this up with no workflow change other than registry credentials for the verification step.

### 7.5 Go change

`vars.ToolImage` becomes `"icr.io/ai-services-cicd/tools"` and the tag is injected with `-X`. A tiny helper (`vars.ToolImage` stays a string, so the six `--tool-image` flags and e2e usage do not change).

## 8. What an unresolved (plain `go build` / `go run`) build does

An untagged reference is pulled as `:latest`, which this repo never pushes. Options:

| Option | Behaviour | Recommendation |
|---|---|---|
| a | Plain `go build` is unsupported for anything that deploys. Document that `make bin` is required | cheap, but easy to trip over |
| b | CI also pushes a moving `:main` tag (already done as `BRANCH_TAG`). Untagged references in the binary are normalised to `:main` at read time in `templates/embed.go` and `catalog.go` | safe default, small Go change in 2 to 3 readers |

Decided: (b). Release builds always resolve (and fail if they cannot), so `:main` only ever appears in developer builds.

## 9. Release and promotion

```mermaid
sequenceDiagram
    autonumber
    participant Rel as v* tag push
    participant GH as release.yml
    participant Tags as image-tags.sh
    participant CICD as icr.io/ai-services-cicd
    participant Prod as icr.io/ai-services

    Rel->>GH: tag pushed
    GH->>Tags: compute tags (clean checkout)
    GH->>CICD: verify all tags exist (release-N-H, then main-H)
    GH->>GH: make binaries (overlay uses CICD tags)
    Note over GH,Prod: promotion (existing hack/promote-images.sh)
    loop each owned image
        GH->>Prod: promote-images.sh -s CICD/img:<found-tag> -d PROD/img:<found-tag>
    end
    GH->>GH: attach binaries to draft release
```

- Promotion keeps its existing signature copying, and it moves from `name:semver` to `name:<branch>-<H>`. The promoted tag is immutable, so `--on-conflict fail` is safe: if it already exists with the same digest it can be treated as success.
- For release binaries, the overlay registry switches to the production registry. One variable: `IMAGE_REGISTRY`.
- Human-readable release tags (`v1.2.0`) can be applied to the same digests at promotion time as additional tags if wanted. They are not required for deployment.

## 10. Checks that replace the Python scripts

Delete `check_makefile_version_bump.py` and `check_image_names.py`. Replace them with one lint step (`hack/lint-images.sh`) that fails the PR if:

- a `values.yaml` listed in the manifest has a tag on an owned image (`image: …/name:tag`),
- a component Makefile defines `TAG?=` with a literal value,
- a Containerfile has a hardcoded `FROM icr.io/ai-services-cicd/...`,
- an owned image referenced in `assets/` is missing from the manifest,
- a manifest entry points to a folder or `values.yaml` key that does not exist.

The `bump-image-version.yml` workflow is reduced to calling this lint and a dry run of `image-tags.sh`.

## 11. Files affected

| Area | Files | Change |
|---|---|---|
| New | `hack/images.yaml`, `hack/image-tags.sh`, `hack/make-overlay.sh`, `hack/image-tag.mk`, `hack/lint-images.sh` | add |
| CI | `build-and-publish-image.yml`, `scanner.yml`, `release.yml`, `bump-image-version.yml`, the per-component image workflows | skip-if-exists, content-tag push, orchestrator, lint |
| Python checks | `check_makefile_version_bump.py`, `check_image_names.py` | delete |
| Makefiles | 18 component Makefiles, `services/Makefile`, `ai-services/Makefile`, `ai-services/tests/e2e/cli/Makefile` | drop `TAG`, include `image-tag.mk`, resolve step |
| Containerfiles | 7 service Containerfiles | `ARG BASE_IMAGE` |
| Assets | 21 `values.yaml` files | drop tags on owned images |
| Go | `vars/var.go`, `templates/embed.go`, `catalog/catalog.go` (fallback only) | `ToolImage` untagged, optional `:main` normalisation |
| Jenkins | `hack/cicd/pr-preview/Jenkinsfile`, `signature-pipelines/*`, `security-scan/*` | use computed tags instead of `yq` rewrites |
| Docs | `Release-Guide.md`, `CONTRIBUTING.md`, `INSTALLATION.md` | document the new flow |

## 12. Rollout

Each phase is independently mergeable and keeps the old flow working until phase 5.

```mermaid
flowchart LR
    P0["Phase 0<br/>Spike: overlay + embed<br/>(done)"] --> P1
    P1["Phase 1<br/>Manifest + image-tags.sh<br/>+ lint (report only)"] --> P2
    P2["Phase 2<br/>CI: branch-H tags + skip-if-exists<br/>(alongside old tags)"] --> P3
    P3["Phase 3<br/>Resolver + overlay in<br/>make bin / binaries"] --> P4
    P4["Phase 4<br/>Containerfile BASE_IMAGE<br/>+ ai-services container resolve"] --> P5
    P5["Phase 5<br/>Cutover: remove TAGs, strip values.yaml,<br/>delete Python checks, lint enforced"] --> P6
    P6["Phase 6<br/>Release + promotion by content tag<br/>Jenkins pipelines updated"]
```

| Phase | Deliverable | Exit criteria |
|---|---|---|
| 1 | Manifest, `image-tags.sh`, lint in warn-only mode | tags are stable across rebase and unrelated commits (test) |
| 2 | CI publishes `<branch>-<H>` next to current tags, skips existing | second run of an unchanged image does no build or push |
| 3 | `make binaries` produces a binary whose embedded values show `<branch>-<H>` tags | `ai-services` run prints content-tagged images. `git status` is clean after the build |
| 4 | Services build from `BASE_IMAGE`. `ai-services` container uses `image-tags.json` | base-image change rebuilds dependents only |
| 5 | Cutover PR (large but mechanical) | no `TAG` literals or tagged owned images anywhere. Lint enforced |
| 6 | Release uses the new flow, promotion by content tag | a release candidate deploys end to end on Podman and OpenShift |

## 13. Test plan

| Test | How |
|---|---|
| Tag stability | change an unrelated folder, rebase, squash: tags for untouched images stay equal |
| Tag sensitivity | change one file in `services/common`: only services plus `ai-services` tags change |
| Base cascade | change `images/service-base`: all 7 services and `ai-services` change, UIs do not |
| Skip-if-exists | re-run CI on the same commit: no build, no push |
| Branch reuse | PR changing only `ai-services`: service images resolve to existing `main-<H>`, only `ai-services` is built |
| Tag validity | branch names with `/`, uppercase, or over 40 chars produce valid tags |
| Overlay correctness | unit test: run the binary's template loader and assert every owned image has a `<branch>-<H>` tag and every pinned third-party image is unchanged |
| Clean tree | `git status --porcelain` is empty after `make binaries` |
| Missing tag | delete a tag in a test registry: build fails and names the missing image |
| Dirty tree | edit a service locally: build fails with the explicit message, `ALLOW_DIRTY=1` falls back |
| Unit tests | existing `go test` and `go vet` with BUILDTAGS from the Makefile pass unchanged |

## 14. Risks and mitigations

| Risk | Mitigation |
|---|---|
| Manifest drifts from reality (new image forgotten) | lint step cross-checks `assets/` references against the manifest |
| Registry outage blocks binary builds | verification can be skipped with `VERIFY_IMAGES=false` for local use. It is never skipped in release |
| Same content gets one tag per branch, so the registry grows faster | lookup reuses `main-<H>`, a cleanup policy deletes PR-branch tags by prefix and keeps `main-*` and `release-*` |
| Cascading rebuilds are expensive (a `service-base` change rebuilds all) | acceptable and correct. Previously this was a manual and error-prone cascade. Scanning stays per image |
| `ai-services` tag changes on any embedded image change | intended. It is what removes stale references |
| Overlay paths must be absolute and are sensitive to `-trimpath` | covered by the spike. `make-overlay.sh` always writes absolute paths |
| Tools reading `values.yaml` directly from git (e.g. docs, Tilt, BYOS examples) see untagged images | Tiltfiles already build local images. BYOS docs get a note. The manifest provides a lookup table |
| Dirty or non-git builds (tarball source) | `ALLOW_DIRTY` fallback and the moving `:main` default in section 8 |

## 15. Decisions

Decided:

1. Tag format: `<branch>-<12 hex of H>` (section 5.1).
2. Fallback for unresolved builds (plain `go build` / `go run`): option (b). The moving `:main` tag is used, and untagged references are normalised to `:main` when the embedded values are read. Release builds always resolve and never fall back.
3. CI shape: a single orchestrator workflow with ordered jobs (option A in section 6.3).
4. PR-preview Jenkins consumes the published content tags instead of building locally and rewriting with `yq`.
5. Promotion also applies a human-readable `vX.Y.Z` tag as an alias to the same digest. It is applied at promotion only and is not used for deployment.

Still open:

- Retention for PR-branch tags. Recommended: a registry cleanup policy that prunes by branch prefix and keeps `main-*` and `release-*`. How long to keep PR-branch tags is not decided.
