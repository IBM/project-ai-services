import asyncio
import logging
import os
import uuid
from contextlib import asynccontextmanager

import uvicorn
from fastapi import Depends, FastAPI, HTTPException, Request, Response, status
from fastapi.responses import RedirectResponse

from common.misc_utils import set_log_level

# Set log level before importing application modules so their loggers inherit the level
log_level = logging.INFO
level = os.getenv("LOG_LEVEL", "").removeprefix("--").lower()
if level != "":
    if "debug" in level:
        log_level = logging.DEBUG
    elif "info" not in level:
        logging.warning(f"Unknown LOG_LEVEL passed: '{level}', using default INFO level")
set_log_level(log_level)

import common.db_utils as db
from common.auth import AuthConfigError, AuthMiddleware, get_verifier, require_role
from common.auth.openapi import add_bearer_auth_to_openapi
from common.misc_utils import get_embedding_endpoint, get_reranker_endpoint, set_request_id, create_llm_session
from common.error_utils import APIError, ErrorCode, http_error_responses, http_exception_handler
from common.llm_utils import LLM_CALL_ERRORS, raise_llm_error
from common.validation_utils import validate_query_length as _validate_query_length
from common.retry_utils import retry_on_transient_error
from similarity.settings import settings
from similarity.similarity_utils import (
    SimilaritySearchRequest,
    SimilaritySearchResponse,
    SimilaritySearchResult,
    perform_similarity_search,
)

vectorstore = None
emb_model_dict: dict = {}
reranker_model_dict: dict = {}


def _initialize_models():
    global emb_model_dict, reranker_model_dict
    emb_model_dict = get_embedding_endpoint()
    reranker_model_dict = get_reranker_endpoint()


@retry_on_transient_error(max_retries=5, initial_delay=2.0, backoff_multiplier=2.0, max_delay=30.0)
def _initialize_vectorstore():
    """
    Initialize the vector store with retry logic for OpenSearch connection.
    Uses the common retry mechanism to handle cases where OpenSearch is not ready during service startup.
    Retries up to 5 times with exponential backoff (2s, 4s, 8s, 16s, 30s).
    """
    global vectorstore
    vectorstore = db.get_vector_store()
    logging.info("Successfully initialized vector store connection")


@asynccontextmanager
async def lifespan(app: FastAPI):
    """Manage application lifespan events (startup and shutdown).

    Sets up the global LLM connection pool, resolves endpoint configurations for
    retrieval models, and initializes the vector store connection.
    """
    # Fail closed: refuse to start without a complete, safe auth configuration. The catalog
    # need not be reachable yet; /ready reports that.
    try:
        get_verifier()
    except AuthConfigError as exc:
        logging.error(f"Startup aborted, authentication is not configured: {exc}")
        raise

    create_llm_session(pool_maxsize=10)
    _initialize_models()
    await asyncio.to_thread(_initialize_vectorstore)
    yield

tags_metadata = [
    {
        "name": "similarity",
        "description": "Vector similarity search operations"
    },
    {
        "name": "monitoring",
        "description": "Health checks and service status"
    }
]

app = FastAPI(
    lifespan=lifespan,
    title="AI-Services Similarity Search API",
    description=(
        "Vector similarity search against the vector store with optional reranking."
    ),
    version="1.0.0",
    openapi_tags=tags_metadata,
    # Swagger UI at /docs is public (see AuthMiddleware); "/" below serves it behind auth.
    docs_url="/docs",
    swagger_ui_oauth2_redirect_url=None,
    redoc_url=None,
)

app.add_exception_handler(HTTPException, http_exception_handler)


@app.middleware("http")
async def add_request_id(request: Request, call_next):
    """Middleware to extract or generate a unique Request ID for tracing.

    Sets the request ID in thread-local or task-local context and appends it to
    the outgoing response headers.
    """
    request_id = request.headers.get("X-Request-ID", str(uuid.uuid4()))
    set_request_id(request_id)
    response = await call_next(request)
    response.headers["X-Request-ID"] = request_id
    return response


# Added last, so it is the outermost layer: every request is authenticated (deny by
# default) before any other middleware or route code runs, and before a body is read.
app.add_middleware(AuthMiddleware)
add_bearer_auth_to_openapi(app, service="similarity")


@app.get("/", include_in_schema=False)
def swagger_root():
    """Redirect root path to Swagger documentation."""
    return RedirectResponse(url="/docs", status_code=status.HTTP_307_TEMPORARY_REDIRECT)


@app.post(
    "/v1/similarity-search",
    response_model=SimilaritySearchResponse,
    dependencies=[Depends(require_role("read"))],
    responses={
        400: http_error_responses[400],
        401: http_error_responses[401],
        500: http_error_responses[500],
        503: http_error_responses[503],
    },
    tags=["similarity"],
    openapi_extra={"x-mcp": True},
    operation_id="similarity_search",
    summary="Vector similarity search",
    description=(
        "Performs vector similarity search against the vector store.\n\n"
        "| `mode` | Score type |\n"
        "|--------|------------|\n"
        "| `dense` (default) | Cosine similarity (0-1) |\n"
        "| `sparse` | BM25 |\n"
        "| `hybrid` | Hybrid |\n\n"
        "| `rerank` | Latency |\n"
        "|----------|----------|\n"
        "| `false` (default) | Low |\n"
        "| `true` | Medium |\n\n"
        "**`top_k`** defaults to `NUM_CHUNKS_POST_SEARCH` "
        f"(currently {settings.similarity.num_chunks_post_search}) if not provided.\n\n"
        "## Performance Timing Headers\n\n"
        "The response includes timing information in custom headers:\n\n"
        "- **`X-Retrieve-Time`**: Time taken for document retrieval (seconds)\n"
        "- **`X-Rerank-Time`**: Time taken for reranking (seconds, only if rerank=true)\n"
        "- **`X-Total-Time`**: Total processing time (seconds)\n\n"
        "These headers enable cross-service performance monitoring and can be used by clients "
        "to track and optimize search performance."
    ),
    response_description="Documents ranked by descending score, with score_type indicating the scoring method used. Performance metrics available in response headers."
)
async def similarity_search(req: SimilaritySearchRequest, response: Response) -> SimilaritySearchResponse:
    """Perform a vector similarity search against the vector store.

    Validates inputs, executes the requested retrieval mode (dense, sparse, or hybrid),
    runs reranking if requested, and formats the matching document chunks. Includes performance
    metrics in response headers.
    """
    if not req.query or not req.query.strip():
        APIError.raise_error(ErrorCode.EMPTY_INPUT, "query is required")

    if req.mode not in ["dense", "sparse", "hybrid"]:
        APIError.raise_error(ErrorCode.INVALID_PARAMETER, "mode must be one of: dense, sparse, hybrid")
    try:
        emb_model = emb_model_dict["emb_model"]
        emb_endpoint = emb_model_dict["emb_endpoint"]
        emb_max_model_len = emb_model_dict["max_model_len"]

        # reuses the same token-length guard as /reference and /v1/chat/completions.
        # keeps the query-too-long behaviour consistent across all retrieval endpoints rather than each one inventing its own limit.
        is_valid, error_msg = await asyncio.to_thread(
            _validate_query_length, req.query, emb_endpoint, settings.similarity.max_query_token_length
        )
        if not is_valid:
            APIError.raise_error(ErrorCode.INVALID_REQUEST, error_msg)

        top_k = req.top_k

        # reranker config when the caller actually asked for it.
        # avoids a KeyError if RERANKER_ENDPOINT / RERANKER_MODEL env vars are not set in a deployment that doesn't need reranking.
        reranker_model = reranker_model_dict.get("reranker_model") if req.rerank else None
        reranker_endpoint = reranker_model_dict.get("reranker_endpoint") if req.rerank else None

        docs, scores, score_type, perf_stat_dict = await asyncio.to_thread(
            perform_similarity_search,
            req.query,
            emb_model,
            emb_endpoint,
            emb_max_model_len,
            vectorstore,
            top_k,
            req.rerank,
            req.mode,
            reranker_model,
            reranker_endpoint,
        )

    except db.VectorStoreNotReadyError:
        APIError.raise_error(ErrorCode.VECTOR_STORE_NOT_READY, "Index is empty. Ingest documents first.")
    except HTTPException:
        # Already a structured client error (for example the query-too-long 400).
        raise
    except LLM_CALL_ERRORS as exc:
        logging.exception("Similarity search failed")
        raise_llm_error(exc, "Embedding or reranker service error")
    except Exception:
        # Details go to the log, never to the client.
        logging.exception("Similarity search failed")
        APIError.raise_error(ErrorCode.INTERNAL_SERVER_ERROR)

    results = [
        SimilaritySearchResult(
            page_content=doc.get("page_content", ""),
            filename=doc.get("filename", ""),
            type=doc.get("type", ""),
            source=doc.get("source", ""),
            chunk_id=str(doc.get("chunk_id", "")),
            score=float(score),
        )
        for doc, score in zip(docs, scores)
    ]

    # Add timing information to response headers
    response.headers["X-Retrieve-Time"] = str(perf_stat_dict.get("retrieve_time", 0.0))
    if "rerank_time" in perf_stat_dict:
        response.headers["X-Rerank-Time"] = str(perf_stat_dict["rerank_time"])
    total_time = sum(v for v in perf_stat_dict.values() if v is not None)
    response.headers["X-Total-Time"] = str(total_time)

    return SimilaritySearchResponse(
        score_type=score_type,
        results=results
    )


@app.get(
    "/health",
    tags=["monitoring"],
    summary="Health check",
    description="Returns 200 when the service is running.",
)
async def health():
    """Perform a basic health check.

    Returns:
        dict: A dictionary indicating the service is running and healthy.
    """
    return {"status": "ok"}


@app.get(
    "/ready",
    tags=["monitoring"],
    summary="Readiness check",
    description="Returns 200 when the service can verify tokens, that is, the JWKS keys are available.",
)
async def readiness_check():
    """Perform a readiness check requiring one JWKS fetch."""
    try:
        await get_verifier().jwks.check()
    except Exception as exc:
        logging.error(f"Readiness check failed, JWKS is unavailable: {exc}")
        raise HTTPException(
            status_code=status.HTTP_503_SERVICE_UNAVAILABLE,
            detail="JWKS is unavailable",
        )
    return {"status": "ready"}


if __name__ == "__main__":
    port = int(os.getenv("PORT", "7000"))
    uvicorn.run(app, host="0.0.0.0", port=port)

