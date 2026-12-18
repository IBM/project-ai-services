# IBM Power AI Launchpad (AI-Services)

[![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](LICENSE)
[![DCO](https://img.shields.io/badge/DCO-1.1-blue)](DCO1.1.txt)
[![Contributing](https://img.shields.io/badge/contributions-welcome-brightgreen)](CONTRIBUTING.md)
[![Ask DeepWiki](https://deepwiki.com/badge.svg)](https://deepwiki.com/IBM/project-ai-services)

IBM Power AI Launchpad, part of the [IBM Open-Source AI Foundation for Power](https://www.ibm.com/docs/en/aiservices), delivers pre-built AI capabilities and integration with inferencing solutions like Red Hat AI Inference Server. Optimized for IBM Spyre™ on Power, it enables fast deployment and supports models such as LLMs, embeddings, and re-rankers—helping enterprises scale AI efficiently.

## 📺 Demo

### Installation & Features Overview

<video src="https://github-production-user-asset-6210df.s3.amazonaws.com/20432587/615272192-155afcc0-1baf-412d-8c39-93ef7df6ecf7.mp4?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=AKIAVCODYLSA53PQK4ZA%2F20260701%2Fus-east-1%2Fs3%2Faws4_request&X-Amz-Date=20260701T041911Z&X-Amz-Expires=300&X-Amz-Signature=113d1a4f6dd186fd3331cc7feac8d70762598d0f447a6f6354e163cb8ea8ca3f&X-Amz-SignedHeaders=host&response-content-type=video%2Fmp4" controls="controls" style="max-width: 100%;">
  Your browser does not support the video tag.
</video>

### 🆕 What's New in v0.5.0

https://github.com/user-attachments/assets/38f79f91-ce0b-4981-80e7-8c1c4d8330b9

<details>
<summary>Previous release: What's New in v0.4.0</summary>

https://github.com/user-attachments/assets/870b2189-fc77-48e6-848c-55bb05565121

</details>

## Quick Start

### Installation

For detailed platform-specific installation instructions, see [Installation Guide](docs/INSTALLATION.md).

For a comprehensive reference of supported runtimes, operator channels, and system dependencies, see [Runtimes, Operators, and Dependencies Reference](docs/runtimes-and-operators-reference.md).

### Run the binary to get started

```bash
% ai-services --help
A CLI tool for managing AI Launchpad infrastructure.

Usage:
  ai-services [command]

Available Commands:
  application Deploy and monitor the applications
  bootstrap   Initializes AI Launchpad infrastructure
  catalog     Manage the AI Launchpad catalog
  completion  Generate the autocompletion script for the specified shell
  help        Help about any command
  must-gather Collect debugging information from an AI Launchpad deployment
  version     Prints CLI version with more info
  worker      Manage this node as a worker

Flags:
  -h, --help      help for ai-services
  -v, --version   version for ai-services

Use "ai-services [command] --help" for more information about a command.
```

---

## Repository Structure

```bash
project-ai-services/
├── services/          # Backend microservices
│   ├── common/        # Shared library
│   ├── chatbot/       # RAG chatbot service
│   ├── digitize/      # Document ingestion
│   ├── extract/       # Document extraction service
│   ├── forecast/      # Forecasting service
│   ├── summarize/     # Summarization service
│   ├── similarity/    # Similarity search
│   └── translate/     # Translation service
├── ui/                # Frontend applications
│   ├── chatbot/       # Chatbot UI
│   ├── digitize/      # Digitize UI
│   └── catalog/       # Catalog UI
├── images/            # Container base images
│   ├── service-base/  # Base image for AI Launchpad
│   ├── postgres/      # PostgreSQL image
│   ├── litellm/       # LiteLLM proxy
│   ├── caddy/         # Caddy proxy
│   ├── vllm-rocm/     # vLLM with ROCm for ppc64le
│   └── tools/         # Utility tools
├── mcp/               # MCP server
├── ai-services/       # CLI tool
├── docs/              # Installation, release, API, and developer guides
├── hack/              # CI/CD pipelines, Tilt setup, and image scripts
└── test/              # Golden datasets and synthetic data generation
```

### Service Architecture

The repository follows a microservices architecture with:

- **Layered Container Images**: `service-base` → `services-common` → individual services
- **Independent Services**: Each service has its own Containerfile, Makefile, and versioning
- **Shared Common Layer**: Common utilities and dependencies in `services/common/`
- **Clean Boundaries**: No cross-service dependencies, all shared code in common layer

**Service Images:**
- `chatbot-service` - RAG chatbot backend
- `digitize-service` - Document ingestion and processing
- `extract-service` - Document extraction
- `forecast-service` - Tabular forecasting
- `summarize-service` - Text summarization
- `similarity-service` - Semantic similarity search
- `translate-service` - Text translation

**UI Images:**
- `chatbot-ui` - Chatbot web interface
- `digitize-ui` - Document upload interface
- `catalog-ui` - Service catalog interface
