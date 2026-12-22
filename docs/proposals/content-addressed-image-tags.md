# Content-addressed image tags and build-time image resolution

Status: Implemented (retention policy for PR-branch tags still open). Section 16 lists where the implementation differs from the first draft below.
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
external: [opensearch]            # referenced from assets, not built here, keeps its pinned tag
images:
  service-base:
    dir: images/service-base

  chatbot-service:
    dir: services/chatbot
    context: services
    containerfile: chatbot/Containerfile
    inputs: [services/chatbot, services/common]   # folders that affect the image content
    base: service-base            # its hash is folded in, and its tag is passed as BASE_IMAGE

  tools:
    dir: images/tools
    platforms:                    # one CI job per entry, then a manifest list
      - {arch: ppc64le, runner: ubuntu-24.04-ppc64le-p10}
      - {arch: amd64, runner: ubuntu-24.04}

  ai-services:
    dir: ai-services
    embeds: true                  # also depends on every other image it embeds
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
- **CI on `main` / `release-*`:** only `<this-branch>-<H>` counts as existing. The PR built `feature-x-<H>`, so the first push to `main` after a merge has no `main-<H>`. CI does not rebuild: the planner (`hack/ci/plan-images.sh`) looks the content up under any branch (`--any-branch`), and `hack/ci/retag-images.sh` copies it to `main-<H>` with `skopeo copy --all`, which keeps the digest. The PR branch name is not needed, because the lookup is by `H`. `ai-services` is the exception: it embeds branch-specific tags, so it is rebuilt on `main`.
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

- `make bin` fails and names the image ("no image found … Push the branch so CI builds them, or use IMAGE_FALLBACK=main"), or
- with `IMAGE_FALLBACK=main` it uses the moving `main` tag for every image that is not in the registry.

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

### 6.2 Workflows

- `.github/workflows/images.yml` is the orchestrator. Its `plan` job runs `hack/ci/plan-images.sh`, which resolves every image against the registry and emits the actions and job matrices. The later jobs run only what the plan lists.
- `build-and-publish-image.yml` is the reusable build job. It takes `branch` and `push`, installs the tools (`hack/ci/setup-tools.sh`), runs `make build` and `make push` with `IMAGE_BRANCH`, and pushes `<branch>-<H>`.
- Pull requests from forks have no secrets, and `icr.io/ai-services-cicd` is private (it answers 401 to anonymous reads), so there is nothing to compare with and nothing to push. They still test the change: `plan-images.sh --offline` selects the images whose input folders have files in the change (`git diff BASE...HEAD`), plus the images built on a changed base image. Those are built once each (first platform) and scanned in their own build job, so a multi-GiB image never goes through artifact storage (moving the 16 GiB `vllm-rocm` image through it took about 40 minutes). `service-base` is built first when a service is selected, and is the only image saved as an artifact: the services are built on it from there instead of the registry. `ai-services` builds with `IMAGE_RESOLVE=false`, so it embeds the `:main` default. Nothing is pushed, and the multi-arch manifest and the moving tags are skipped.
- The old semver tag push is gone. The moving tag (`main`, `release-N`) is updated by the `moving-tags` job, from the plan, only after every image of the run exists.
- `scanner.yml` (via the shared `.github/actions/scan-image` action, which the offline build jobs use too) pulls the image the run pushed (or `:main` for the scheduled scan) instead of building it again.
- `ui-checks.yml` keeps the UI `format` and `lint` jobs that lived in the per-component UI workflows. `image-lint.yml` runs `hack/lint-images.sh --strict` and `hack/tests/images_test.sh`.

### 6.3 Build order

Per-component workflows can keep their `paths:` filters as a cost optimisation, but ordering matters because `service-base` must exist before dependent services build. Two options:

| Option | Description | Trade-off |
|---|---|---|
| A (chosen) | One orchestrator workflow with jobs ordered by `needs:`: `plan` → `copy` → `base` (service-base) → `build` (matrix) → `tools-manifest` → `ai-services` → `moving-tags` → `scan` | Simple ordering. Single place to maintain |
| B | Keep per-component workflows, make dependents wait on the base image existing | More moving parts, race conditions |

The multi-arch `tools` image is built once per platform listed in `hack/images.yaml` (`<tag>-<arch>`), then `make manifest` publishes the manifest list under the plain tag.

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

`make image-tag` stays and prints the computed tag. `TAG=...` on the command line still overrides it. `IMAGE_BRANCH` sets the branch prefix when the checkout has no branch (a release tag, a detached head).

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

In practice the lookup and the overlay are produced by `hack/resolve-images.sh` (tags plus registry check, writes `resolved.json`) and `hack/make-overlay.sh`. For the `ai-services` container image, `make build` runs both on the host and writes the overlay to `ai-services/.overlay` (gitignored), which is part of the build context. The Containerfile only runs `go build -overlay`, so it needs neither git nor registry access.

### 7.4 Makefile targets

| Target | Behaviour |
|---|---|
| `make bin`, `binary`, `binaries`, `build` | resolve every image (`resolve-images` target), write the overlay, then build |
| `... IMAGE_RESOLVE=false` | plain `go build`, no registry access. Embedded images are untagged and read as `:main` at run time |
| `... IMAGE_FALLBACK=main` | use the moving `:main` tag for images not in the registry yet (local builds of unpushed changes) |
| `... IMAGE_BRANCH=<branch>`, `IMAGE_CANDIDATES=a,b` | branch prefixes to try, in order. Default: current branch, PR base, `main` |
| `... IMAGE_ANY_BRANCH=true` | accept the right content under any branch prefix (PR preview) |
| `... IMAGE_ALLOW_MISSING=` | fail when `ai-services` itself is not found. By default it may be missing, since it is the image being built (releases clear it) |

`release.yml` runs `make binaries` with `IMAGE_BRANCH=release-<N>`, `IMAGE_CANDIDATES=release-<N>,main` and `IMAGE_ALLOW_MISSING=` and registry credentials, so a missing image fails the release build.

### 7.5 Go change

`vars.ToolImage` defaults to `icr.io/ai-services-cicd/tools:main` and the resolved reference is injected with `-X`. It stays a string, so the `--tool-image` flags and e2e usage do not change. `utils.DefaultImageTags` adds `:main` to untagged owned images when the three embedded `values.yaml` readers load them (`catalog.go`, `templates/embed.go`, `catalog/utils/common.go`).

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
    participant CICD as icr.io/ai-services-cicd
    participant Sign as Jenkins signature pipeline
    participant Prom as hack/promote-release.sh
    participant Prod as icr.io/ai-services

    Rel->>GH: tag pushed (v0.5.0)
    GH->>CICD: resolve every image: release-0.5-H, then main-H
    GH->>GH: make binaries (overlay uses the found tags). Missing image fails the build
    Sign->>CICD: resolve the same images, cosign sign them (no rebuild)
    Prom->>CICD: resolve the same images
    loop each owned image
        Prom->>Prod: promote-images.sh: copy image + signature as release-0.5-H
        Prom->>Prod: copy release-0.5-H to v0.5.0 (same digest)
    end
```

- `hack/ci/release-branch.sh` maps `v0.5.0` and `v0.5.0-rc.4` to `release-0.5`.
- The signing pipeline no longer rebuilds images with the version as tag. It resolves the release's images by content and signs those, so the signed image is the one the binary embeds.
- `hack/promote-release.sh` wraps `promote-images.sh` (signature copy included). A tag that already has the same digest is skipped. A tag with a different digest is an error, so `--on-conflict fail` stays safe.
- The `vX.Y.Z` alias is applied at promotion only. Deployments use the content tag.
- opensearch is not built here. It is signed from its pinned reference.

## 10. Checks that replace the Python scripts

Delete `check_makefile_version_bump.py` and `check_image_names.py`. Replace them with one lint step (`hack/lint-images.sh`) that fails the PR if:

- a `values.yaml` listed in the manifest has a tag on an owned image (`image: …/name:tag`),
- a component Makefile defines `TAG?=` with a literal value,
- a Containerfile has a hardcoded `FROM icr.io/ai-services-cicd/...`,
- an owned image referenced in `assets/` is missing from the manifest,
- a manifest entry points to a folder or `values.yaml` key that does not exist.

`bump-image-version.yml` is replaced by `image-lint.yml`, which runs `hack/lint-images.sh --strict` and `hack/tests/images_test.sh`.

## 11. Files affected

| Area | Files | Change |
|---|---|---|
| New scripts | `hack/images.yaml`, `image-tags.sh`, `resolve-images.sh`, `make-overlay.sh`, `image-tag.mk`, `lint-images.sh`, `promote-release.sh` | add |
| New CI scripts | `hack/ci/setup-tools.sh`, `plan-images.sh`, `retag-images.sh`, `release-branch.sh` | add |
| Tests | `hack/tests/images_test.sh`, `hack/tests/fake-skopeo` | add (fake registry, no network) |
| CI | `images.yml`, `image-lint.yml`, `ui-checks.yml` | add |
| CI | `build-and-publish-image.yml`, `scanner.yml`, `image-scanner.yml`, `release.yml`, `go-checks.yml` | rewritten or adapted |
| CI | 18 per-component image workflows, `bump-image-version.yml` | delete |
| Python checks | `check_makefile_version_bump.py`, `check_image_names.py` | delete |
| Makefiles | 18 component Makefiles, `services/Makefile`, `ai-services/Makefile` | drop `TAG`, include `image-tag.mk`, resolve step |
| Containerfiles | 7 service Containerfiles, `ai-services/Containerfile` | `ARG BASE_IMAGE`, overlay from build context |
| Assets | 19 `values.yaml` files (57 references) | drop tags on owned images. opensearch keeps its pin |
| Go | `utils/image.go`, `vars/var.go`, `catalog/catalog.go`, `cli/templates/embed.go`, `catalog/utils/common.go` | `:main` default for untagged images |
| Jenkins | `signature-pipelines/*`, `pr-preview/Jenkinsfile` | resolve by content, no rebuild, no `yq` rewrite |
| Docs | `Release-Guide.md`, `CONTRIBUTING.md`, `aiservices-podman-dev-guide.md` | document the new flow |

## 12. Rollout

The phases below are the commit layers of the implementation, in order. They were delivered together on one branch rather than as separate PRs.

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

`hack/tests/images_test.sh` runs against a fake skopeo and needs no network. It covers:

| Test | Where |
|---|---|
| Tag stability and sanitisation (branch is not part of `H`, 40 character limit, valid characters) | `image-tags.sh` |
| Base cascade (`service-base` hash is folded into every service) | `image-tags.sh` |
| Lookup order, `--any-branch`, `--fallback main\|plan`, `--allow-missing` | `resolve-images.sh` |
| A registry error aborts (exit 2) instead of being read as "missing" | `resolve-images.sh` |
| Overlay: source assets untouched, owned images tagged, `ai-services` is not confused with `ai-services-mcp`, opensearch pinned, missing image is an error | `make-overlay.sh` |
| Empty registry builds everything, a PR with all images on `main` builds nothing, one changed image builds only that image, fork PR pushes nothing | `plan-images.sh` |
| Push to `main` copies the PR images to `main-<H>` without rebuilding and rebuilds only `ai-services` | `plan-images.sh`, `retag-images.sh` |
| Copy and moving phases keep the digest, are idempotent, `--dry-run` changes nothing, a missing source fails | `retag-images.sh` |
| Release branch derivation, promotion by content tag plus alias, repeat is a no-op, a different digest is refused, a missing image refuses the release | `release-branch.sh`, `promote-release.sh` |

Also run: `hack/lint-images.sh --strict`, `go vet` and `go test ./internal/...` with the Makefile BUILDTAGS (see `AGENTS.md`), `actionlint` on the workflows, and `bash -n` on the scripts. `utils/image_test.go` covers the `:main` default for untagged images.

Not covered by the automated tests, to verify on the first real run: the registry cleanup policy, the Jenkins pipelines, and an end-to-end deploy of a release candidate on Podman and OpenShift.

## 14. Risks and mitigations

| Risk | Mitigation |
|---|---|
| Manifest drifts from reality (new image forgotten) | lint step cross-checks `assets/` references against the manifest |
| Registry outage blocks binary builds | `IMAGE_RESOLVE=false` builds without the registry for local use. Release builds always resolve. An outage is never read as "missing": only a "manifest unknown" answer is |
| Same content gets one tag per branch, so the registry grows faster | lookup reuses `main-<H>`, a cleanup policy deletes PR-branch tags by prefix and keeps `main-*` and `release-*` |
| Cascading rebuilds are expensive (a `service-base` change rebuilds all) | acceptable and correct. Previously this was a manual and error-prone cascade. Scanning stays per image |
| `ai-services` tag changes on any embedded image change | intended. It is what removes stale references |
| Overlay paths must be absolute and are sensitive to `-trimpath` | covered by the spike. `make-overlay.sh` always writes absolute paths |
| Tools reading `values.yaml` directly from git (e.g. docs, Tilt, BYOS examples) see untagged images | Tiltfiles already build local images. BYOS docs get a note. The manifest provides a lookup table |
| Dirty or non-git builds (tarball source) | `IMAGE_FALLBACK=main`, `IMAGE_RESOLVE=false` and the moving `:main` default in section 8 |

## 15. Decisions

Decided:

1. Tag format: `<branch>-<12 hex of H>` (section 5.1).
2. Fallback for unresolved builds (plain `go build` / `go run`): option (b). The moving `:main` tag is used, and untagged references are normalised to `:main` when the embedded values are read. Release builds always resolve and never fall back.
3. CI shape: a single orchestrator workflow with ordered jobs (option A in section 6.3).
4. PR-preview Jenkins consumes the published content tags instead of building locally and rewriting with `yq`.
5. Promotion also applies a human-readable `vX.Y.Z` tag as an alias to the same digest. It is applied at promotion only and is not used for deployment.

Also decided: the `copy` and `moving` retag phases (section 5.3), the candidate list with `--any-branch`, and rebuilding `ai-services` on every push instead of copying it.

Still open:

- Retention for PR-branch tags. Recommended: a registry cleanup policy that prunes by branch prefix and keeps `main-*` and `release-*`. How long to keep PR-branch tags is not decided.

## 16. As implemented: differences from the first draft

- The manifest uses `dir`, `context`, `containerfile`, `inputs`, `base`, `embeds` and `platforms`. There is no `values:` list: `make-overlay.sh` rewrites every owned image found in the `values.yaml` files under `ai-services/assets`, except the external ones (opensearch).
- `hack/resolve-images.sh` does the registry lookup and `hack/ci/plan-images.sh` turns it into the build plan. Neither existed in the draft, which had a single `image-tags.sh` plus an inline check.
- `hack/image-tags.sh` prints a JSON map by name (not an array) with `tag`, `hash`, `branch`, `dirty` and `ref`.
- A folder with uncommitted changes gets a `-dirty` tag. There is no `ALLOW_DIRTY`. Use `IMAGE_FALLBACK=main`.
- CI retags instead of rebuilding after a merge (`copy` phase), and moves the moving tag last (`moving` phase), so `main` never points at a partial set.
- `ai-services` is rebuilt on every push, because it embeds branch-specific tags. Its tag carries the branch it was built on, and the promoted tag carries the release branch.
- The Jenkins signature pipeline resolves instead of rebuilding. The PR preview resolves with `IMAGE_ANY_BRANCH=true`, since a PR number or commit does not give a branch name.
- Unit tests of the overlay's effect on the binary were replaced by `make-overlay.sh` tests plus a manual check of the embedded strings, because the overlay is a build input, not a Go package.
