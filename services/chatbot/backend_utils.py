import time
import requests
from requests.adapters import HTTPAdapter
from common.auth import AuthConfigError, ServiceTokenUnavailable, get_service_token
from common.misc_utils import get_logger
from common.validation_utils import validate_query_length as _validate_query_length
from chatbot.settings import settings

logger = get_logger("backend_utils")

_similarity_session = None

SIMILARITY_AUDIENCE = "similarity"

def get_similarity_session():
    """Get or initialize the global requests.Session instance for similarity searches.

    Utilizes an HTTPAdapter with a connection pool sized based on the maximum LLM batch size.
    """
    global _similarity_session
    if _similarity_session is None:
        _similarity_session = requests.Session()
        adapter = HTTPAdapter(pool_connections=3, pool_maxsize=settings.common.llm.max_batch_size)
        _similarity_session.mount("http://", adapter)
        _similarity_session.mount("https://", adapter)
    return _similarity_session


def validate_query_length(query, llm_endpoint, api_key):
    """Validate that the query length does not exceed the chatbot's maximum query token length limit.

    The query is sent to the LLM, so its length is measured with the LLM tokenizer.

    Args:
        query (str): The search query or question text to validate.
        llm_endpoint (str): The LLM endpoint URL to use for token length calculation.
        api_key (str | None): The vLLM API key to tokenize with.

    Returns:
        (is_valid, error_message, token_count). token_count is None if the query could not
        be tokenized; callers can reuse it instead of tokenizing the query again.
    """
    return _validate_query_length(
        query,
        llm_endpoint,
        settings.chatbot.max_query_token_length,
        model_config=settings.common.llm,
        api_key=api_key,
    )


def search_only(question, top_k, top_r):
    """
    Perform document search by calling the similarity service API endpoint.

    Args:
        question: Search query
        top_k: Number of documents to retrieve before reranking
        top_r: Number of documents to keep after reranking

    Returns:
        tuple: (filtered_docs, perf_stat_dict)
    """
    perf_stat_dict = {}

    # Call similarity service API
    similarity_url = settings.chatbot.similarity_service_url

    # A catalog-issued token for similarity. None only when this deployment has no service
    # credential (similarity is then still open). When a credential is configured, no request
    # is sent without a token.
    headers = {}
    try:
        token = get_service_token(SIMILARITY_AUDIENCE)
    except (ServiceTokenUnavailable, AuthConfigError) as e:
        logger.error(f"No service token for similarity: {e}")
        raise RuntimeError("Similarity service unavailable: no service token") from e
    if token:
        headers["Authorization"] = f"Bearer {token}"

    try:
        response = get_similarity_session().post(
            f"{similarity_url}/v1/similarity-search",
            json={
                "query": question,
                "mode": settings.chatbot.search_mode,
                "top_k": top_k,
                "rerank": settings.chatbot.rerank
            },
            headers=headers,
            timeout=60
        )
        response.raise_for_status()

        # Extract timing information from response headers
        if "X-Retrieve-Time" in response.headers:
            perf_stat_dict["retrieve_time"] = float(response.headers["X-Retrieve-Time"])
        if "X-Rerank-Time" in response.headers:
            perf_stat_dict["rerank_time"] = float(response.headers["X-Rerank-Time"])

        logger.info(
            f"Similarity service timing - "
            f"Retrieve: {perf_stat_dict.get('retrieve_time', 0):.3f}s, "
            f"Rerank: {perf_stat_dict.get('rerank_time', 0):.3f}s"
        )

        result = response.json()
        docs = result["results"]
        scores = [doc["score"] for doc in docs]

    except requests.exceptions.RequestException as e:
        logger.error(f"Failed to call similarity service: {e}")
        raise RuntimeError(f"Similarity service unavailable: {e}")

    # Apply chatbot-specific post-processing: top-R selection
    ranked_documents = docs[:top_r]
    ranked_scores = scores[:top_r]

    logger.debug(f"Ranked documents: {ranked_documents}")
    logger.debug(f"Score threshold:  {settings.chatbot.score_threshold}")
    logger.info(f"Document search completed, ranked scores: {ranked_scores}")

    # Apply chatbot-specific score filtering
    filtered_docs = [
        doc for doc, score in zip(ranked_documents, ranked_scores)
        if score >= settings.chatbot.score_threshold
    ]

    return filtered_docs, perf_stat_dict
