import os
import re
import unicodedata
import uuid
from pathlib import Path
from typing import Optional

from fastapi import UploadFile

from common.error_utils import APIError, ErrorCode
from common.llm_utils import tokenize_with_llm
from common.misc_utils import get_logger
from common.settings import settings

logger = get_logger("validation")

ID_PATTERN = r"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$"
_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}\Z")


def validate_id(identifier: str) -> str:
    """Validate that *identifier* conforms to ID_PATTERN.

    Allows alphanumeric characters, underscores, dashes, and periods (1 to 128 chars),
    starting with an alphanumeric character and containing no trailing newlines.

    Returns the identifier unchanged on success.

    Raises:
        ValueError: if *identifier* is not valid.
    """
    if not isinstance(identifier, str) or not _ID_RE.match(identifier):
        raise ValueError(f"Illegal identifier format: {identifier!r}")
    return identifier


def validate_uuid(v: Optional[str]) -> Optional[str]:
    """Validate that *v* is a valid UUID string.

    Returns the stringified UUID on success, or None if *v* is None.

    Raises:
        ValueError: if *v* is not a valid UUID.
    """
    if v is None:
        return v
    try:
        uuid.UUID(str(v))
    except (ValueError, AttributeError, TypeError):
        raise ValueError(f"id must be a valid UUID, got {v!r}")
    return str(v)


def resolve_within(base: Path | str, name: str) -> Path:
    """Resolve *name* under *base* and ensure it strictly resides within *base*.

    Args:
        base: The parent/base directory.
        name: A relative filename or subdirectory name.

    Returns:
        The resolved Path.

    Raises:
        ValueError: If *name* is empty, contains traversal sequences escaping *base*,
                    or resolves to *base* itself.
    """
    if not name:
        raise ValueError("Subpath name cannot be empty")
    base_path = Path(base) if isinstance(base, str) else base
    base_resolved = base_path.resolve()
    target = (base_path / name).resolve()
    if not target.is_relative_to(base_resolved) or target == base_resolved:
        raise ValueError(f"Path traversal detected or invalid subpath: {name!r}")
    return target


def sanitize_basename(raw: str) -> str:
    """Reduce a client-supplied filename to a safe basename.

    Strips all directory components. Falls back to ``"uploaded_file"`` when the
    result is empty or a directory reference (``"."`` / ``".."``), e.g. for
    inputs such as ``"abc.txt/."`` or ``"abc.txt/"``.
    """
    basename = os.path.basename(raw)
    if basename in {"", ".", ".."}:
        basename = "uploaded_file"
    return basename


def safe_filename(raw: str, job_dir: Path) -> Path:
    """Return a Path strictly inside *job_dir* for a client-supplied multipart filename.

    FastAPI, Starlette, and python-multipart do not normalise ``UploadFile.filename``,
    so traversal sequences such as ``../other-job/evil.txt`` or absolute paths like
    ``/tmp/evil.txt`` reach the application verbatim (CWE-22, HackerOne #4119721).

    This function:
    1. Reduces *raw* to its basename via ``os.path.basename``, which strips every
       directory component on both POSIX and Windows regardless of separator style.
    2. Resolves the result and asserts it remains a descendant of *job_dir* as a
       belt-and-suspenders guard for any OS-specific edge case the basename strip misses.

    Args:
        raw:     The raw filename string from ``UploadFile.filename``.
        job_dir: The server-controlled staging directory for the current job.

    Returns:
        A ``Path`` object pointing to ``job_dir / <basename>``.

    Raises:
        ValueError: if the resolved path escapes *job_dir*.
    """
    basename = sanitize_basename(raw)
    try:
        return resolve_within(job_dir, basename)
    except ValueError:
        raise ValueError(f"Illegal filename rejected: {raw!r}") from None


_ALLOWED_EXTENSIONS = frozenset({"txt", "md"})

# Probe only the first 8 KB — large enough to catch null bytes, invalid UTF-8,
# or control-character runs in virtually any misnamed binary file, while keeping
# the check cheap.
_MAX_PROBE_BYTES = 8192


def validate_file_extension(filename: str) -> str:
    """Validate that *filename* has an allowed extension (.txt or .md).

    Returns the bare extension string (e.g. ``"txt"`` or ``"md"``) on success.

    Raises:
        ValueError: The extension is missing or not in the allowed set.
    """
    suffix = Path(filename).suffix.lstrip(".").lower()
    if suffix not in _ALLOWED_EXTENSIONS:
        raise ValueError(
            f"File type '.{suffix}' is not supported. "
            f"Accepted types: {', '.join(sorted(_ALLOWED_EXTENSIONS))}."
        )
    return suffix


async def validate_file_content(file: UploadFile) -> None:
    """Probe the first 8 KB of *file* to confirm it is a genuine UTF-8 text file.

    Resets the file pointer to 0 after the check so the caller can still read
    the full content.

    Raises:
        HTTPException (415 INVALID_FILE_CONTENT): on an empty file.
        ValueError: on invalid UTF-8, null bytes, excessive control characters,
                    or PDF magic bytes.
    """
    probe = await file.read(_MAX_PROBE_BYTES)
    await file.seek(0)

    if not probe:
        APIError.raise_error(ErrorCode.INVALID_FILE_CONTENT, "File is empty.")

    try:
        decoded = probe.decode("utf-8")
    except UnicodeDecodeError:
        raise ValueError("File content is not valid UTF-8 text.")

    if b"\x00" in probe:
        raise ValueError("File contains null bytes and appears to be binary.")

    control_count = sum(
        1 for ch in decoded
        if unicodedata.category(ch).startswith("Cc")
        and ch not in ("\n", "\r", "\t", "\f")
    )
    if len(decoded) > 0 and (control_count / len(decoded)) > 0.05:
        raise ValueError(
            "File contains excessive control characters and appears to be binary."
        )

    if probe[:4] == b"%PDF":
        ext = Path(file.filename or "").suffix.lower()
        raise ValueError(
            f"File has '{ext or 'unknown'}' extension but contains PDF content."
        )


def validate_query_length(
    query: str,
    emb_endpoint: str,
    max_token_length: int,
    model_config=None,
    api_key: str | None = None,
) -> tuple[bool, str | None]:
    """
    Validate that query length does not exceed maximum allowed tokens.

    Args:
        query: The query string to validate
        emb_endpoint: Endpoint used for tokenization
        max_token_length: Maximum allowed token count (service-specific)
        model_config: Settings of the model to tokenize with. Defaults to the embedding model.
        api_key: Key to tokenize with. Defaults to the embedding model's key.

    Returns:
        (is_valid, error_message) tuple
    """
    try:
        model_config = model_config or settings.embedding
        if api_key is None:
            api_key = model_config.api_key.get_secret_value()
        tokens = tokenize_with_llm(
            query,
            emb_endpoint,
            api_key,
            model_config=model_config,
        )
        token_count = len(tokens)

        if token_count > max_token_length:
            error_msg = f"Query length ({token_count} tokens) exceeds maximum allowed length of {max_token_length} tokens"
            logger.warning(error_msg)
            return False, error_msg

        return True, None
    except Exception as e:
        logger.error(f"Error validating query length: {e}")
        # If tokenization fails, allow the request to proceed
        # to avoid blocking legitimate requests due to tokenization issues
        return True, None
