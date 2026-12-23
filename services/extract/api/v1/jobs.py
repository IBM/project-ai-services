"""Job-related API endpoints.

Handles extraction (sync) and job CRUD.

Exposes one router:
- ``router`` → mounted at ``/v1/extract``
"""

import asyncio
import json
import os
import time
import uuid
from datetime import datetime, timezone
from typing import List, Optional

from fastapi import Depends, APIRouter, File, Form, HTTPException, Query, Request, UploadFile
from common.auth import require_role
from fastapi.responses import JSONResponse, Response
from common.error_utils import APIError, ErrorCode, http_error_responses
from common.llm_utils import LLM_CALL_ERRORS, raise_llm_error
from common.misc_utils import cleanup_staging_directory, get_llm_endpoint, get_logger
from common.validation_utils import sanitize_basename

from extract.db.manager import db_repo
from extract.models import (
    BatchDocumentItem,
    ExtractionRequest,
    ExtractionResponse,
    JobCreatedResponse,
    JobDetailResponse,
    JobListItem,
    JobResultResponse,
    JobsListResponse,
    PaginationInfo,
)
from extract.state import concurrency_limiter
from extract.settings import settings
from extract.utils.request import check_request_body_size
from extract.utils.vllm import (
    build_messages,
    call_vllm_safe,
    render_few_shot_block,
    validate_with_retry,
)
from extract.utils.job import (
    DocumentStatus,
    JobStatus,
    build_result_payload,
    check_job_admission,
    process_batch_job,
    process_file,
    validate_and_resolve_file,
    validate_file_content,
    delete_all_job_files,
    delete_job_files,
    read_doc_result_file,
    stage_multiple_files,
    stage_uploaded_file,
    validate_file_extension,
)
from extract.utils.schema import (
    SchemaValidationError,
    _tokenize,
    check_extraction_budget,
    compute_reserved_output,
    fmt_dt,
    resolve_schema_input,
)

router = APIRouter()
logger = get_logger("jobs_router")


# ---------------------------------------------------------------------------
# Module-level schema resolution helpers
# ---------------------------------------------------------------------------

def _resolve_schema_id(schema_id: str):
    """Return the schema row for *schema_id*, raising 404 if not found."""
    row = db_repo.get_schema_by_id(schema_id)
    if row is None:
        msg = f"No schema with id {schema_id!r}."
        logger.error(msg)
        APIError.raise_error(ErrorCode.RESOURCE_NOT_FOUND, msg)
    return row


def _resolve_schema_name(schema_name: str):
    """Return the schema row for *schema_name*, raising 404 if not found."""
    row = db_repo.get_schema_by_name(schema_name)
    if row is None:
        msg = f"No schema with name {schema_name!r}."
        logger.error(msg)
        APIError.raise_error(ErrorCode.RESOURCE_NOT_FOUND, msg)
    return row


# ---------------------------------------------------------------------------
# POST /v1/extract — Synchronous extraction
# ---------------------------------------------------------------------------

@router.post(
    "",
    dependencies=[Depends(require_role("write"))],
    response_model=ExtractionResponse,
    status_code=200,
    tags=["extraction"],
    openapi_extra={"x-mcp": True},
    summary="Synchronous extraction",
    description=(
        "Extract structured data from plain text against a registered schema in a "
        "single blocking call.  Returns validated, schema-conformant JSON.\n\n"
    ),
    responses={
        400: http_error_responses[400],
        404: http_error_responses[404],
        413: http_error_responses[413],
        422: http_error_responses[422],
        429: http_error_responses[429],
        500: http_error_responses[500],
        503: http_error_responses[503],
    },
    include_in_schema=True,
)
async def extract_sync(request: Request, body: ExtractionRequest) -> JSONResponse:
    """Synchronous entity extraction — blocking call with schema-validated JSON output."""
    t_start = time.monotonic()

    # ------------------------------------------------------------------
    # 0. Request-body size guard — before any parsing or tokenisation
    # ------------------------------------------------------------------
    await check_request_body_size(request)

    # ------------------------------------------------------------------
    # 1. Basic field validation
    # ------------------------------------------------------------------
    if not body.text.strip():
        APIError.raise_error(ErrorCode.INVALID_REQUEST, "text field is empty")

    llm_model_dict = get_llm_endpoint()
    llm_endpoint: str = llm_model_dict.get("llm_endpoint", "")
    llm_model: str = llm_model_dict.get("llm_model", "")
    max_model_len: int = llm_model_dict.get('max_model_len', "")

    try:
        schema_row = resolve_schema_input(
            schema_id=body.schema_id,
            schema_name=body.schema_name,
            json_schema=body.json_schema,
            json_example=body.json_example,
            llm_endpoint=llm_endpoint,
        )
    except SchemaValidationError as exc:
        logger.error("Schema validation error: %s", exc)
        APIError.raise_error(ErrorCode.INVALID_SCHEMA, str(exc))

    # ------------------------------------------------------------------
    # 2. Semaphore check (non-blocking — reject immediately if saturated)
    # ------------------------------------------------------------------
    if concurrency_limiter.locked():
        msg = "Server is at maximum vLLM concurrency. Please retry later."
        logger.error(msg)
        APIError.raise_error(ErrorCode.RATE_LIMIT_EXCEEDED, msg)


    # ------------------------------------------------------------------
    # 3–8. Core extraction
    #       One semaphore slot held across BOTH the initial call and the
    #       validation retry so a second attempt cannot be starved.
    # ------------------------------------------------------------------


    # ── 3. Exact input token count via /tokenize ─────────────────────
    try:
        input_tokens: int = await asyncio.to_thread(
            _tokenize, body.text, llm_endpoint
        )
    except LLM_CALL_ERRORS as exc:
        logger.error(f"Tokenization failed: {exc}", exc_info=True)
        raise_llm_error(exc, "Failed to tokenise the input text.")
    except Exception as exc:
        logger.error(f"Tokenization failed: {exc}", exc_info=True)
        APIError.raise_error(ErrorCode.LLM_UNAVAILABLE,
                             "Failed to tokenise the input text. "
                             "Ensure the vLLM /tokenize endpoint is reachable.")

    # ── 4. Hard context-window guard ─────────────────────────────────
    #       check_extraction_budget raises HTTPException via APIError.raise_error.
    try:
        reserved_output = check_extraction_budget(
            input_tokens=input_tokens,
            schema_tokens=schema_row.schema_tokens,
            examples_tokens=schema_row.examples_tokens,
            custom_prompt_tokens=schema_row.custom_prompt_tokens,
            max_model_len=max_model_len,
        )
    except Exception as e:
        logger.error(e)
        raise

    # ── 5. Prompt assembly ────────────────────────────────────────────
    few_shot_block = render_few_shot_block(schema_row.examples)
    messages = build_messages(
        normalized_schema=schema_row.json_schema,
        few_shot_block=few_shot_block,
        input_text=body.text,
        custom_prompt=schema_row.custom_prompt,
    )


    async with concurrency_limiter:
        # ── 6. First vLLM call ────────────────────────────────────────────
        vllm_resp = await call_vllm_safe(
            messages, reserved_output, schema_row.json_schema, llm_endpoint, llm_model
        )

        choices = vllm_resp.get("choices", [])
        if not choices:
            msg = "vLLM returned an empty choices list."
            logger.error(msg)
            APIError.raise_error(ErrorCode.LLM_ERROR, msg)

        choice = choices[0]
        finish_reason: str = choice.get("finish_reason", "")

        # ── 7. Output-budget exceeded — retry once with 1.5× output_token_factor ─
        if finish_reason == "length":
            boosted_reserved_output = compute_reserved_output(
                schema_row.schema_tokens,
                output_token_factor=1.5 * settings.extract.output_token_factor,
            )
            logger.warning(
                "finish_reason=length on first call; retrying with boosted "
                "reserved_output=%d (was %d)",
                boosted_reserved_output,
                reserved_output,
            )
            vllm_resp = await call_vllm_safe(
                messages, boosted_reserved_output, schema_row.json_schema, llm_endpoint, llm_model
            )
            choices = vllm_resp.get("choices", [])
            if not choices:
                msg = "vLLM returned an empty choices list."
                logger.error(msg)
                APIError.raise_error(ErrorCode.LLM_ERROR, msg)
            choice = choices[0]
            finish_reason = choice.get("finish_reason", "")
            if finish_reason == "length":
                msg = (
                    "The model output was truncated because it reached the reserved "
                    "output token limit."
                )
                logger.error(f"{msg} (boosted_reserved_output={boosted_reserved_output})")
                APIError.raise_error(
                    ErrorCode.CONTEXT_LIMIT_EXCEEDED,
                    msg,
                    details={
                        "reserved_output_tokens": boosted_reserved_output,
                        "finish_reason": "length",
                    },
                )
            reserved_output = boosted_reserved_output

        raw_output: str = choice.get("message", {}).get("content", "") or ""
        usage = vllm_resp.get("usage", {})
        total_prompt_tokens: int = usage.get("prompt_tokens", 0)
        total_completion_tokens: int = usage.get("completion_tokens", 0)

        # ── 8. Server-side validation + one bounded retry ─────────────────
        parsed_output, validation_attempts, extra_pt, extra_ct = await validate_with_retry(
            raw_output, messages, reserved_output,
            schema_row.json_schema, llm_endpoint, llm_model,
        )
        total_prompt_tokens += extra_pt
        total_completion_tokens += extra_ct

    # ------------------------------------------------------------------
    # 9. Return response
    # ------------------------------------------------------------------
    processing_time_ms = int((time.monotonic() - t_start) * 1000)

    return JSONResponse(
        status_code=200,
        content={
            "data": {
                "extraction": parsed_output,
                "schema_id": schema_row.schema_id,
                "source": {
                    "input_type": "text",
                    "input_tokens": input_tokens,
                },
            },
            "meta": {
                "model": llm_model,
                "processing_time_ms": processing_time_ms,
                "validation_attempts": validation_attempts,
            },
            "usage": {
                "input_tokens": total_prompt_tokens,
                "output_tokens": total_completion_tokens,
                "total_tokens": total_prompt_tokens + total_completion_tokens,
            },
        },
    )



# ---------------------------------------------------------------------------
# POST /v1/extract/jobs — Submit an async extraction job (single or batch)
# ---------------------------------------------------------------------------

@router.post(
    "/jobs",
    dependencies=[Depends(require_role("write"))],
    status_code=202,
    response_model=JobCreatedResponse,
    responses={
        202: {"description": "Job accepted"},
        400: http_error_responses[400],
        404: http_error_responses[404],
        413: http_error_responses[413],
        415: http_error_responses[415],
        429: http_error_responses[429],
        500: http_error_responses[500],
        503: http_error_responses[503],
    },
    summary="Create async extraction job",
    description=(
        "Submit one or more `.txt` or `.md` files for asynchronous entity extraction "
        "against a registered schema.  Returns immediately with a `job_id`.\n\n"
        "**Form parameters:**\n"
        "- `files` (required): One or more `.txt` or `.md` files (no duplicates)\n"
        "- `schema_id` (optional): ID of a registered schema\n"
        "- `schema_name` (optional): Name of a registered schema\n"
        "- `json_schema` (optional): Ephemeral JSON Schema\n"
        "- `json_example` (optional): Ephemeral JSON example\n"
        "- `job_name` (optional): Human-readable label for the job\n"
        "\nEither `schema_id` or `schema_name` or `json_schema` or `json_example` must be provided.\n"
    ),
    tags=["jobs"],
    openapi_extra={
        "x-mcp": True,
        "requestBody": {
            "required": True,
            "content": {
                "multipart/form-data": {
                    "schema": {
                        "type": "object",
                        "required": ["files"],
                        "properties": {
                            "files": {
                                "type": "array",
                                "items": {
                                    "type": "string",
                                    "format": "binary",
                                },
                                "description": "One or more .txt or .md files to extract from (no duplicates)",
                            },
                            "schema_id": {
                                "type": "string",
                                "nullable": True,
                                "description": "ID of a registered schema",
                            },
                            "schema_name": {
                                "type": "string",
                                "nullable": True,
                                "description": "Name of a registered schema",
                            },
                            "json_schema": {
                                "type": "string",
                                "nullable": True,
                                "description": "Ephemeral JSON Schema (as a JSON string)",
                            },
                            "json_example": {
                                "type": "string",
                                "nullable": True,
                                "description": "Ephemeral JSON example (as a JSON string)",
                            },
                            "job_name": {
                                "type": "string",
                                "nullable": True,
                                "description": "Optional human-readable label for the job",
                            },
                        },
                    }
                },
            },
        }
    },
)
async def create_extract_job(
    files: List[UploadFile] = File(...),
    schema_id: Optional[str] = Form(None),
    schema_name: Optional[str] = Form(None),
    json_schema: Optional[str] = Form(None),
    json_example: Optional[str] = Form(None),
    job_name: Optional[str] = Form(None),
) -> JobCreatedResponse:
    """Validate, stage, record, and enqueue an async extraction job (single or batch)."""
    check_job_admission()

    # ------------------------------------------------------------------
    # 1. File count validation
    # ------------------------------------------------------------------
    if not files:
        msg = "At least one file is required."
        logger.error(msg)
        APIError.raise_error(ErrorCode.INVALID_REQUEST, msg)

    if len(files) > settings.extract.max_files_per_job:
        msg = (
            f"Too many files: {len(files)} submitted, maximum is "
            f"{settings.extract.max_files_per_job}."
        )
        logger.error(msg)
        APIError.raise_error(
            ErrorCode.REQUEST_TOO_LARGE,
            msg,
            details={"submitted": len(files), "limit": settings.extract.max_files_per_job},
        )

    # ------------------------------------------------------------------
    # 2. Per-file extension + content validation (all-or-nothing)
    # ------------------------------------------------------------------
    validated: list[tuple[str, str]] = []  # (filename, source_type)
    content_errors: list[dict] = []

    for idx, file in enumerate(files):
        filename = (file.filename or "").lower()
        is_valid, ext = validate_file_extension(filename)
        if not is_valid:
            raw_ext = os.path.splitext(filename)[1] or "unknown"
            msg = (
                f"Only .txt and .md files are accepted. "
                f"File at index {idx} ({filename!r}) has extension: {raw_ext}"
            )
            logger.error(msg)
            APIError.raise_error(ErrorCode.UNSUPPORTED_FILE_TYPE, msg)
        source_type = (ext or "").lstrip(".")
        validated.append((sanitize_basename(file.filename), source_type))

    # Duplicate filename check — compare sanitized basenames, since that is the
    # name each file is staged under (e.g. "file.txt" and "../other/file.txt"
    # would otherwise collide on disk).
    filenames_seen: set[str] = set()
    for idx, (filename, _) in enumerate(validated):
        safe_name = sanitize_basename(filename)
        if safe_name in filenames_seen:
            msg = (
                f"Duplicate filename detected at index {idx}: {filename!r}. "
                "All file names must be unique within a batch."
            )
            logger.error(msg)
            APIError.raise_error(ErrorCode.DUPLICATE_FILE, msg)
        filenames_seen.add(safe_name)

    # Content validation — collect all failures before rejecting
    for idx, file in enumerate(files):
        try:
            await validate_file_content(file)
        except HTTPException as exc:
            reason = (exc.detail.get("error", {}).get("message", str(exc.detail))
                      if isinstance(exc.detail, dict) else str(exc.detail))
            content_errors.append({
                "index": idx,
                "filename": validated[idx][0],
                "reason": reason,
            })

    if content_errors:
        logger.error(f"One or more files failed content validation: {content_errors}")
        APIError.raise_error(
            ErrorCode.INVALID_FILE_CONTENT,
            "One or more files failed content validation.",
            details=content_errors,
        )

    # ------------------------------------------------------------------
    # 3. Schema lookup
    # ------------------------------------------------------------------
    json_schema_dict: Optional[dict] = None
    if json_schema is not None:
        try:
            json_schema_dict = json.loads(json_schema)
        except json.JSONDecodeError as exc:
            APIError.raise_error(ErrorCode.INVALID_REQUEST, f"json_schema is not valid JSON: {exc}")

    json_example_dict: Optional[dict] = None
    if json_example is not None:
        try:
            json_example_dict = json.loads(json_example)
        except json.JSONDecodeError as exc:
            APIError.raise_error(ErrorCode.INVALID_REQUEST, f"json_example is not valid JSON: {exc}")

    llm_model_dict = get_llm_endpoint()
    llm_endpoint: str = llm_model_dict.get("llm_endpoint", "")

    try:
        schema_row = resolve_schema_input(
            schema_id=schema_id,
            schema_name=schema_name,
            json_schema=json_schema_dict,
            json_example=json_example_dict,
            llm_endpoint=llm_endpoint,
        )
    except SchemaValidationError as exc:
        APIError.raise_error(ErrorCode.INVALID_SCHEMA, str(exc))

    if schema_row.schema_id is None:
        # Ephemeral schema, register it to satisfy DB foreign key constraint
        ephemeral_id = f"ephemeral-{uuid.uuid4()}"
        ephemeral_name = f"ephemeral-{ephemeral_id}"
        db_row = db_repo.create_schema(
            schema_id=ephemeral_id,
            name=ephemeral_name,
            json_schema=schema_row.json_schema,
            schema_tokens=schema_row.schema_tokens,
            examples_tokens=schema_row.examples_tokens,
            custom_prompt_tokens=schema_row.custom_prompt_tokens,
            examples=schema_row.examples,
            custom_prompt=schema_row.custom_prompt,
            is_schema_inferred=True if json_example_dict is not None else False,
        )
        if db_row is None:
            APIError.raise_error(ErrorCode.DATABASE_ERROR,
                                 "Failed to register ephemeral schema for batch job.")
        schema_row = db_row

    resolved_schema_id = schema_row.schema_id
    if resolved_schema_id is None:
        APIError.raise_error(ErrorCode.DATABASE_ERROR, "Resolved schema ID is missing.")

    # ------------------------------------------------------------------
    # 4. Stage all files, create job + document rows
    # ------------------------------------------------------------------
    job_id = str(uuid.uuid4())
    try:
        stage_multiple_files(job_id, files)
    except IOError as exc:
        logger.error(f"Failed to stage files for job {job_id}: {exc}")
        APIError.raise_error(ErrorCode.FILE_STAGING_ERROR, "Failed to save uploaded files.")

    _success = False
    try:
        try:
            row = db_repo.create_job(
                job_id=job_id,
                schema_id=resolved_schema_id,
                schema_name=schema_name,
                job_name=job_name,
                submitted_at=datetime.now(timezone.utc),
                file_count=len(files),
            )
        except Exception as exc:
            logger.error(f"Unexpected DB error creating job {job_id}: {exc}")
            APIError.raise_error(ErrorCode.DATABASE_ERROR, "Failed to create job record.")

        if row is None:
            logger.error(f"Unable to create row in db for {job_id}")
            APIError.raise_error(ErrorCode.DATABASE_ERROR, "Failed to create job record.")

        # Insert one document row per file
        doc_entries = [
            {
                "doc_id": str(uuid.uuid4()),
                "filename": filename,
                "source_type": source_type,
            }
            for filename, source_type in validated
        ]
        ok = db_repo.create_documents(job_id, doc_entries)
        if not ok:
            logger.error(f"Unable to create row for documents in db for {job_id}, {doc_entries}")
            db_repo.delete_job(job_id)
            APIError.raise_error(ErrorCode.DATABASE_ERROR, "Failed to create document records.")

        _success = True
        asyncio.create_task(process_batch_job(job_id))
        logger.info(
            f"Accepted extraction job {job_id} (schema={schema_row.schema_id}, "
            f"files={len(files)}, job_name={job_name!r})"
        )
        return JobCreatedResponse(job_id=job_id, file_count=len(files))
    finally:
        if not _success:
            cleanup_staging_directory(job_id, settings.extract.staging_dir)


# ---------------------------------------------------------------------------
# GET /v1/extract/jobs — List jobs with pagination and filters
# ---------------------------------------------------------------------------

@router.get(
    "/jobs",
    dependencies=[Depends(require_role("read"))],
    response_model=JobsListResponse,
    responses={
        200: {"description": "Paginated job list"},
        400: http_error_responses[400],
        500: http_error_responses[500],
    },
    summary="List extraction jobs",
    description=(
        "Return a paginated list of extraction jobs.\n\n"
        "**Query parameters:**\n"
        "- `latest` (bool): Return only the most-recent job. Default: false\n"
        "- `limit` (int): Records per page (1–100). Default: 20\n"
        "- `offset` (int): Records to skip. Default: 0\n"
        "- `status` (string): Filter by `accepted`, `in_progress`, `completed`, "
        "`completed_with_errors`, or `failed`\n"
        "- `schema_id` (string): Filter jobs by schema ID\n"
        "- `schema_name` (string): Filter jobs by schema name\n"
    ),
    tags=["jobs"],
)
async def list_extract_jobs(
    latest: Optional[bool] = Query(default=None, description="Return only the most recent job"),
    limit: int = Query(default=20, ge=1, le=100, description="Records per page"),
    offset: int = Query(default=0, ge=0, description="Records to skip"),
    status: Optional[str] = Query(default=None, description="Status filter"),
    schema_id: Optional[str] = Query(default=None, description="Filter by schema_id"),
    schema_name: Optional[str] = Query(default=None, description="Filter by schema_name"),
) -> JobsListResponse:
    """Retrieve a list of extraction jobs with pagination and optional status/schema filtering."""
    _VALID_STATUSES = {s.value for s in JobStatus}
    if status is not None and status not in _VALID_STATUSES:
        msg = f"Invalid status value. Must be one of: {', '.join(sorted(_VALID_STATUSES))}"
        logger.error(msg)
        APIError.raise_error(ErrorCode.INVALID_PARAMETER, msg)

    rows, total = db_repo.list_jobs(
        status=status,
        schema_id=schema_id,
        schema_name=schema_name,
        limit=limit,
        offset=offset,
        latest=bool(latest),
    )

    data = [
        JobListItem(
            job_id=row.job_id,
            job_name=row.job_name,
            schema_id=row.schema_id,
            status=row.status,
            file_count=row.file_count,
            submitted_at=fmt_dt(row.submitted_at) or "",
            completed_at=fmt_dt(row.completed_at) or "",
        )
        for row in rows
    ]
    effective_limit = 1 if latest else limit
    effective_offset = 0 if latest else offset
    return JobsListResponse(
        pagination=PaginationInfo(total=total, limit=effective_limit, offset=effective_offset),
        data=data,
    )


# ---------------------------------------------------------------------------
# GET /v1/extract/jobs/{job_id} — Full job status
# ---------------------------------------------------------------------------

@router.get(
    "/jobs/{job_id}",
    dependencies=[Depends(require_role("read"))],
    response_model=JobDetailResponse,
    responses={
        200: {"description": "Job details"},
        404: http_error_responses[404],
        500: http_error_responses[500],
    },
    summary="Get job details",
    description=(
        "Retrieve the full status of a specific extraction job.\n\n"
    ),
    tags=["jobs"],
    openapi_extra={"x-mcp": True},
)
async def get_extract_job(job_id: str) -> JobDetailResponse:
    """Retrieve the full status and detail metadata of a specific extraction job."""
    row = db_repo.get_job_by_id(job_id)
    if row is None:
        msg = f"Job {job_id!r} not found."
        logger.error(msg)
        APIError.raise_error(ErrorCode.RESOURCE_NOT_FOUND, msg)

    doc_rows = db_repo.get_documents_by_job(job_id)

    if doc_rows:
        # Batch job — include per-document summary and progress counters
        documents = [
            BatchDocumentItem(
                doc_id=d.doc_id,
                filename=d.filename,
                status=d.status,
                error=d.error or "",
            )
            for d in doc_rows
        ]
        n_completed = sum(1 for d in doc_rows if d.status == DocumentStatus.COMPLETED)
        n_failed = sum(1 for d in doc_rows if d.status == DocumentStatus.FAILED)
        n_pending = sum(1 for d in doc_rows if d.status in (DocumentStatus.PENDING, DocumentStatus.IN_PROGRESS))

        return JobDetailResponse(
            job_id=row.job_id,
            job_name=row.job_name,
            schema_id=row.schema_id,
            status=row.status,
            documents=documents,
            file_count=row.file_count,
            files_completed=n_completed,
            files_failed=n_failed,
            files_pending=n_pending,
            metadata=row.job_metadata,
            submitted_at=fmt_dt(row.submitted_at) or "",
            completed_at=fmt_dt(row.completed_at) or "",
            error=row.error,
        )
    else:
        # Job exists but has no document rows — return the bare job status.
        return JobDetailResponse(
            job_id=row.job_id,
            job_name=row.job_name,
            schema_id=row.schema_id,
            status=row.status,
            documents=None,
            file_count=row.file_count,
            files_completed=None,
            files_failed=None,
            files_pending=None,
            metadata=row.job_metadata,
            submitted_at=fmt_dt(row.submitted_at) or "",
            completed_at=fmt_dt(row.completed_at) or "",
            error=row.error,
        )


# ---------------------------------------------------------------------------
# GET /v1/extract/jobs/{job_id}/results/{doc_id} — Per-document result
# ---------------------------------------------------------------------------

@router.get(
    "/jobs/{job_id}/results/{doc_id}",
    dependencies=[Depends(require_role("read"))],
    response_model=JobResultResponse,
    responses={
        200: {"description": "Extraction result for this document"},
        202: {"description": "Document still processing"},
        404: http_error_responses[404],
        410: {"description": "Document failed extraction"},
        500: http_error_responses[500],
    },
    summary="Get per-document extraction result",
    description=(
        "Retrieve the extraction result for a single document in a batch job.\n\n"
        "- **202** while the document is `pending` or `in_progress`.\n"
        "- **410** if the document failed — inspect the job resource for error details.\n"
        "- **404** if the job or document does not exist.\n"
        "- **200** with the result payload once the document is `completed`."
    ),
    tags=["jobs"],
    openapi_extra={"x-mcp": True},
)
async def get_document_result(job_id: str, doc_id: str):
    """Retrieve the extraction result for one document in a batch job."""
    # Verify parent job exists
    job_row = db_repo.get_job_by_id(job_id)
    if job_row is None:
        msg = f"Job {job_id!r} not found."
        logger.error(msg)
        APIError.raise_error(ErrorCode.RESOURCE_NOT_FOUND, msg)

    doc_row = db_repo.get_document_by_id(doc_id)
    if doc_row is None or doc_row.job_id != job_id:
        msg = f"Document {doc_id!r} not found in job {job_id!r}."
        logger.error(msg)
        APIError.raise_error(ErrorCode.RESOURCE_NOT_FOUND, msg)

    if doc_row.status in (DocumentStatus.PENDING, DocumentStatus.IN_PROGRESS):
        return JSONResponse(
            status_code=202,
            content={
                "message": "Document is still processing.",
                "job_id": job_id,
                "doc_id": doc_id,
                "status": doc_row.status,
            },
        )

    if doc_row.status == DocumentStatus.FAILED:
        return JSONResponse(
            status_code=410,
            content={
                "error": {
                    "code": "DOCUMENT_FAILED",
                    "message": (
                        f"Document {doc_id!r} failed extraction. "
                        f"Inspect GET /v1/extract/jobs/{job_id} for details."
                    ),
                    "status": 410,
                    "job_id": job_id,
                    "doc_id": doc_id,
                }
            },
        )

    # status == DocumentStatus.COMPLETED
    result_data = read_doc_result_file(job_id, doc_id)
    if result_data is None:
        logger.error(f"Result file missing for completed doc {doc_id} in job {job_id}")
        APIError.raise_error(ErrorCode.INTERNAL_SERVER_ERROR,
                             "Result file not found for completed document.")

    payload = build_result_payload(job_row, doc_row, result_data)
    return JobResultResponse(
        data=payload["data"],
        status=payload["status"],
        meta=payload["meta"],
        usage=payload["usage"],
    )


# ---------------------------------------------------------------------------
# GET /v1/extract/jobs/{job_id}/results/{doc_id}/download — Download result
# ---------------------------------------------------------------------------

@router.get(
    "/jobs/{job_id}/results/{doc_id}/download",
    dependencies=[Depends(require_role("read"))],
    responses={
        200: {"description": "Result JSON file download"},
        404: http_error_responses[404],
        410: {"description": "Document failed extraction"},
        500: http_error_responses[500],
    },
    summary="Download per-document extraction result",
    description=(
        "Download the extraction result for a single document as a `.json` file.\n\n"
        "- **410** if the document failed extraction.\n"
        "- **404** if the job, document, or result file does not exist."
    ),
    tags=["jobs"],
)
async def download_document_result(job_id: str, doc_id: str):
    """Download the extraction result JSON for one document in a batch job."""
    job_row = db_repo.get_job_by_id(job_id)
    if job_row is None:
        msg = f"Job {job_id!r} not found."
        logger.error(msg)
        APIError.raise_error(ErrorCode.RESOURCE_NOT_FOUND, msg)

    doc_row = db_repo.get_document_by_id(doc_id)
    if doc_row is None or doc_row.job_id != job_id:
        msg = f"Document {doc_id!r} not found in job {job_id!r}."
        logger.error(msg)
        APIError.raise_error(ErrorCode.RESOURCE_NOT_FOUND, msg)

    if doc_row.status == DocumentStatus.FAILED:
        return JSONResponse(
            status_code=410,
            content={
                "error": {
                    "code": "DOCUMENT_FAILED",
                    "message": (
                        f"Document {doc_id!r} failed extraction. "
                        f"Inspect GET /v1/extract/jobs/{job_id} for details."
                    ),
                    "status": 410,
                }
            },
        )

    if doc_row.status != DocumentStatus.COMPLETED:
        msg = f"No result available for document {doc_id!r} (status={doc_row.status!r})."
        logger.error(msg)
        APIError.raise_error(ErrorCode.RESOURCE_NOT_FOUND, msg)

    result_data = read_doc_result_file(job_id, doc_id)
    if result_data is None:
        msg = f"Result file not found for document {doc_id!r}."
        logger.error(msg)
        APIError.raise_error(ErrorCode.RESOURCE_NOT_FOUND, msg)

    filename_stem = os.path.splitext(doc_row.filename)[0]
    download_filename = f"{filename_stem}_result.json"

    return Response(
        content=json.dumps(result_data, indent=2),
        media_type="application/json",
        headers={
            "Content-Disposition": f'attachment; filename="{download_filename}"',
        },
    )


# ---------------------------------------------------------------------------
# DELETE /v1/extract/jobs/{job_id} — Delete a single job
# ---------------------------------------------------------------------------

@router.delete(
    "/jobs/{job_id}",
    dependencies=[Depends(require_role("write"))],
    status_code=204,
    responses={
        204: {"description": "Job and result deleted"},
        404: http_error_responses[404],
        409: http_error_responses[409],
        500: http_error_responses[500],
    },
    summary="Delete extraction job",
    description=(
        "Delete a job record and its result file(s).  "
        "Returns **409 Conflict** if the job is `accepted` or `in_progress`."
    ),
    tags=["jobs"],
)
async def delete_extract_job(job_id: str) -> Response:
    """Delete a specific completed or failed extraction job record and its associated result files."""
    row = db_repo.get_job_by_id(job_id)
    if row is None:
        msg = f"Job {job_id!r} not found."
        logger.error(msg)
        APIError.raise_error(ErrorCode.RESOURCE_NOT_FOUND, msg)

    if row.status not in (JobStatus.COMPLETED, JobStatus.COMPLETED_WITH_ERRORS, JobStatus.FAILED):
        msg = f"Cannot delete active job {job_id!r}. Current status: {row.status}."
        logger.error(msg)
        APIError.raise_error(ErrorCode.RESOURCE_LOCKED, msg)

    delete_job_files(job_id)

    success = db_repo.delete_job(job_id)
    if not success:
        msg = "Failed to delete job from database."
        logger.error(f"Failed to delete job {job_id} from database.")
        APIError.raise_error(ErrorCode.INTERNAL_SERVER_ERROR, msg)

    logger.info(f"Deleted job {job_id!r}")
    return Response(status_code=204)


# ---------------------------------------------------------------------------
# DELETE /v1/extract/jobs — Bulk delete (confirm=true required)
# ---------------------------------------------------------------------------

@router.delete(
    "/jobs",
    dependencies=[Depends(require_role("admin"))],
    status_code=204,
    responses={
        204: {"description": "All jobs and results deleted"},
        400: http_error_responses[400],
        409: http_error_responses[409],
        500: http_error_responses[500],
    },
    summary="Bulk delete all extraction jobs",
    description=(
        "Delete **all** extraction job records, result files, and any "
        "remaining staging directories.\n\n"
        "Requires `?confirm=true`.\n\n"
        "Returns **409 Conflict** if any job is `accepted` or `in_progress`."
    ),
    tags=["jobs"],
)
async def bulk_delete_extract_jobs(
    confirm: Optional[str] = Query(
        default=None,
        description="Must be 'true' to confirm destructive bulk deletion",
    ),
) -> Response:
    """Delete all extraction jobs and their result files after receiving explicit confirmation."""
    if confirm != "true":
        msg = "Bulk delete requires ?confirm=true."
        logger.error(msg)
        APIError.raise_error(ErrorCode.INVALID_REQUEST, msg)

    if db_repo.has_active_jobs():
        msg = (
            "Cannot bulk-delete: one or more active jobs exist. "
            "Wait for them to complete or cancel them individually."
        )
        logger.error(msg)
        APIError.raise_error(ErrorCode.RESOURCE_LOCKED, msg)

    delete_all_job_files()

    success = db_repo.delete_all_jobs()
    if not success:
        msg = "Failed to delete jobs from database."
        logger.error(msg)
        APIError.raise_error(ErrorCode.INTERNAL_SERVER_ERROR, msg)

    logger.info("Bulk deleted all extraction jobs")
    return Response(status_code=204)
