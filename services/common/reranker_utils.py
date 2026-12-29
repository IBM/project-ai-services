from typing import List, Tuple

from cohere import ClientV2
from cohere.core import RequestOptions

from common.misc_utils import get_logger
from common.settings import settings
from common.retry_utils import retry_on_transient_error

logger = get_logger("reranker")


@retry_on_transient_error(max_retries=3, initial_delay=1.0, backoff_multiplier=2.0)
def _rerank_batch(co2_client: ClientV2, query: str, texts: List[str], model: str):
    """
    Rerank a batch of documents with respect to the query in a single API call.
    """
    return co2_client.rerank(
        model=model,
        query=query,
        documents=texts,
        top_n=len(texts),
        max_tokens_per_doc=512,
        request_options=RequestOptions(timeout_in_seconds=60),
    )


def rerank_documents(query: str, documents: List[dict], model: str, endpoint: str) -> List[Tuple[dict, float]]:
    """
    Rerank documents for a given query using vLLM-compatible Cohere API.
    Sends all document candidates in a single batched payload.

    Returns:
        List of (document, score) sorted by descending score.
    """
    co2 = ClientV2(api_key=settings.reranker.api_key.get_secret_value() or "sk-fake-key", base_url=endpoint)
    if not documents:
        return []

    texts = [doc.get("page_content", "") for doc in documents]

    try:
        result = _rerank_batch(co2, query, texts, model)
        reranked: List[Tuple[dict, float]] = []
        seen_indices = set()

        for item in result.results:
            idx = item.index
            seen_indices.add(idx)
            doc = documents[idx]
            score = item.relevance_score if doc.get("page_content", "") else 0.0
            reranked.append((doc, score))

        for idx, doc in enumerate(documents):
            if idx not in seen_indices:
                reranked.append((doc, 0.0))

        return sorted(reranked, key=lambda x: x[1], reverse=True)
    except Exception as e:
        logger.error(f"Rerank error: {e}")
        return [(doc, 0.0) for doc in documents]
