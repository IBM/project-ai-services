import os
import requests
import threading
import time
import json
from concurrent.futures import ThreadPoolExecutor
from typing import NoReturn
from common.error_utils import APIError, ErrorCode
from common.misc_utils import get_logger, resolve_model_max_len
from common.settings import settings
from common.retry_utils import retry_on_transient_error
import common.misc_utils as misc_utils

logger = get_logger("LLM")



def apply_token_buffer(max_tokens: int, token_buffer_ratio: float | None = None, context: str = "LLM") -> int:
    """
    Apply token buffer to give LLM breathing room to respect prompt word limits.
    
    The API instructs the LLM to limit to max_tokens, but we reduce the prompt limit
    by token_buffer_ratio to ensure the LLM can naturally complete before hitting the hard limit.
    
    Args:
        max_tokens: The maximum tokens specified in the prompt instruction
        token_buffer_ratio: Buffer ratio to apply (0.0-0.5). If None, uses settings.llm.token_buffer_ratio
        context: Context string for logging (e.g., "chatbot", "summarization")
    
    Returns:
        Effective max tokens with buffer applied
    
    Example:
        >>> apply_token_buffer(512, 0.15)
        435  # 512 * (1 - 0.15) = 435 tokens, leaving 77 token buffer
    """
    if token_buffer_ratio is None:
        token_buffer_ratio = settings.llm.token_buffer_ratio
    
    effective_max_tokens = int(max_tokens * (1 - token_buffer_ratio))
    
    logger.debug(
        f"{context} token budget: prompt instructs {max_tokens} tokens, "
        f"API limit set to {effective_max_tokens} tokens "
        f"(buffer: {token_buffer_ratio*100:.1f}%)"
    )
    
    return effective_max_tokens

# Schema the LLM output is constrained to (guided decoding) for table summarization.
# "summary" comes first so the model writes the summary before it decides on relevance.
TABLE_SUMMARY_SCHEMA = {
    "type": "object",
    "properties": {
        "summary": {"type": "string"},
        "decision": {"type": "string", "enum": ["yes", "no"]},
    },
    "required": ["summary", "decision"],
    "additionalProperties": False,
}


@retry_on_transient_error(max_retries=3, initial_delay=1.0, backoff_multiplier=2.0)
def summarize_and_classify_single_table(prompt, gen_model, llm_endpoint, max_tokens: int = 1024):
    """Combined function to summarize and classify a table in a single LLM call.

    The response is constrained to ``TABLE_SUMMARY_SCHEMA`` via guided decoding, so it is parsed
    as plain JSON: ``{"summary": "...", "decision": "yes" | "no"}``.

    Returns tuple: (summary, decision).
    Raises on failure (including a response that is not valid JSON, e.g. truncated at max_tokens)
    so that the caller can record the failure.
    """
    if misc_utils.SESSION is None:
        raise RuntimeError("LLM session not initialized. Call create_llm_session() first.")

    payload = {
        "model": gen_model,
        "messages": [{"role": "user", "content": prompt}],
        "temperature": 0,
        "max_tokens": max_tokens,
        "stream": False,
        "response_format": {
            "type": "json_schema",
            "json_schema": {"name": "table_summary", "schema": TABLE_SUMMARY_SCHEMA, "strict": True},
        },
    }

    try:
        logger.debug(f"Requesting table summary from LLM: model={gen_model}, prompt_chars={len(prompt)}, max_tokens={max_tokens}")

        response = misc_utils.SESSION.post(f"{llm_endpoint}/v1/chat/completions", json=payload, headers=get_vllm_headers(settings.llm.api_key.get_secret_value()))
        response.raise_for_status()
        data = response.json() or {}
        choice = (data.get("choices") or [{}])[0]
        text = (choice.get("message", {}).get("content") or "").strip()
        finish_reason = choice.get("finish_reason")

        try:
            parsed = json.loads(text)
            summary = parsed["summary"].strip()
            decision = parsed["decision"] == "yes"
        except (json.JSONDecodeError, KeyError, AttributeError, TypeError) as e:
            logger.error(
                f"Table LLM response is not the expected JSON (finish_reason={finish_reason}, "
                f"response_chars={len(text)}): {e}"
            )
            raise ValueError(f"Invalid table summary response (finish_reason={finish_reason}): {e}") from e

        logger.debug(
            f"Parsed table LLM response: response_chars={len(text)}, finish_reason={finish_reason}, "
            f"decision={parsed['decision']!r} -> keep={decision}, summary_chars={len(summary)}"
        )

        return summary or "No summary.", decision

    except Exception as e:
        logger.error(f"Error summarizing/classifying table: {e}")
        raise


def summarize_and_classify_tables(table_mds, gen_model, llm_endpoint, doc_path, prompt_template: str, max_tokens: int = 1024, max_workers=32, stop_event: threading.Event | None = None):
    """Combined function to summarize and classify tables using a single prompt.

    Args:
        table_mds: List of table markdown strings.
        gen_model: LLM model name.
        llm_endpoint: LLM endpoint URL.
        doc_path: Document path (used for logging).
        prompt_template: Prompt template string with a {content} placeholder.
        max_tokens: Maximum tokens for the LLM response.
        max_workers: Maximum parallel LLM workers.
        stop_event: Optional threading.Event. When set, the function stops
                    collecting further LLM results between table calls and
                    cancels any queued futures that have not yet started.

    Returns tuple: (summaries, decisions, failures).
        summaries:  List of summary strings in table-index order.
        decisions:  List of booleans (keep/discard) in table-index order.
        failures:   Dict mapping table index to error message for tables that
                    could not be processed; those tables use fallback values
                    and processing continues.
    Raises JobCancelledError if stop_event is set mid-processing.
    """
    all_prompts = [prompt_template.format(content=md) for md in table_mds]

    if not all_prompts:
        logger.debug(f"No tables to summarize for '{doc_path}'")
        return [], [], {}

    logger.debug(f"Summarizing {len(all_prompts)} table chunk(s) for '{doc_path}' (max_tokens={max_tokens})")

    results: list[tuple[str, bool]] = [("No summary.", False)] * len(all_prompts)
    summaries: list[str] = []
    decisions: list[bool] = []
    failures: dict[int, str] = {}

    with ThreadPoolExecutor(max_workers=min(max_workers, len(all_prompts))) as executor:
        futures = {
            executor.submit(summarize_and_classify_single_table, prompt, gen_model, llm_endpoint, max_tokens): idx
            for idx, prompt in enumerate(all_prompts)
        }
        pending = dict(futures)  # future -> idx, shrinks as futures complete
        while pending:
            for fut in list(pending):
                if not fut.done():
                    # Cancel queued (not-yet-running) futures if stop_event is set.
                    if stop_event is not None and stop_event.is_set() and not fut.running():
                        fut.cancel()
                        del pending[fut]
                    continue
                idx = pending.pop(fut)
                try:
                    results[idx] = fut.result()
                    logger.debug(
                        f"Summarized table chunk {idx + 1}/{len(all_prompts)} from '{doc_path}' "
                        f"(keep={results[idx][1]}, summary_chars={len(results[idx][0])})"
                    )
                except Exception as e:
                    error_msg = f"Failed to process table {idx}: {str(e)}"
                    logger.error(error_msg)
                    results[idx] = ("No summary.", False)
                    failures[idx] = error_msg

            if stop_event is not None and stop_event.is_set() and not pending:
                from digitize.exceptions import JobCancelledError
                raise JobCancelledError(
                    f"Job cancelled during table summarization for '{doc_path}'"
                )

            # Sleep once per outer-loop cycle so the loop never spins when all
            # remaining futures are still running.  Skipped only when pending is
            # empty (the while condition will end the loop on the next check).
            if pending:
                time.sleep(0.5)

    # Unpack results in index order. Every slot starts as the fallback
    # and is overwritten either by a successful future or left as-is on failure.
    for summary, decision in results:
        summaries.append(summary)
        decisions.append(decision)

    logger.debug(
        f"Table summarization done for '{doc_path}': {len(summaries)} chunk(s), "
        f"{sum(decisions)} kept, {len(failures)} failed"
    )
    return summaries, decisions, failures

_MAX_ERROR_DETAIL_CHARS = 500


def _find_error_message(body, depth: int = 0) -> str | None:
    """Dig the human-readable message out of a (possibly nested / JSON-encoded) error body.

    Handles shapes such as the LiteLLM-wrapped watsonx error, where ``error.message`` is itself
    a JSON string containing ``{"errors": [{"message": "..."}]}``.
    """
    if depth > 5:
        return None
    if isinstance(body, str):
        stripped = body.strip()
        if stripped[:1] in ("{", "["):
            try:
                return _find_error_message(json.loads(stripped), depth + 1) or stripped
            except ValueError:
                pass
        return stripped or None
    if isinstance(body, list):
        messages = [m for m in (_find_error_message(item, depth + 1) for item in body) if m]
        return "; ".join(messages) or None
    if isinstance(body, dict):
        for key in ("errors", "message", "detail", "error"):
            if body.get(key):
                found = _find_error_message(body[key], depth + 1)
                if found:
                    return found
    return None


def extract_error_message(response) -> str:
    """Return the descriptive error message from an upstream HTTP response ("" if none)."""
    try:
        try:
            message = _find_error_message(response.json())
        except ValueError:
            message = None
        if not message:
            message = (response.text or "").strip()
        if not isinstance(message, str):
            return ""
        return message[:_MAX_ERROR_DETAIL_CHARS]
    except Exception:
        return ""


def raise_for_status_with_details(response) -> None:
    """Like ``response.raise_for_status()`` but includes the upstream error message.

    ``requests`` only reports ``400 Client Error: Bad Request for url: ...`` which hides the reason
    returned in the response body (e.g. LiteLLM/watsonx validation errors). The re-raised
    ``HTTPError`` keeps the original ``response`` so status-code based handling still works.
    """
    try:
        response.raise_for_status()
    except requests.exceptions.HTTPError as e:
        detail = extract_error_message(response)
        if detail and detail not in str(e):
            raise requests.exceptions.HTTPError(
                f"{e} - Upstream error: {detail}",
                response=e.response if e.response is not None else response,
                request=e.request,
            ) from e
        raise


try:  # httpx is only installed for the services that use it
    import httpx
    _HTTPX_ERRORS = (httpx.RequestError, httpx.HTTPStatusError)
except ImportError:
    _HTTPX_ERRORS = ()

# What an LLM call can fail with, for ``except LLM_CALL_ERRORS``. Both libraries expose the HTTP
# response as ``exc.response`` (None when there was none), which is all the helpers below use.
LLM_CALL_ERRORS = (requests.exceptions.RequestException, *_HTTPX_ERRORS)

# LiteLLM reports a backend it cannot reach as a 500 whose message names the connection failure.
# The wording depends on the provider and HTTP client: "APIConnectionError: Connection error." (httpx)
# or "Hosted_vllmException - Cannot connect to host ... [Connect call failed ...]" (aiohttp, vLLM).
_UNREACHABLE_MARKERS = (
    "apiconnectionerror",
    "connection error",
    "connection refused",
    "cannot connect to host",
    "connect call failed",
)


def is_llm_unreachable(exc) -> bool:
    """True when the LLM, or the gateway in front of it, could not be reached."""
    response = getattr(exc, "response", None)
    if response is None:  # connection refused, DNS failure, timeout: no HTTP response at all
        return True
    status = response.status_code
    return status in (502, 503, 504) or (
        status >= 500 and any(m in extract_error_message(response).lower() for m in _UNREACHABLE_MARKERS)
    )


def raise_llm_error(exc, message: str) -> NoReturn:
    """Raise 503 ``LLM_UNAVAILABLE`` when the LLM is unreachable, else 500 ``LLM_ERROR`` with the upstream message."""
    if is_llm_unreachable(exc):
        APIError.raise_error(ErrorCode.LLM_UNAVAILABLE, message)
    detail = extract_error_message(exc.response)
    APIError.raise_error(ErrorCode.LLM_ERROR, f"{message} Upstream error: {detail}" if detail else message)


def get_vllm_headers(api_key: str | None = None):
    """Get headers for vLLM API calls, including auth if provided.
    
    Args:
        api_key: Optional API key to include in Authorization header.
                 If not provided, no auth header is added.
    """
    headers = {
        "accept": "application/json",
        "Content-type": "application/json",
    }

    if api_key:
        headers["Authorization"] = f"Bearer {api_key}"
        logger.debug("Using vLLM API key for authentication")

    return headers


@retry_on_transient_error(max_retries=3, initial_delay=1.0, backoff_multiplier=2.0)
def query_vllm_models(llm_endpoint, api_key: str | None = None):
    """Used both for listing models and as an auth/availability preflight check.
    
    Args:
        api_key: Optional API key for vLLM authentication
    """
    if misc_utils.SESSION is None:
        raise RuntimeError("LLM session not initialized. Call create_llm_session() first.")

    logger.debug('Querying VLLM models')
    response = misc_utils.SESSION.get(
        f"{llm_endpoint}/v1/models",
        headers=get_vllm_headers(api_key),
    )
    response.raise_for_status()
    resp_json = response.json()
    return resp_json


def query_litellm_model_info(endpoint: str, api_key: str | None = None) -> dict:
    """Query the LiteLLM /model/info endpoint and return the raw response JSON.

    Args:
        endpoint: Base URL of the LiteLLM proxy (e.g. ``http://localhost:4000``).
        api_key: Optional bearer token for the proxy.

    Returns:
        Parsed JSON response dict from /model/info.
    """
    if misc_utils.SESSION is None:
        raise RuntimeError("LLM session not initialized. Call create_llm_session() first.")

    logger.debug("Querying LiteLLM /model/info")
    response = misc_utils.SESSION.get(
        f"{endpoint}/model/info",
        headers=get_vllm_headers(api_key),
    )
    response.raise_for_status()
    return response.json()


def query_gateway_key_info(endpoint: str, api_key: str | None) -> dict:
    """Query the model gateway's /key/info endpoint for the key the caller provided.

    The gateway authenticates the request with the bearer token and, when no ``key``
    query parameter is given, returns the info of that same key.

    Args:
        endpoint: Base URL of the model gateway (e.g. ``http://localhost:4000``).
        api_key: The key to look up, also used as the bearer token. When ``None`` no
            Authorization header is sent, which the gateway rejects with a 401.

    Returns:
        Parsed JSON response dict from /key/info. Raises ``requests.HTTPError``
        on any non-2xx response (a rejected key is a 401).
    """
    if misc_utils.SESSION is None:
        raise RuntimeError("LLM session not initialized. Call create_llm_session() first.")

    logger.debug("Querying model gateway /key/info")
    response = misc_utils.SESSION.get(
        f"{endpoint}/key/info",
        headers=get_vllm_headers(api_key),
    )
    response.raise_for_status()
    return response.json()


def query_vllm_payload(
    question,
    documents,
    llm_endpoint,
    llm_model,
    stop_words,
    max_new_tokens,
    temperature,
    stream,
    lang,
    api_key: str | None = None,
    previous_messages: list | None = None,
    rephrased_query: str | None = None,
    token_buffer_ratio: float | None = None,
):
    """Build the headers and payload dict for a vLLM chat-completions request."""
    # Lazy import to avoid circular dependencies
    from chatbot.settings import get_rag_language_config, get_history_token_budget, settings as chatbot_settings
    from chatbot.conversation_utils import truncate_history_by_tokens
    
    context = "\n\n".join([doc.get("page_content") for doc in documents])

    logger.debug(f"Original Context: {context}")

    lang_config = get_rag_language_config(lang)
    system_prompt = lang_config.system_prompt
    query_system_prompt = lang_config.query_system_prompt

    # Calculate token counts
    question_token_count = len(tokenize_with_llm(question, llm_endpoint, api_key))
    context_tokens = tokenize_with_llm(context, llm_endpoint, api_key)
    context_token_count = len(context_tokens)
    initial_system_token_overhead = len(tokenize_with_llm(system_prompt, llm_endpoint, api_key))
    query_system_prompt_sample = query_system_prompt.format(
        context="",
        rephrased_query="",
        max_tokens=max_new_tokens,
    )
    rag_system_token_overhead = len(tokenize_with_llm(query_system_prompt_sample, llm_endpoint, api_key))

    llm_max_model_len = resolve_model_max_len(
        llm_endpoint,
        llm_model,
        settings.llm.max_model_len,
        api_key,
    )

    # Calculate budget for context first (prioritize context over history)
    budget_for_context = llm_max_model_len - (
        initial_system_token_overhead +
        rag_system_token_overhead +
        question_token_count +
        max_new_tokens
    )
    budget_for_context = max(0, budget_for_context)
    # Check if context fits within budget
    if context_token_count <= budget_for_context:
        # Context fits completely, use remaining budget for history
        remaining_budget_for_history = budget_for_context - context_token_count
        # Cap history budget at configured limit or remaining budget, whichever is smaller
        history_budget = min(
            get_history_token_budget(lang, chatbot_settings.chatbot.history_token_budget),
            remaining_budget_for_history
        )
        logger.debug(
            f"Context fits completely ({context_token_count} tokens). "
            f"History budget: {history_budget} tokens"
        )
    else:
        context = truncate_text_to_token_limit(context, budget_for_context, llm_endpoint, api_key, tokens=context_tokens)
        history_budget = 0
        previous_messages = None
        logger.debug(
            f"Context truncated from {context_token_count} to {budget_for_context} tokens. "
            "No history included."
        )

    logger.debug(f"Truncated Context: {context}")

    message_array = [
        {
            "role": "system",
            "content": system_prompt,
        }
    ]

    if previous_messages and history_budget > 0:
        truncated_messages = truncate_history_by_tokens(
            previous_messages,
            history_budget,
            lambda text: tokenize_with_llm(text, llm_endpoint, api_key)
        )

        if truncated_messages:
            message_array.extend(truncated_messages)

    effective_max_tokens = apply_token_buffer(max_new_tokens, token_buffer_ratio, context="Chatbot")

    final_system_content = query_system_prompt.format(
        context=context,
        rephrased_query=rephrased_query or question,
        max_tokens=effective_max_tokens,
    )
    message_array.append({
        "role": "user",
        "content": final_system_content,
    })

    logger.debug(f"Message array length: {len(message_array)}")
    logger.debug(f"History messages: {len(previous_messages) if previous_messages else 0}")

    headers = get_vllm_headers(api_key)
    payload = {
        "messages": message_array,
        "model": llm_model,
        "max_tokens": max_new_tokens,
        "frequency_penalty": 1.1,
        "temperature": temperature,
        "stop": stop_words,
        "stream": stream
    }
    if stream:
        payload["stream_options"] = {"include_usage": True}
    return headers, payload

@retry_on_transient_error(max_retries=3, initial_delay=1.0, backoff_multiplier=2.0)
def query_vllm_non_stream(
    question,
    documents,
    llm_endpoint,
    llm_model,
    stop_words,
    max_new_tokens,
    temperature,
    perf_stat_dict,
    lang,
    api_key: str | None = None,
    previous_messages: list | None = None,
    rephrased_query: str | None = None,
):
    """Send a non-streaming chat-completions request to vLLM and return the response JSON."""
    if misc_utils.SESSION is None:
        raise RuntimeError("LLM session not initialized. Call create_llm_session() first.")

    headers, payload = query_vllm_payload(
        question,
        documents,
        llm_endpoint,
        llm_model,
        stop_words,
        max_new_tokens,
        temperature,
        False,
        lang,
        api_key,
        previous_messages,
        rephrased_query,
    )

    # Use requests for synchronous HTTP requests
    start_time = time.time()
    response = misc_utils.SESSION.post(f"{llm_endpoint}/v1/chat/completions", json=payload, headers=headers, stream=False)
    request_time = time.time() - start_time
    perf_stat_dict["inference_time"] = request_time
    raise_for_status_with_details(response)
    response_json = response.json()
    if 'usage' in response_json:
        perf_stat_dict["completion_tokens"] = response_json['usage'].get('completion_tokens', 0)
        perf_stat_dict["prompt_tokens"] = response_json['usage'].get('prompt_tokens', 0)

    return response_json

def query_vllm_stream(
    question,
    documents,
    llm_endpoint,
    llm_model,
    stop_words,
    max_new_tokens,
    temperature,
    perf_stat_dict,
    lang,
    api_key: str | None = None,
    previous_messages: list | None = None,
    rephrased_query: str | None = None,
):
    """Stream a chat-completions request to vLLM, yielding raw SSE lines."""
    if misc_utils.SESSION is None:
        raise RuntimeError("LLM session not initialized. Call create_llm_session() first.")

    headers, payload = query_vllm_payload(
        question,
        documents,
        llm_endpoint,
        llm_model,
        stop_words,
        max_new_tokens,
        temperature,
        True,
        lang,
        api_key,
        previous_messages,
        rephrased_query,
    )
    try:
        # Use requests for synchronous HTTP requests
        logger.debug("STREAMING RESPONSE")
        token_latencies = []
        start_time = time.time()
        last_token_time = start_time

        with misc_utils.SESSION.post(f"{llm_endpoint}/v1/chat/completions", json=payload, headers=headers, stream=True) as r:
            raise_for_status_with_details(r)
            for raw_line in r.iter_lines(decode_unicode=True):
                if not raw_line:
                    continue

                if not raw_line.startswith("data: "):
                    continue

                data_str = raw_line[len("data: "):]
                if data_str == "[DONE]":
                    break

                try:
                    chunk = json.loads(data_str)

                    # If this is a usage chunk (common in final chunk of OpenAI streams)
                    if 'usage' in chunk and chunk['usage'] is not None:
                        perf_stat_dict["completion_tokens"] = chunk['usage'].get('completion_tokens', 0)
                        perf_stat_dict["prompt_tokens"] = chunk['usage'].get('prompt_tokens', 0)

                    # Only record latency for actual token chunks (choices)
                    if 'choices' in chunk and len(chunk['choices']) > 0:
                        now = time.time()
                        token_latencies.append(now - last_token_time)
                        last_token_time = now
                        yield f"{raw_line}\n\n"

                except json.JSONDecodeError:
                    continue

        request_time = time.time() - start_time
        perf_stat_dict["token_latencies"] = token_latencies
        perf_stat_dict["inference_time"] = request_time

    except requests.exceptions.RequestException as e:
        error_details = str(e)
        if e.response is not None and "Upstream error:" not in error_details:
            error_details += f", Response Text: {e.response.text}"
        # The detail goes to the log only: this stream is sent to the caller as is.
        logger.error(f"Error calling vLLM stream API: {error_details}")
        yield f"data: {json.dumps({'error': 'Failed to generate response. Please try again later'})}\n\n"
        yield "data: [DONE]\n\n"
    except Exception as e:
        logger.error(f"Error calling vLLM stream API: {e}")
        yield f"data: {json.dumps({'error': 'Failed to generate response. Please try again later'})}\n\n"
        yield "data: [DONE]\n\n"

@retry_on_transient_error(max_retries=3, initial_delay=1.0, backoff_multiplier=2.0)
def query_vllm_summarize(
    llm_endpoint: str,
    messages: list,
    model: str,
    max_tokens: int,
    temperature: float,
    seed: int | None = None,
):
    """Send a non-streaming summarization request to vLLM and return the response content and token counts."""
    from summarize.settings import settings as summarize_settings
    if misc_utils.SESSION is None:
        raise RuntimeError("LLM session not initialized. Call create_llm_session() first.")

    headers = get_vllm_headers(settings.llm.api_key.get_secret_value())
    stop_words = [w for w in summarize_settings.summarize.summarization_stop_words.split(",") if w]
    payload = {
        "messages": messages,
        "model": model,
        "max_tokens": max_tokens,
        "temperature": temperature,
    }
    if seed is not None:
        payload["seed"] = seed
    if stop_words:
        payload["stop"] = stop_words

    response = misc_utils.SESSION.post(
        f"{llm_endpoint}/v1/chat/completions",
        json=payload,
        headers=headers,
        stream=False,
    )
    response.raise_for_status()

    result = response.json()
    logger.debug(f"vLLM response: {result}")
    content = ""
    input_tokens = 0
    output_tokens = 0
    if "choices" in result and len(result["choices"]) > 0:
        content = result["choices"][0].get("message", {}).get("content", "") or ""
        input_tokens = result.get("usage", {}).get("prompt_tokens", 0)
        output_tokens = result.get("usage", {}).get("completion_tokens", 0)
    return content.strip(), input_tokens, output_tokens

def query_vllm_summarize_stream(
    llm_endpoint: str,
    messages: list,
    model: str,
    max_tokens: int,
    temperature: float,
    seed: int | None = None,
):
    """Stream a summarization request to vLLM, yielding raw SSE lines."""
    from summarize.settings import settings as summarize_settings
    if misc_utils.SESSION is None:
        raise RuntimeError("LLM session not initialized. Call create_llm_session() first.")

    headers = get_vllm_headers(settings.llm.api_key.get_secret_value())
    stop_words = [w for w in summarize_settings.summarize.summarization_stop_words.split(",") if w]
    payload = {
        "messages": messages,
        "model": model,
        "max_tokens": max_tokens,
        "temperature": temperature,
        "stream": True,
    }
    if seed is not None:
        payload["seed"] = seed
    if stop_words:
        payload["stop"] = stop_words

    try:
        logger.debug("STREAMING SUMMARIZE RESPONSE")
        with misc_utils.SESSION.post(
            f"{llm_endpoint}/v1/chat/completions",
            json=payload,
            headers=headers,
            stream=True,
        ) as r:
            raise_for_status_with_details(r)
            for raw_line in r.iter_lines(decode_unicode=True):
                if not raw_line:
                    continue
                yield f"{raw_line}\n\n"
    except requests.exceptions.RequestException as e:
        error_details = str(e)
        if e.response is not None and "Upstream error:" not in error_details:
            error_details += f", Response Text: {e.response.text}"
        # The detail goes to the log only: this stream is sent to the caller as is.
        logger.error(f"Error calling vLLM stream API: {error_details}")
        yield f"data: {json.dumps({'error': 'Failed to generate summary. Please try again later'})}\n\n"
        yield "data: [DONE]\n\n"
    except Exception as e:
        logger.error(f"Error calling vLLM stream API: {e}")
        yield f"data: {json.dumps({'error': 'Failed to generate summary. Please try again later'})}\n\n"
        yield "data: [DONE]\n\n"

@retry_on_transient_error(max_retries=3, initial_delay=1.0, backoff_multiplier=2.0)
def tokenize_with_llm(prompt, emb_endpoint, api_key, max_retries=3, model_config=None):
    """
    Tokenize text using the model's tokenizer with retry logic.

    The tokenize URL is the model's ``tokenize_endpoint`` setting when set (the model gateway's
    per-deployment /tokenize passthrough), otherwise ``<emb_endpoint>/tokenize``. The key is
    always sent: it must be the key of the model being tokenized with (the LLM's for the LLM, the
    embedding model's for the embedding model), or the key of the user the request is made for.

    Args:
        prompt: Text to tokenize
        emb_endpoint: Model endpoint URL, used when the model has no tokenize endpoint configured
        api_key: Key to authenticate with
        max_retries: Maximum number of retry attempts (default: 3)
        model_config: Settings of the model to tokenize with, e.g. ``settings.embedding``, that
            the tokenize endpoint is read from. Defaults to the LLM.

    Returns:
        List of tokens

    Raises:
        RuntimeError: If SESSION is not initialized
        requests.exceptions.RequestException: If all retries fail
    """
    if misc_utils.SESSION is None:
        raise RuntimeError("LLM session not initialized. Call create_llm_session() first.")

    payload = {
        "prompt": prompt
    }

    model_config = model_config or settings.llm
    url = model_config.tokenize_endpoint or f"{emb_endpoint}/tokenize"
    headers = get_vllm_headers(api_key)

    response = misc_utils.SESSION.post(url, json=payload, headers=headers)
    raise_for_status_with_details(response)
    result = response.json()
    tokens = result.get("tokens", [])

    return tokens

def truncate_text_to_token_limit(text, token_limit, llm_endpoint, api_key, tokens=None):
    """
    This function uses a character ratio approach to truncate text to fit within
    the token budget. It estimates the character limit based on the token-to-character
    ratio and iteratively adjusts if needed.

    Args:
        text: Text to truncate
        token_limit: Maximum number of tokens allowed
        llm_endpoint: LLM endpoint URL for tokenization
        tokens: Optional pre-computed tokens for the text
        api_key: Key to tokenize with

    Returns:
        Truncated text string that fits within token_limit

    Raises:
        RuntimeError: If SESSION is not initialized
    """
    if misc_utils.SESSION is None:
        raise RuntimeError("LLM session not initialized. Call create_llm_session() first.")

    if not text or token_limit <= 0:
        return ""
    
    # Use pre-computed tokens if provided, otherwise tokenize
    if tokens is None:
        tokens = tokenize_with_llm(text, llm_endpoint, api_key)
    
    # If truncation is not needed, return original text
    if len(tokens) <= token_limit:
        return text
    
    # Calculate approximate character position based on token-to-character ratio
    char_ratio = len(text) / len(tokens)
    approx_char_limit = int(token_limit * char_ratio)
    
    # Truncate at character level
    truncated_text = text[:approx_char_limit]
    
    # Verify and adjust if needed
    while len(tokenize_with_llm(truncated_text, llm_endpoint, api_key)) > token_limit:
        # Reduce by 10% and retry
        truncated_text = truncated_text[:int(len(truncated_text) * 0.9)]
    
    # Try to truncate at a word boundary for better readability
    # Look back up to 100 characters for a space
    if len(truncated_text) > 100:
        last_space = truncated_text.rfind(' ', len(truncated_text) - 100)
        if last_space > 0:
            truncated_text = truncated_text[:last_space]
    
    logger.debug(f"Truncated text from {len(text)} to {len(truncated_text)} characters to fit {token_limit} tokens")
    
    return truncated_text
