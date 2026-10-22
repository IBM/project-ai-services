# AMD GPU (ROCm) Support in Podman Runtime

> **⚠️ Tech Preview**
> AMD GPU (ROCm) support is **tech preview only** and production use is **not recommended** at this time.

---

## Overview

This proposal outlines the design and architecture for AMD GPU support (via the ROCm stack) in the Podman runtime on IBM Power (`ppc64le`) architecture, based on RHEL 10 (host OS) and a UBI 10 container base image. The goal is to enable deployment and lifecycle management of single-GPU vLLM-based LLM inference workloads on AMD Instinct GPUs.

```mermaid
block-beta
    columns 1
    B["vLLM ROCm Container (ppc64le, UBI 10)"]
    C["ROCm Software Stack (ROCr · HIP · rocBLAS · MIOpen · RCCL)"]
    D["DKMS GPU Driver (amdgpu module)"]
    E["Host Kernel & OS (RHEL 10)"]
    F["AMD Instinct GPU Hardware (IBM Power 11 Host)"]
```

---

## Stack Components & Sources

The following table details the distribution sources, artifact types, and hosting locations for each layer in the stack:

| Component / Layer | Artifact Type | Hosting / Distribution Source | Description |
|---|---|---|---|
| **Host Firmware** | Firmware | IBM Power Firmware ($\ge$ 1120) | Host platform firmware support |
| **Host Kernel** | Kernel Module | RHEL 10.2.z / 10.3 (`ppc64le`) | Base OS kernel supporting AMD GPU kernel modules |
| **AMD GPU Driver** | RPM Packages | [IBM DHE amdgpu Repository](https://public.dhe.ibm.com/software/server/POWER/Linux/AMD/amdgpu/RHEL/10/ppc64le/) | DKMS driver packages providing the `amdgpu` module |
| **ROCm Stack** | RPM Packages | [IBM DHE ROCm Repository](https://public.dhe.ibm.com/software/server/POWER/Linux/AMD/ROCm/RHEL/10/ppc64le/) | ROCm runtime libraries (ROCr, HIP, rocBLAS, MIOpen, RCCL) and `rocm-smi` CLI tools |
| **Python Wheels** | Python Wheels | [IBM DevPi ROCm Index](https://wheels.developerfirst.ibm.com/ppc64le/rocm/+simple/) | Pre-built `ppc64le` Python wheels (PyTorch with ROCm backend, vLLM dependencies) |
| **vLLM Container Image** | OCI Container Image | `icr.io/ai-services/vllm-rocm-ppc64le:<tag>` | IBM Container Registry (ICR) hosting the pre-built vLLM ROCm inference image for this project |

---

## Architecture & Design

### 1. Bootstrap & Host Validation

#### Prerequisites
The host-level stack components (firmware, kernel, AMD GPU driver, and ROCm stack) listed in the [Stack Components & Sources](#stack-components--sources) table above must be installed before bootstrap runs.

> **Note:** Automated installation of the AMD GPU DKMS driver and ROCm stack is **out of scope** for Phase 1. Users must complete host-level setup before running bootstrap.

#### Validation
Bootstrap does **not** install host drivers or ROCm packages. It validates the host using dedicated validation rules in `internal/pkg/validators/podman/` — no new user-facing flags; AMD capability is auto-detected:

- `amd-gpu`: Verifies `/dev/kfd` and `/dev/dri` exist and that `lspci -d 1002:` detects at least one compute/display class GPU (excluding AMD audio endpoints).
- `rocm-version`: Confirms `rocm-smi --version` succeeds and detects available GPU devices.
- Reuses existing checks for platform architecture, RHN subscriptions, ulimits, and systemd slice limits.

---

### 2. Catalog & Worker Architecture

#### Accelerator Handling
- **Worker (`worker.yaml.tmpl`):** Mounts the host paths for all supported accelerators (`/dev/vfio` and `/sys/kernel/iommu_groups` for Spyre, `/sys/class/drm` read-only for AMD GPUs) so the worker daemon can discover and manage devices dynamically across accelerator types.
- **Backend Component Templates:** Accelerator-specific device paths (e.g., `/dev/kfd` and `/dev/dri` for AMD GPUs, `/dev/vfio` for Spyre) are defined directly in the respective component templates.

#### System Info Reporting
- Extends Podman runtime system info to report AMD GPU resources under `amd.com/gpu`, enumerating display and compute class devices via PCI bus inspection (`1002:`).

#### vLLM ROCm Catalog Component
- Adds `vllm-rocm` component under `assets/components/llm/vllm-rocm/` for the Podman provider.
- Profile configures single-GPU allocation (`resources.accelerators["amd.com/gpu"]: 1`).
- **Image Lifecycle:** The `Containerfile` for the vLLM ROCm image is hosted and maintained in `images/vllm-rocm/`, built for `ppc64le`, and published to IBM Container Registry (ICR).
- Key template specifications:
  - Run privileged with `hostIPC: true` and `seccompProfile: Unconfined` for ROCm memory mapping and IPC communication.
  - Mount `/dev/kfd`, `/dev/dri`, `emptyDir` memory mount for `/dev/shm`, and host model storage (`:z`).
  - Declare pod annotation `ai-services.io/llm--amd-gpus: "{{ index .Values.resources.accelerators "amd.com/gpu" }}"` to drive dynamic device allocation.
  - Expose parameters for `maxModelLen`, `maxBatchSize`, and custom environment variables.

---

### 3. Deployment Planning & Device Allocation

#### Free GPU Discovery via Worker
- The API server does not probe host hardware directly. Instead, the deployment planner sends a gRPC command (`COMMAND_TYPE_FIND_FREE_AMD_GPU_DEVICES`) to the worker pod (local or remote).
- The worker discovers free GPUs via sysfs (`internal/pkg/accelerator/amdgpu/gpu.go`):
  1. Inspects `/sys/class/drm/card<N>/device/vendor` and `/sys/class/drm/card<N>/device/mem_info_vram_used` for each card.
  2. Filters out non-AMD devices and sorts cards by PCI address to match KFD device enumeration order.
  3. Considers a GPU free if `mem_info_vram_used` is at or below an idle threshold (`<= 256 MiB`).
  4. Returns the corresponding ROCm device ordinals (`"0"`, `"1"`, etc.).

#### Allocation & Pod Injection
- **Capacity Planning:** The planner reads the requested GPU count (1 GPU per `vllm-rocm` instance) and sums them across the deployment request. If fewer free GPU devices are available than required, planning fails immediately with a pre-flight error.
- **Device Assignment:** Free ordinals are managed in an `AMDGPUPool`.
- **Environment Injection:** When rendering pod specifications, the deployer checks `ai-services.io/<container>--amd-gpus`, allocates an available ordinal from the pool, and injects it as `ROCR_VISIBLE_DEVICES` (e.g., `ROCR_VISIBLE_DEVICES="0"` when GPU 0 is allocated).

---

## Scenarios Covered

The design supports the following deployment scenarios:

### 1. Single-GPU Inference
- **Configuration:** 1 GPU allocated per model instance (`amd.com/gpu: 1`).
- **Behavior:** Planner allocates one free GPU ordinal reported by the worker's free-GPU discovery and sets `ROCR_VISIBLE_DEVICES` (e.g., `"0"` if GPU 0 is idle). The vLLM container runs inference on that isolated device.

### 2. Co-located Multi-Model Deployments
- **Configuration:** Deploying multiple distinct single-GPU models or application instances on a multi-GPU host.
- **Behavior:** The device pool assigns distinct, non-overlapping ordinals from the free set to each container (e.g., Pod A receives `ROCR_VISIBLE_DEVICES="0"` and Pod B receives `ROCR_VISIBLE_DEVICES="1"`).

### 3. Resource Capacity Enforcement
- **Configuration:** Deployment request exceeding available idle GPUs.
- **Behavior:** The planner queries the worker over gRPC during pre-flight checks and returns an immediate planning error (e.g., `insufficient AMD GPU devices: required 2, available 1`), preventing failed partial container rollouts.

---

## Out of Scope

- **Multi-GPU Tensor Parallelism:** Only single-GPU inference per model instance is supported for now; multi-GPU tensor parallelism is out of scope.
- **OpenShift Runtime:** AMD GPU support is scoped specifically to the Podman runtime for now.
- **Multi-Node Distributed Inference:** Multi-node distributed inference is out of scope.
- **Automated ROCm Driver Installation:** Host-level installation of DKMS drivers and ROCm packages remains a prerequisite.
- **Alternative Inference Backends:** Workloads outside of vLLM (e.g., SGLang, llama.cpp, training/fine-tuning) are excluded.

---

## Future Work

- **Multi-GPU Tensor Parallelism:** Enable multi-GPU model sharding and tensor-parallel inference per model instance.
- **Automated Host Driver & ROCm Installation:** Automated provisioning and verification of AMD GPU kernel modules and ROCm runtime in bootstrap (Phase 2).
- **SMT Configuration Benchmarks:** Benchmark and establish optimal Power SMT tuning guidelines (comparing performance across SMT 2, 4, and 8) for AMD GPU workloads on IBM Power hosts.
- **Device Node Scoping:** Evaluate mounting only specific allocated render nodes (e.g. `/dev/dri/renderD128`) per container instead of the full `/dev/dri` directory, with container-local ordinal re-indexing.
