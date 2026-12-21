# AI Launchpad - Deployment Guide (Podman)

This guide provides step-by-step instructions for deploying and managing the AI Launchpad Catalog in a Podman environment. The catalog-based deployment workflow enables streamlined application management through both UI and CLI interfaces.

## Getting Started

### 1. Clone the Repository

```bash
git clone https://github.com/IBM/project-ai-services.git
cd ai-services
```

### 2. Build the Binary

Build the `ai-services` binary using the provided Makefile:

```bash
make bin
```

This creates the binary at `./bin/ai-services`.

### 3. Rename Binary (Optional)

If the binary has a different name, rename it:

```bash
mv ./bin/<original-name> ./bin/ai-services
```

### 4. Bootstrap the Environment

Bootstrap the AI Launchpad environment for Podman:

```bash
./bin/ai-services bootstrap --runtime podman
```

Use `-h` for more information.

### 5. Podman Login

Login to the container registry (required to pull from rhaii image and private icr images for dev):

```bash
podman login <registry-url>
```

### 6. Configure the Catalog

Configure and deploy the Catalog service:

```bash
./bin/ai-services catalog configure --runtime podman
```

This command outputs:
- **Catalog UI endpoint** - Web interface for browsing and managing the catalog
- **Catalog Backend endpoint** - API server for programmatic access

Use `-h` for more configuration options.

### 7. Deploy an Application

#### Option A: Using Catalog UI

1. Open the **Catalog UI endpoint** in your web browser
2. Browse and deploy applications through the graphical interface

#### Option B: Using CLI

**Step 1: Login to Catalog Backend**

```bash
./bin/ai-services catalog login --server <catalog_backend_endpoint> --username admin --insecure
```

Use `-h` for more information.

**Step 2: Create an Application**

List available templates:
```bash
./bin/ai-services application templates --runtime podman
```

View parameters available for a template to be customized:
```bash
./bin/ai-services application templates parameters --template <template-name> --runtime podman
```

Create an application:
```bash
./bin/ai-services application create <app-name> --template <template-name>
```

Examples:
```bash
# Deploy RAG application (By default llm and reranker runs with Spyre)
./bin/ai-services application create <app-name> --template rag

# Deploy with custom parameters (running reranker in CPU)
./bin/ai-services application create <app-name> --template rag --params reranker.vllm-cpu=true
```

Use `-h` for more information.

**Step 3: Manage Applications**

List all applications:
```bash
./bin/ai-services application ps [app-name]
```

Get application details:
```bash
./bin/ai-services application info <app-name>
```

**Step 4: Delete Application**

```bash
./bin/ai-services application delete <app-name>
```

## Additional Commands

**Catalog commands:**
```bash
# Get catalog service information
./bin/ai-services catalog info --runtime podman

# Check current login status
./bin/ai-services catalog whoami

# Logout from catalog
./bin/ai-services catalog logout

# Uninstall catalog service (removes catalog pods and data)
./bin/ai-services catalog uninstall --runtime podman
```

**Application commands:**
```bash
./bin/ai-services application start <app-name>
./bin/ai-services application stop <app-name>
```

## Getting Help

Use `-h` with any command for detailed help:

```bash
./bin/ai-services -h
./bin/ai-services catalog -h
./bin/ai-services application -h
./bin/ai-services bootstrap -h
```

## Developer Notes

### Modifying Templates

To modify or customize templates, work with the following directories:

**Services:** `assets/services/`
- Contains service-level templates and configurations
- Each service has its own directory with metadata, templates, and parameter schemas

**Components:** `assets/components/`
- Contains reusable component templates (LLM, embedding, reranker, vector_db, etc.)
- Each component type has provider-specific implementations

**Structure:**
```
assets/
├── services/
│   └── <service-name>/
│       ├── metadata.yaml
│       ├── podman/
│       │   ├── values.yaml
│       │   ├── values.schema.json
│       │   └── templates/
└── components/
    └── <component-type>/
        └── <provider-name>/
            ├── metadata.yaml
            └── podman/
                ├── values.yaml
                ├── values.schema.json
                └── templates/
```

**After modifying templates:**
1. Rebuild the catalog image: `make build IMAGE_FALLBACK=main`
2. Rebuild the binary: `make bin IMAGE_FALLBACK=main`. There is no image reference to update: the binary embeds the images resolved at build time (see [Image tags](#image-tags))
3. Delete all existing applications: `./bin/ai-services application delete <app-name>`
4. Verify no applications exist: `./bin/ai-services application ps`
5. Uninstall existing catalog: `./bin/ai-services catalog uninstall --runtime podman`
6. Reconfigure catalog: `./bin/ai-services catalog configure --runtime podman`

## Image tags

The images referenced in `assets/**/values.yaml` carry no tag, and nobody bumps one by hand. Each image is tagged `<branch>-<content hash>` by CI, where the hash covers the files of the image's folder (see [`hack/images.yaml`](../hack/images.yaml)). `make bin`, `make binaries` and `make build` look those tags up in `icr.io/ai-services-cicd` and embed them with `go build -overlay`, so your working tree is never modified.

| Command | Effect |
|---|---|
| `make bin` | Needs `skopeo`, `jq` and `yq`. Uses the image of the right content from your branch, the PR base branch or `main`. Fails and names the image when none is found, for example because you changed `ui/chatbot` and have not pushed |
| `make bin IMAGE_FALLBACK=main` | Uses the moving `:main` tag for images that are not in the registry yet. Use this for local work on unpushed changes |
| `make bin IMAGE_RESOLVE=false` | Plain `go build`, no registry access. Untagged images are pulled as `:main` at run time |
| `make bin IMAGE_BRANCH=release-0.5` | Resolve for a branch other than the checked-out one, for example from a detached checkout |
| `make bin IMAGE_ANY_BRANCH=true` | Accept an image of the right content under any branch prefix |
| `hack/image-tags.sh` | Print the tag of every image for the current tree. A folder with uncommitted changes gets a `-dirty` tag, which is never in the registry |

To build a service image locally, `make build BASE_FALLBACK=main` in `services/` uses `service-base:main` when the base of your branch has not been pushed.

## Environment Notes

- This guide is specifically for **Podman environments**
- All commands assume you're running in a Podman-compatible setup
- Ensure Podman is properly configured before running bootstrap commands
