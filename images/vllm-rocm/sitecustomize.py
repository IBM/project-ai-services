# sitecustomize.py — executed automatically by every CPython interpreter startup,
# so it must never raise: a missing amdsmi is skipped, other errors go to stderr.
#
# amdsmi ships with the ROCm RPMs as a raw source tree under
# /opt/rocm/share/amd_smi, not as a proper installed package.
# Inject the path so `import amdsmi` resolves correctly when vLLM's
# platform detection runs its ROCm check.
#
# Additionally, patch amdsmi_init()/amdsmi_shut_down() to be idempotent.
# PyTorch's torch.cuda._device_count_amdsmi() calls amdsmi_init() without
# a matching amdsmi_shut_down(), leaving the library initialised. Subsequent
# calls to amdsmi_init() on an already-initialised library return
# AMDSMI_STATUS_NOT_INIT (error 32), causing vLLM's ROCm platform detection
# to fail even though the GPU is present and accessible.
import os
import sys

_AMD_SMI_PATH = "/opt/rocm/share/amd_smi"


def _warn(msg):
    print(f"sitecustomize: {msg}", file=sys.stderr)


def _patch_amdsmi():
    if os.path.isdir(_AMD_SMI_PATH) and _AMD_SMI_PATH not in sys.path:
        sys.path.insert(0, _AMD_SMI_PATH)

    # Patch after the path is set so the import resolves correctly.
    try:
        import amdsmi
    except (ImportError, OSError):
        # Expected on non-ROCm environments: module or libamd_smi.so absent.
        return
    except Exception as exc:  # unexpected failure while importing amdsmi
        _warn(f"importing amdsmi failed, idempotency patch skipped: {exc!r}")
        return

    try:
        real_init = amdsmi.amdsmi_init
        real_shut = amdsmi.amdsmi_shut_down
    except AttributeError as exc:  # amdsmi API changed
        _warn(f"amdsmi API changed, idempotency patch skipped: {exc!r}")
        return

    init_count = [0]  # mutable int so closures can mutate it

    def idempotent_init(*args, **kwargs):
        if init_count[0] == 0:
            real_init(*args, **kwargs)  # real errors propagate to the caller
        init_count[0] += 1

    def idempotent_shut(*args, **kwargs):
        if init_count[0] > 0:
            init_count[0] -= 1
        if init_count[0] == 0:
            real_shut(*args, **kwargs)

    amdsmi.amdsmi_init = idempotent_init
    amdsmi.amdsmi_shut_down = idempotent_shut


try:
    _patch_amdsmi()
except Exception as _exc:  # last resort: never break interpreter startup
    _warn(f"unexpected error, amdsmi patch skipped: {_exc!r}")
