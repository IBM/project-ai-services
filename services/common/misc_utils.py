import hashlib
import logging
import os
import sys
import shutil
from pathlib import Path
from typing import Optional

import requests
from contextvars import ContextVar
from requests.adapters import HTTPAdapter

# ContextVar to store the request ID for each request
request_id_ctx = ContextVar("request_id", default="-")

# Global SESSION for all LLM and embedding API calls
SESSION = None

class DoclingConversionError(Exception):
    """Exception raised when Docling document conversion fails.

    This exception wraps any errors that occur during PDF conversion
    using the Docling library, making them identifiable for retry logic.
    """
    pass

class RequestIDFilter(logging.Filter):
    """Filter to inject request_id from ContextVar into log records."""
    def filter(self, record):
        """Inject the current request_id from ContextVar into the log record."""
        record.request_id = request_id_ctx.get()
        return True


class RequestIDFormatter(logging.Formatter):
    """Custom formatter that conditionally includes request_id only when present."""
    def format(self, record):
        """Format the log record, conditionally including request_id when present."""
        # Get the request_id from the record
        request_id = getattr(record, 'request_id', '-')

        # If request_id is the default "-", don't include it in the format
        if request_id == '-':
            # Format without request_id brackets
            self._style._fmt = '%(asctime)s - %(name)-18s - %(levelname)-8s - %(message)s'
        else:
            # Format with request_id
            self._style._fmt = '%(asctime)s - %(name)-18s - %(levelname)-8s - [%(request_id)s] - %(message)s'

        return super().format(record)


class EndpointFilter(logging.Filter):
    """
    Filter to exclude health check and polling endpoints from access logs.

    These endpoints are only logged when LOG_LEVEL is set to DEBUG.
    """
    def __init__(self, log_level, filtered_paths):
        """Initialize the filter with the active log level and paths to suppress."""
        super().__init__()
        self.log_level = log_level
        # Endpoints to filter out at INFO level
        self.filtered_paths = filtered_paths

    def filter(self, record):
        """Return False for health-check and polling GET requests at INFO level."""
        # If DEBUG level, allow all logs through
        if self.log_level == logging.DEBUG:
            return True

        # At INFO level or higher, filter out health checks and job polling
        message = record.getMessage()

        # Check if this is an access log for filtered endpoints
        for path in self.filtered_paths:
            if path in message and 'GET' in message:
                return False

        return True

def configure_uvicorn_logging(log_level, filtered_paths):
    """
    Configure uvicorn loggers with custom formatting and filtering.

    This function should be called after uvicorn sets up its logging (e.g., in lifespan).
    It applies consistent formatting to uvicorn's main and access loggers, and adds
    endpoint filtering to the access logger to reduce noise from health checks.

    Args:
        log_level: The logging level to apply (e.g., logging.INFO, logging.DEBUG)
        filtered_paths: List of endpoint paths to filter from access logs at INFO level
    """
    # Custom formatter matching application log format (without request_id for uvicorn logs)
    formatter = logging.Formatter(
        '%(asctime)s - %(name)-18s - %(levelname)-8s - %(message)s',
        datefmt='%Y-%m-%d %H:%M:%S'
    )

    # Configure uvicorn main logger (startup messages, etc.)
    uvicorn_logger = logging.getLogger("uvicorn")
    uvicorn_logger.setLevel(log_level)
    for handler in uvicorn_logger.handlers:
        handler.setFormatter(formatter)

    # Configure uvicorn.access logger (HTTP access logs)
    uvicorn_access_logger = logging.getLogger("uvicorn.access")
    uvicorn_access_logger.setLevel(log_level)
    for handler in uvicorn_access_logger.handlers:
        handler.setFormatter(formatter)

    # Apply endpoint filter to access logger only
    uvicorn_access_logger.addFilter(EndpointFilter(log_level, filtered_paths))


def set_request_id(request_id: str):
    """Set the request ID for the current context."""
    request_id_ctx.set(request_id)

def get_request_id() -> str:
    """Get the request ID from the current context."""
    return request_id_ctx.get()

LOG_LEVEL = logging.INFO

LOCAL_CACHE_DIR = os.getenv("LOCAL_CACHE_DIR", "/var/cache")
text_chunk_suffix = "_text_chunk.json"
text_suffix = "_text.json"
table_suffix = "_table.json"
table_chunk_suffix = "_table_chunk.json"

def set_log_level(level):
    """Set the global log level used by all loggers created via get_logger."""
    global LOG_LEVEL
    LOG_LEVEL = level

def get_logger(name):
    """Create or retrieve a named logger configured with the global log level and request-ID formatting."""
    logger = logging.getLogger(name)
    logger.setLevel(LOG_LEVEL)
    logger.propagate = False

    # Only add handler if none exist to prevent duplicate log messages
    if not logger.handlers:
        # Add the filter to inject request_id
        logger.addFilter(RequestIDFilter())

        console_handler = logging.StreamHandler(sys.stdout)
        console_handler.setLevel(LOG_LEVEL)

        # Use custom formatter that conditionally includes request_id
        formatter = RequestIDFormatter(
            '%(asctime)s - %(name)-18s - %(levelname)-8s - [%(request_id)s] - %(message)s',
            datefmt='%Y-%m-%d %H:%M:%S')
        console_handler.setFormatter(formatter)

        logger.addHandler(console_handler)

    return logger


def create_llm_session(pool_maxsize, pool_connections: int = 3, pool_block: bool = True):
    """Create a shared HTTP session with a bounded connection pool for LLM and embedding API calls."""
    global SESSION

    # SESSION object will be used by instruct and embedding endpoints. Hence keeping pool_connections = 2
    # Need to use SESSION object for following reasons:
    # - To limit the number of concurrent requests getting created to instruct vLLM's API to 32
    # - To fix the ephemeral port exhaustion issue during chunking, since numerous tokenize calls are made to embedding server
    if SESSION is None:
        adapter = HTTPAdapter(
            pool_connections=pool_connections,
            pool_maxsize=pool_maxsize,
            pool_block=pool_block
        )

        session = requests.Session()
        session.mount("http://", adapter)
        session.mount("https://", adapter)

        SESSION = session


def get_txt_tab_filenames(file_paths, out_path):
    """Derive text and table output filenames from a list of input file paths and an output directory."""
    original_filenames = [fp.split('/')[-1] for fp in file_paths]
    input_txt_files, input_tab_files = [], []
    for fn in original_filenames:
        f, _ = os.path.splitext(fn)
        input_txt_files.append(f'{out_path}/{f}{text_suffix}')
        input_tab_files.append(f'{out_path}/{f}{table_suffix}')
    return original_filenames, input_txt_files, input_tab_files

# Cache for model max lengths to avoid repeated API calls
_model_max_len_cache: dict[tuple[str, str], int] = {}


def resolve_model_max_len(endpoint: str, model_name: str, fallback_max_model_len: int, api_key: str | None = None) -> int:
    """Resolve model max length, trying three sources in priority order.

    1. ``/model/info`` (LiteLLM proxy) — reads ``model_info.max_tokens`` for the
       entry whose ``model_name`` matches *model_name*.
    2. ``/v1/models`` (vLLM / OpenAI-compatible) — reads ``max_model_len`` for the
       entry whose ``id`` matches *model_name*.
    3. *fallback_max_model_len* — the caller-supplied default.

    Results are cached per ``(endpoint, model_name)`` pair so that subsequent
    calls within the same process incur no network round-trips.
    """
    from common.llm_utils import query_litellm_model_info, query_vllm_models

    cache_key = (endpoint, model_name)
    if cache_key in _model_max_len_cache:
        return _model_max_len_cache[cache_key]

    # --- 1. Try /model/info (LiteLLM) ---
    try:
        resp_json = query_litellm_model_info(endpoint, api_key)
        for entry in resp_json.get("data", []):
            if entry.get("model_name") == model_name:
                max_tokens = entry.get("model_info", {}).get("max_tokens")
                if isinstance(max_tokens, int) and max_tokens > 0:
                    _model_max_len_cache[cache_key] = max_tokens
                    return max_tokens
                break
    except Exception:
        pass

    # --- 2. Try /v1/models (vLLM / OpenAI-compatible) ---
    try:
        resp_json = query_vllm_models(endpoint, api_key)
        for model_info in resp_json.get("data", []):
            if model_info.get("id") == model_name:
                max_model_len = model_info.get("max_model_len")
                if isinstance(max_model_len, int) and max_model_len > 0:
                    _model_max_len_cache[cache_key] = max_model_len
                    return max_model_len
                break
    except Exception:
        pass

    # --- 3. Fallback ---
    _model_max_len_cache[cache_key] = fallback_max_model_len
    return fallback_max_model_len



def get_embedding_endpoint():
    """Get embedding model endpoint configuration."""
    from common.settings import settings

    return {
        'emb_endpoint': settings.embedding.endpoint,
        'emb_model':    settings.embedding.model,
        'max_model_len': resolve_model_max_len(
            settings.embedding.endpoint,
            settings.embedding.model,
            settings.embedding.max_model_len,
            settings.embedding.api_key.get_secret_value() or None,
        ),
    }


def get_llm_endpoint():
    """Get LLM model endpoint configuration."""
    from common.settings import settings

    return {
        'llm_endpoint': settings.llm.endpoint,
        'llm_model':    settings.llm.model,
        'max_model_len': resolve_model_max_len(
            settings.llm.endpoint,
            settings.llm.model,
            settings.llm.max_model_len,
            settings.llm.api_key.get_secret_value() or None,
        ),
    }


def get_reranker_endpoint():
    """Get reranker model endpoint configuration."""
    from common.settings import settings

    return {
        'reranker_endpoint': settings.reranker.endpoint,
        'reranker_model':    settings.reranker.model,
    }



def setup_digitized_doc_dir():
    """Create and return the digitized documents directory configured in settings."""
    from digitize.settings import settings

    os.makedirs(settings.digitize.digitized_docs_dir, exist_ok=True)
    return settings.digitize.digitized_docs_dir

def generate_file_checksum(file) -> str:
    """Compute an MD5 hex digest of a file.

    Accepts either a file path (str or Path) or raw bytes.  When passed bytes
    the entire content is hashed in one shot; when passed a path the file is
    read in chunks so arbitrarily large files can be processed without loading
    them entirely into memory.

    Returns:
        32-character hex string.
    """
    md5 = hashlib.md5()
    if isinstance(file, (bytes, bytearray)):
        md5.update(file)
    else:
        with open(file, 'rb') as f:
            for chunk in iter(lambda: f.read(128 * md5.block_size), b''):
                md5.update(chunk)
    return md5.hexdigest()

def verify_checksum(file, checksum_file):
    """Verify a file's MD5 checksum against a stored checksum file."""
    file_checksum = generate_file_checksum(file)
    f = open(checksum_file, "r")
    data = f.read()
    csum = data.split(' ')[0]
    if csum == file_checksum:
        return True
    return False


def validate_document_file(filename: str, content) -> None:
    """
    Validate a document file (PDF, DOCX, HTML, Markdown, or text) with comprehensive checks.

    Performs validation checks:
    1. Filename exists
    2. Content was read successfully (not an Exception)
    3. Content is not empty
    4. File has .pdf, .docx, .html, .md, or .txt extension
    5. File content matches expected format (magic bytes check for PDF/DOCX, UTF-8 leading '<' for HTML, valid UTF-8 for MD/TXT)

    Args:
        filename: Name of the file
        content: File content as bytes (at least first 4 bytes), or Exception if read failed

    Raises:
        ValueError: If validation fails
    """
    from pathlib import Path

    # Check filename exists
    if not filename:
        raise ValueError("File must have a filename.")

    # Check content is bytes (not an exception from failed read) before any
    # operation that calls methods on content (e.g. startswith).
    if isinstance(content, Exception):
        raise ValueError(f"Failed to read file: {filename}")

    if not isinstance(content, bytes):
        raise ValueError(f"Invalid file content for: {filename}")

    # Check content is not empty
    if len(content) == 0:
        raise ValueError(f"File is empty: {filename}")

    # Validate extension and format
    allowed_extensions = {'.pdf', '.docx', '.html', '.md', '.txt'}
    file_ext = Path(filename).suffix.lower()

    if file_ext not in allowed_extensions:
        raise ValueError(f"Only PDF, DOCX, HTML, Markdown, and text files are allowed. Invalid file: {filename}")

    # Validate file signatures / content
    if file_ext == '.pdf':
        pdf_signature = b'%PDF'
        if not content.startswith(pdf_signature):
            raise ValueError(f"File has .pdf extension but invalid PDF format: {filename}")

    elif file_ext == '.docx':
        # DOCX files are ZIP archives (Office Open XML format)
        # ZIP signature: PK\x03\x04
        docx_signature = b'PK\x03\x04'
        if not content.startswith(docx_signature):
            raise ValueError(f"File has .docx extension but invalid DOCX format: {filename}")

    elif file_ext == '.html':
        try:
            text = content.decode('utf-8-sig').lstrip()
        except UnicodeDecodeError:
            raise ValueError(f"File has .html extension but is not valid UTF-8: {filename}")
        if not text.startswith('<'):
            raise ValueError(f"File has .html extension but invalid HTML format: {filename}")

    elif file_ext in ('.md', '.txt'):
        try:
            content.decode('utf-8-sig')
        except UnicodeDecodeError:
            raise ValueError(f"File has {file_ext} extension but is not valid UTF-8: {filename}")

def get_unprocessed_files(original_files, processed_pdfs):
    """Return the set of files from original_files that have not yet been processed."""
    return set(original_files).difference(set(processed_pdfs))

_UNSET = object()

def get_utc_timestamp(dt=_UNSET) -> Optional[str]:
    """
    Serialize a datetime to ISO 8601 string with 'Z' suffix, or generate the
    current UTC timestamp if no argument is provided.

    Args:
        dt: An existing datetime object to serialize.  Pass no argument (or
            omit) to generate the current UTC time.  Pass None to get None
            back (e.g. for optional nullable fields).

    Returns:
        ISO 8601 formatted timestamp string with 'Z' suffix, or None if dt
        is explicitly passed as None.
    """
    from datetime import datetime, timezone
    if dt is _UNSET:
        return datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")
    if dt is None:
        return None
    return dt.isoformat().replace("+00:00", "Z")


logger = get_logger("cleanup")

is_debug = logger.isEnabledFor(logging.DEBUG)

def cleanup_staging_directory(
    job_id: str,
    staging_base_dir: Path,
    *,
    ignore_errors: bool = False,
) -> bool:
    """
    Clean up the staging directory for a specific job.

    This helper function safely removes the staging directory and all its contents.
    It's used across multiple places in the codebase to ensure consistent cleanup behavior.

    Args:
        job_id: Unique identifier of the job
        staging_base_dir: Base directory where staging directories are created
        ignore_errors: When True, per-file errors inside the tree are silently
            swallowed (passed directly to ``shutil.rmtree``). Useful for
            best-effort cleanup where leaving partial remnants is acceptable
            (e.g. connector staging directories on DELETE).

    Returns:
        True if cleanup was successful or directory didn't exist, False if cleanup failed
    """

    # Local import to avoid circular dependency with common.validation_utils
    from common.validation_utils import resolve_within

    try:
        staging_dir = resolve_within(staging_base_dir, job_id)
    except ValueError as e:
        logger.warning(f"Illegal job ID rejected for cleanup: {job_id!r}: {e}")
        return False

    if not staging_dir.exists():
        logger.debug(f"Staging directory does not exist (already cleaned up): {staging_dir}")
        return True

    try:
        shutil.rmtree(staging_dir, ignore_errors=ignore_errors)
        logger.info(f"🗑️  Cleaned up staging directory: {staging_dir}")
        return True
    except Exception as e:
        logger.warning(f"Failed to clean up staging directory {staging_dir}: {e}")
        return False