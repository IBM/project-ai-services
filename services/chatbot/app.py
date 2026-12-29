import os
import logging
import asyncio
import uuid
from typing import Optional
from urllib.parse import quote
from fastapi import FastAPI, Request, HTTPException, Header, Depends, status
from fastapi.responses import RedirectResponse, StreamingResponse, Response
import json
import requests
from concurrent.futures import ThreadPoolExecutor
from contextlib import asynccontextmanager
from asyncio import BoundedSemaphore
import uvicorn
from starlette.concurrency import iterate_in_threadpool
from lingua import Language

from common.auth import AuthConfigError, AuthMiddleware, get_verifier, require_role
from common.auth.openapi import add_bearer_auth_to_openapi
from common.misc_utils import set_log_level, get_logger
from common.lang_utils import detect_language, LanguageCodes, get_max_tokens_map

from chatbot.settings import settings, get_history_token_budget
from chatbot.conversation_utils import get_conversation_context, truncate_history_by_tokens
from chatbot.query_rephrasing import rephrase_query_with_context

set_log_level(settings.common.app.log_level)
logger = get_logger("chatbot")

from common.diagnostic_logger import setup_comprehensive_crash_handler
import common.db_utils as db
from common.misc_utils import get_llm_endpoint, set_request_id, create_llm_session, configure_uvicorn_logging
from common.llm_utils import query_vllm_stream, query_vllm_non_stream, query_vllm_models, query_gateway_key_info, tokenize_with_llm
from common.perf_utils import perf_registry
from common.error_utils import APIError, ErrorCode, http_error_responses, http_exception_handler
from chatbot.backend_utils import search_only, validate_query_length
from chatbot.response_utils import (
    ChatCompletionRequest,
    ChatCompletionResponse,
    ChatCompletionWithDocsResponse,
    ChatChoice,
    ChatMessage,
    DBStatusResponse,
    HealthResponse,
    ModelsResponse,
    PerfMetricsResponse,
)

vectorstore = None
vectorstore_lock = asyncio.Lock()

# Globals to be set dynamically
llm_model_dict = {}

# Language-specific messages
NO_DOCUMENTS_FOUND_MESSAGES = {
    "EN": "No documents found in the knowledge base for this query.",
    "DE": "Für diese Anfrage wurden keine Dokumente in der Wissensdatenbank gefunden.",
    "IT": "Nessun documento trovato nella base di conoscenza per questa richiesta.",
    "FR": "Aucun document trouvé dans la base de connaissances pour cette requête.",
    "JA": "このクエリに対してナレッジベースにドキュメントが見つかりませんでした。",
}

concurrency_limiter = BoundedSemaphore(settings.common.llm.max_batch_size)

# Threads kept beyond max_batch_size for requests that are not admitted through the
# concurrency limiter (/v1/models, /db-status, ...).
EXECUTOR_HEADROOM = 8

def initialize_models():
    """Initialize the LLM endpoint configuration.

    Retrieves model details (endpoint, model name, and maximum token length)
    and caches them in a global variable. Embedding and reranking are done by the
    similarity service, so the chatbot needs no endpoint for them.
    """
    global llm_model_dict
    llm_model_dict = get_llm_endpoint()

def initialize_vectorstore():
    """Initialize the global vectorstore instance.

    Retrieves the configured vector store from the database module.
    """
    global vectorstore
    vectorstore = db.get_vector_store()

async def ensure_vectorstore_initialized():
    """Lazy initialization of vectorstore on first request.

    Note: This lazy initialization approach is used to facilitate OpenShift deployments,
    allowing the application to start successfully even when the vector store is not
    immediately available.
    """
    global vectorstore
    if vectorstore is None:
        async with vectorstore_lock:
            # Double-check pattern to avoid race conditions
            if vectorstore is None:
                logger.info("Initializing vectorstore on first request...")
                initialize_vectorstore()
                logger.info("Vectorstore initialized successfully")

diagnostic_logger, stderr_monitor, signal_handler = setup_comprehensive_crash_handler(logging.getLogger("chatbot"))

@asynccontextmanager
async def lifespan(app):
    """Manage application lifespan events (startup and shutdown).

    Sets up uvicorn logging configuration, creates a global connection pool
    for the LLM session, and pre-initializes model configurations.
    """
    # Fail closed: refuse to start without a complete, safe auth configuration. The catalog
    # need not be reachable yet; /ready reports that.
    try:
        get_verifier()
    except AuthConfigError as exc:
        logger.error(f"Startup aborted, authentication is not configured: {exc}")
        raise

    filtered_paths = ['/health', '/ready']
    configure_uvicorn_logging(settings.common.app.log_level, filtered_paths)
    create_llm_session(pool_maxsize=settings.common.llm.max_batch_size)
    # asyncio.to_thread uses the loop's default executor, which has min(32, cpu + 4) threads.
    # An admitted chat request uses one such thread at a time, so size it for max_batch_size
    # requests plus headroom instead of letting them queue on a small default.
    executor = ThreadPoolExecutor(
        max_workers=settings.common.llm.max_batch_size + EXECUTOR_HEADROOM,
        thread_name_prefix="chatbot-worker",
    )
    asyncio.get_running_loop().set_default_executor(executor)
    initialize_models()
    yield
    executor.shutdown(wait=False)
    stderr_monitor.stop()

# OpenAPI tags metadata for endpoint organization
tags_metadata = [
    {
        "name": "retrieval",
        "description": "Document retrieval and search operations using semantic search"
    },
    {
        "name": "chat",
        "description": "Chat completion with RAG (Retrieval-Augmented Generation)"
    },
    {
        "name": "models",
        "description": "LLM model information and management"
    },
    {
        "name": "monitoring",
        "description": "Performance metrics, health checks, and database status"
    }
]

app = FastAPI(
    lifespan=lifespan,
    title="AI-Services Chatbot API",
    description="""RAG-based chatbot API with document retrieval, reranking, and LLM-powered responses.

**Key Features**:
- **Conversational RAG**: Multi-turn conversations with automatic context management and query rephrasing
- **Semantic Search**: Vector-based document retrieval with reranking for improved relevance
- **Streaming Support**: Real-time token generation for responsive user experience
- **Multi-language**: Automatic language detection (English, German, French, Italian, Japanese supported)
- **Performance Metrics**: Detailed timing and token usage tracking

**Authentication**: Every endpoint except `/docs`, `/health`, `/ready` and `/openapi.json` requires a catalog-issued
Bearer token (`Authorization: Bearer <token>`) for the `chat` service. The vLLM API key is a
deployment secret and is never taken from the request.
""",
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
add_bearer_auth_to_openapi(app, service="chat")


def _vllm_api_key() -> str | None:
    """The vLLM API key, from the deployment secret only. Never taken from the request."""
    return settings.common.llm.api_key.get_secret_value() or None


@app.get("/", include_in_schema=False)
def swagger_root():
    """Redirect root path to Swagger documentation."""
    return RedirectResponse(url="/docs", status_code=status.HTTP_307_TEMPORARY_REDIRECT)

_SPECIAL_TOKENS = frozenset(["[/assistant]", "</s>", "<|endoftext|>", "<|im_end|>"])

def get_stop_words_with_special_tokens(request_stop_words):
    """
    Add common special tokens to stop words to prevent them from appearing in responses.

    Args:
        request_stop_words: Stop words from the request (can be None, list, or string)

    Returns:
        List of stop words including special tokens
    """
    stop_words = list(request_stop_words) if request_stop_words else []
    existing = set(stop_words)
    for token in _SPECIAL_TOKENS:
        if token not in existing:
            stop_words.append(token)
    return stop_words

@app.get(
    "/v1/models",
    response_model=ModelsResponse,
    responses={401: http_error_responses[401], 403: http_error_responses[403], 503: http_error_responses[503]},
    tags=["models"],
    summary="List LLM models",
    description="List available models from the configured vLLM endpoint.",
    dependencies=[Depends(require_role("read"))],
)
async def list_models():
    """List available LLM models. The vLLM API key comes from the deployment, not the caller."""
    logger.debug("List models..")

    try:
        llm_endpoint = llm_model_dict['llm_endpoint']
        return await asyncio.to_thread(query_vllm_models, llm_endpoint, _vllm_api_key())
    except Exception as e:
        logger.error(f"Listing models failed: {e}", exc_info=True)
        APIError.raise_error(ErrorCode.INTERNAL_SERVER_ERROR, "An unexpected error occurred")


@app.get(
    "/v1/perf_metrics",
    response_model=PerfMetricsResponse,
    responses={401: http_error_responses[401], 404: http_error_responses[404]},
    tags=["monitoring"],
    summary="Get performance metrics",
    description="Return collected performance metrics for recent chat completion and retrieval calls. If request ID is provided, returns only that metric.",
    dependencies=[Depends(require_role("admin"))],
)
def get_perf_metrics(request_id: Optional[str] = None) -> PerfMetricsResponse:
    """
    Retrieve performance metrics for API requests.

    Query Parameters:
        request_id: Optional request ID to filter metrics. If provided, returns only that metric.
                   If omitted, returns all recent metrics (up to 1000 most recent).

    Returns:
        PerfMetricsResponse containing a list of performance metrics.

    Raises:
        HTTPException: 404 if request_id is specified but not found.
    """
    if request_id:
        metric = perf_registry.get_metric_by_request_id(request_id)
        if metric is None:
            APIError.raise_error(ErrorCode.RESOURCE_NOT_FOUND, f"No metric found for request_id: {request_id}")
        return PerfMetricsResponse(metrics=[metric])
    metrics = perf_registry.get_metrics()
    return PerfMetricsResponse(metrics=metrics)

async def locked_stream(stream_g, perf_stat_dict, docs=None):
    """Asynchronously iterates through a stream generator and yields chunks.

    Handles any exceptions raised during streaming and yields a formatted
    error chunk response if a failure occurs mid-stream.
    """
    try:
        if docs:
            docs_chunk = {
                'choices': [],
                'docs': docs
            }
            yield f"data: {json.dumps(docs_chunk)}\n\n"
        async for chunk in iterate_in_threadpool(stream_g):
            yield chunk
    except Exception as e:
        logger.error(f"Error in streaming response: {str(e)}", exc_info=True)
        
        # Determine error status code
        status_code = 500  # Default to internal server error
        if isinstance(e, HTTPException):
            status_code = e.status_code
        elif hasattr(e, 'status_code'):
            status_code = getattr(e, 'status_code', 500)
        
        # Send error chunk with status information
        error_chunk = {
            'error': {
                'status': status_code,
                'type': 'stream_error'
            }
        }
        yield f"data: {json.dumps(error_chunk)}\n\n"
        yield "data: [DONE]\n\n"
    finally:
        perf_registry.add_metric(perf_stat_dict)
        # Slot acquired by chat_completion, whose ownership passed to this stream
        concurrency_limiter.release()


def _stream_error_response(message: str, status_code: int = 200) -> StreamingResponse:
    """Return a one-shot SSE StreamingResponse carrying a plain error message."""
    async def _gen():
        yield f"data: {json.dumps({'choices': [{'delta': {'content': message}}]})}\n\n"
    return StreamingResponse(_gen(), media_type="text/event-stream", status_code=status_code)


@app.post(
    "/v1/chat/completions",
    response_model=ChatCompletionResponse,
    tags=["chat"],
    operation_id="chat_completion",
    dependencies=[Depends(require_role("read"))],
    summary="Chat with RAG",
    description="""Generate chat completions grounded in retrieved documents using RAG (Retrieval-Augmented Generation).

**Conversational Mode**: Supports multi-turn conversations by passing message history. The system automatically:
- Extracts the current query from the last message
- Uses previous messages as conversation context
- Rephrases the current query based on conversation history for better retrieval
- Maintains context-aware responses across turns

**Features**:
- Single-turn queries: Pass one message for standalone questions
- Multi-turn conversations: Pass message array with history for context-aware responses
- Streaming: Set `stream=true` for real-time token generation
- Language detection: Automatically detects query language (English, German, French, Italian, Japanese supported)
- Query rephrasing: Automatically rephrases follow-up questions using conversation context

**Authentication**: Requires a catalog-issued Bearer token for the `chat` service. The vLLM API key is a deployment secret and is not accepted from the request.

**Reference Documents**: Set the `include_docs=true` query parameter to also receive the retrieved documents. Non-streaming responses add a `docs` field; streaming responses emit a leading `data: {"choices":[],"docs":[...]}` event. Without it, the response is unchanged.

**Concurrency**: At most `max_batch_size` (32 by default) chat requests are processed at the same time. When all slots are taken the request is rejected immediately with `429 SERVER_BUSY`, for both streaming and non-streaming requests, before any retrieval or LLM call is made. Retry shortly.

**Response Headers**:
- `X-Rephrased-Query`: Contains the rephrased query when conversation history is used (only if different from original)
- `X-Request-ID`: Unique request identifier for tracking and metrics
""",
    openapi_extra={
        "x-mcp": True,
        "requestBody": {
            "content": {
                "application/json": {
                    "examples": {
                        "single_turn": {
                            "summary": "Single-turn query",
                            "description": "Simple query without conversation history",
                            "value": {
                                "messages": [
                                    {
                                        "role": "user",
                                        "content": "What is artificial intelligence?"
                                    }
                                ],
                                "max_tokens": 512,
                                "temperature": 0.7,
                                "stream": False
                            }
                        },
                        "multi_turn": {
                            "summary": "Multi-turn conversation",
                            "description": "Query with conversation history for context-aware responses",
                            "value": {
                                "messages": [
                                    {
                                        "role": "user",
                                        "content": "What is machine learning?"
                                    },
                                    {
                                        "role": "assistant",
                                        "content": "Machine learning is a subset of artificial intelligence that enables systems to learn and improve from experience without being explicitly programmed."
                                    },
                                    {
                                        "role": "user",
                                        "content": "Can you give me some examples?"
                                    }
                                ],
                                "max_tokens": 512,
                                "temperature": 0.7,
                                "stream": False
                            }
                        },
                        "streaming": {
                            "summary": "Streaming response",
                            "description": "Request with streaming enabled for real-time token generation",
                            "value": {
                                "messages": [
                                    {
                                        "role": "user",
                                        "content": "Explain neural networks in simple terms"
                                    }
                                ],
                                "max_tokens": 512,
                                "temperature": 0.7,
                                "stream": True
                            }
                        }
                    }
                }
            }
        }
    },
    responses={
        200: {
            "description": "Successful Response",
            "content": {
                "application/json": {
                    "example": {
                        "choices": [
                            {
                                "message": {
                                    "content": "Based on the retrieved documents, artificial intelligence (AI) is the simulation of human intelligence processes by machines, especially computer systems. These processes include learning, reasoning, and self-correction."
                                }
                            }
                        ]
                    }
                },
                "text/event-stream": {
                    "schema": {
                        "type": "string",
                        "description": "Server-Sent Events stream. Each event is formatted as: data: {JSON}\\n\\n. Stream ends with data: [DONE]\\n\\n"
                    },
                    "example": 'data: {"choices":[{"delta":{"content":"Based on"}}]}\n\ndata: {"choices":[{"delta":{"content":" the retrieved"}}]}\n\ndata: {"choices":[{"delta":{"content":" documents,"}}]}\n\ndata: {"choices":[{"delta":{"content":" artificial"}}]}\n\ndata: {"choices":[{"delta":{"content":" intelligence..."}}]}\n\ndata: [DONE]\n\n'
                }
            }
        },
        400: http_error_responses[400],
        401: http_error_responses[401],
        403: http_error_responses[403],
        429: http_error_responses[429],
        500: http_error_responses[500],
        503: http_error_responses[503]
    }
)
async def chat_completion(req: ChatCompletionRequest, include_docs: bool = False) -> ChatCompletionResponse | StreamingResponse | Response:
    """Generate a chat completion response using Retrieval-Augmented Generation (RAG).

    Performs query validation, language detection, document retrieval from the
    vector store, reranking, prompt construction, and invokes the LLM endpoint.
    Supports both standard and streaming responses.
    """
    # The vLLM key is the deployment's, never the caller's: the inbound Authorization header
    # is a catalog token and is not forwarded.
    api_key = _vllm_api_key()

    if not req.messages:
        APIError.raise_error(ErrorCode.EMPTY_INPUT, "messages can't be empty")

    current_query, previous_messages = get_conversation_context(req.messages)

    # Validate query is not empty
    if not current_query or not current_query.strip():
        APIError.raise_error(ErrorCode.EMPTY_INPUT, "Query cannot be empty")

    # Detect language from current query (stateless - detect on every message)
    try:
        query_lang = detect_language(current_query)
        
        # Fallback to English if unsupported language detected
        if query_lang not in LanguageCodes.supported_languages():
            logger.debug(
                f"Unsupported language detected ({query_lang}). "
                "Falling back to English."
            )
            query_lang = LanguageCodes.ENGLISH
        
        logger.debug(f"Detected language for current message: {query_lang}")
        
    except Exception as e:
        logger.warning(
            f"Language detection failed: {e}. "
            "Falling back to English."
        )
        query_lang = LanguageCodes.ENGLISH

    # Ensure vectorstore is initialized on first request
    if vectorstore is None:
        await ensure_vectorstore_initialized()

    # Admit the request before any call to vLLM (tokenize, rephrase, generate), so at most
    # max_batch_size requests are in flight and a rejected one costs nothing. The slot is
    # held until the response is complete (see the finally below and locked_stream).
    if concurrency_limiter.locked():
        APIError.raise_error(ErrorCode.SERVER_BUSY, "Try again shortly.")
    await concurrency_limiter.acquire()
    slot_owned_by_stream = False

    try:
        llm_model = llm_model_dict['llm_model']
        llm_endpoint = llm_model_dict['llm_endpoint']


        # Validate query length
        is_valid, error_msg, query_token_count = await asyncio.to_thread(
            validate_query_length, current_query, llm_endpoint, api_key
        )
        if not is_valid:
            # Return streaming error response for consistency
            if req.stream:
                return _stream_error_response("Your query is too long. Please shorten it and try again.")
            APIError.raise_error(ErrorCode.INVALID_PARAMETER, error_msg)

        max_tokens = req.max_tokens
        # Give priority to max_tokens passed in the request; otherwise use language-specific defaults.
        if max_tokens is None:
            max_tokens = get_max_tokens_map().get(query_lang, settings.llm.english.max_tokens)

        rephrased_query = current_query
        
        # Process conversation history and rephrase query for supported conversational languages
        if previous_messages:
            truncated_history_for_rephrasing = await asyncio.to_thread(
                truncate_history_by_tokens,
                previous_messages,
                get_history_token_budget(query_lang, settings.query_rephrasing.history_token_budget),
                lambda text: tokenize_with_llm(text, llm_endpoint, api_key)
            )

            if truncated_history_for_rephrasing:
                rephrased_query = await rephrase_query_with_context(
                    current_query=current_query,
                    previous_messages=truncated_history_for_rephrasing,
                    llm_endpoint=llm_endpoint,
                    llm_model=llm_model,
                    api_key=api_key,
                    lang=query_lang,
                    query_token_count=query_token_count,
                )

        docs, perf_stat_dict = await asyncio.to_thread(
            search_only,
            rephrased_query,
            settings.chatbot.num_chunks_post_search,
            settings.chatbot.num_chunks_post_reranker,
        )

        if not docs:
            message = NO_DOCUMENTS_FOUND_MESSAGES.get(query_lang, NO_DOCUMENTS_FOUND_MESSAGES["EN"])
            if req.stream:
                return _stream_error_response(message)
            return ChatCompletionResponse(
                choices=[ChatChoice(message=ChatMessage(content=message))]
            )

        try:
            stop_words = get_stop_words_with_special_tokens(req.stop)

            if req.stream:
                vllm_stream = await asyncio.to_thread(
                    query_vllm_stream,
                    current_query,
                    docs,
                    llm_endpoint,
                    llm_model,
                    stop_words,
                    max_tokens,
                    req.temperature,
                    perf_stat_dict,
                    query_lang,
                    api_key,
                    previous_messages,
                    rephrased_query,
                )
                response = StreamingResponse(locked_stream(vllm_stream, perf_stat_dict, docs if include_docs else None), media_type="text/event-stream")
                # Add rephrased query as a custom header if available.
                # Percent-encode so non-Latin-1 scripts (Japanese, etc.) are safe in headers.
                if rephrased_query and rephrased_query != current_query:
                    response.headers["X-Rephrased-Query"] = quote(rephrased_query)
                # From here on locked_stream releases the slot when the stream ends
                slot_owned_by_stream = True
                return response

            vllm_non_stream = await asyncio.to_thread(
                query_vllm_non_stream,
                current_query,
                docs,
                llm_endpoint,
                llm_model,
                stop_words,
                max_tokens,
                req.temperature,
                perf_stat_dict,
                query_lang,
                api_key,
                previous_messages,
                rephrased_query,
            )
            # Store metrics in registry for non-stream
            perf_registry.add_metric(perf_stat_dict)

            # Handle error responses
            if isinstance(vllm_non_stream, dict) and "error" in vllm_non_stream:
                logger.error(f"vLLM returned an error: {vllm_non_stream['error']}")
                APIError.raise_error(ErrorCode.LLM_ERROR, "The language model returned an error")

            # Convert vLLM response to ChatCompletionResponse
            if isinstance(vllm_non_stream, dict) and "choices" in vllm_non_stream:
                choices = []
                for choice in vllm_non_stream.get("choices", []):
                    if isinstance(choice, dict):
                        message_dict = choice.get("message", {})
                        if isinstance(message_dict, dict):
                            message_content = message_dict.get("content", "")
                            choices.append(ChatChoice(message=ChatMessage(content=message_content)))

                if include_docs:
                    response_data = ChatCompletionWithDocsResponse(choices=choices, docs=docs)
                else:
                    response_data = ChatCompletionResponse(choices=choices)
                # Add rephrased query as a custom header if available.
                # Percent-encode so non-Latin-1 scripts (Japanese, etc.) are safe in headers.
                # The docs variant is always returned as a raw Response, since the route's
                # response_model would otherwise strip the extra `docs` field.
                if include_docs or (rephrased_query and rephrased_query != current_query):
                    headers = {}
                    if rephrased_query and rephrased_query != current_query:
                        headers["X-Rephrased-Query"] = quote(rephrased_query)
                    return Response(
                        content=response_data.model_dump_json(),
                        media_type="application/json",
                        headers=headers
                    )
                return response_data

            APIError.raise_error(ErrorCode.LLM_ERROR, "Unexpected response format from LLM")
        except requests.exceptions.HTTPError as e:
            upstream_status = e.response.status_code if e.response is not None else 502
            logger.error(f"Error in non-streaming response: {e}", exc_info=True)
            APIError.raise_error(
                ErrorCode.LLM_UNAVAILABLE,
                "Upstream service error",
                status_code=upstream_status,
            )
        except Exception as e:
            logger.error(f"Error in non-streaming response: {e}", exc_info=True)
            APIError.raise_error(ErrorCode.INTERNAL_SERVER_ERROR,
                                 "An unexpected error occurred")

    except db.VectorStoreNotReadyError as e:
        logger.error(f"Vector store is not ready: {e}")
        APIError.raise_error(ErrorCode.VECTOR_STORE_NOT_READY)
    except HTTPException:
        raise
    except Exception as e:
        logger.error(f"Chat completion failed: {e}", exc_info=True)
        APIError.raise_error(ErrorCode.INTERNAL_SERVER_ERROR, "An unexpected error occurred")
    finally:
        # The slot is released here on every path (early return, error, cancellation), except
        # when a streaming response took ownership of it: locked_stream releases it then.
        if not slot_owned_by_stream:
            concurrency_limiter.release()

@app.get(
    "/db-status",
    response_model=DBStatusResponse,
    response_model_exclude_none=True,
    responses={500: http_error_responses[500]},
    tags=["monitoring"],
    summary="Vector DB status",
    description="Check whether the vector store is initialized and populated.",
    dependencies=[Depends(require_role("read"))],
)
async def db_status() -> DBStatusResponse:
    """Check the status of the vector database.

    Ensures the vector store is initialized and checks if any documents are
    currently populated/ingested.
    """
    try:
        # Ensure vectorstore is initialized on first request
        if vectorstore is None:
            await ensure_vectorstore_initialized()

        if vectorstore is None:
            return DBStatusResponse(ready=False, message="Vector store not initialized")

        status = await asyncio.to_thread(
            vectorstore.check_db_populated
        )
        if status:
            return DBStatusResponse(ready=True)
        else:
            return DBStatusResponse(ready=False, message="No data ingested")

    except Exception as e:
        logger.error(f"Vector store status check failed: {e}", exc_info=True)
        return DBStatusResponse(ready=False, message="Vector store status is unavailable")

@app.get(
    "/health",
    response_model=HealthResponse,
    status_code=200,
    tags=["monitoring"],
    summary="Health check",
    description="Check if the service is running."
)
async def health() -> HealthResponse:
    """Perform a basic health check.

    Returns:
        HealthResponse indicating the service is running and healthy.
    """
    return HealthResponse(status="ok")

@app.get(
    "/ready",
    tags=["monitoring"],
    summary="Readiness check",
    description="Returns 200 when the service can verify tokens, that is, the JWKS keys are available."
)
async def readiness_check():
    """Perform a readiness check requiring one JWKS fetch."""
    try:
        await get_verifier().jwks.check()
    except Exception as exc:
        logger.error(f"Readiness check failed, JWKS is unavailable: {exc}")
        raise HTTPException(
            status_code=status.HTTP_503_SERVICE_UNAVAILABLE,
            detail="JWKS is unavailable",
        )
    return {"status": "ready"}

if __name__ == "__main__":
    port = int(os.getenv("PORT", "5000"))
    uvicorn.run(app, host="0.0.0.0", port=port)
