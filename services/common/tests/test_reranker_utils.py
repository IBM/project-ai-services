from unittest.mock import MagicMock
from common import reranker_utils


def test_rerank_documents_empty():
    res = reranker_utils.rerank_documents("query", [], "bge-reranker", "http://localhost:8000")
    assert res == []


def test_rerank_documents_batch_call(monkeypatch):
    mock_client = MagicMock()
    mock_res = MagicMock()
    item0 = MagicMock()
    item0.index = 1
    item0.relevance_score = 0.95
    item1 = MagicMock()
    item1.index = 0
    item1.relevance_score = 0.42
    mock_res.results = [item0, item1]
    mock_client.return_value.rerank.return_value = mock_res

    monkeypatch.setattr(reranker_utils, "ClientV2", mock_client)

    docs = [
        {"page_content": "Doc A", "filename": "a.txt"},
        {"page_content": "Doc B", "filename": "b.txt"},
    ]

    res = reranker_utils.rerank_documents("test query", docs, "bge-reranker", "http://localhost:8000")

    # Verify single batched call made to rerank
    mock_client.return_value.rerank.assert_called_once_with(
        model="bge-reranker",
        query="test query",
        documents=["Doc A", "Doc B"],
        top_n=2,
        max_tokens_per_doc=512,
        request_options=reranker_utils.RequestOptions(timeout_in_seconds=60),
    )

    # Output sorted by score descending
    assert len(res) == 2
    assert res[0][0]["filename"] == "b.txt"
    assert res[0][1] == 0.95
    assert res[1][0]["filename"] == "a.txt"
    assert res[1][1] == 0.42


def test_rerank_documents_missing_page_content(monkeypatch):
    mock_client = MagicMock()
    mock_res = MagicMock()
    item0 = MagicMock()
    item0.index = 0
    item0.relevance_score = 0.8
    mock_res.results = [item0]
    mock_client.return_value.rerank.return_value = mock_res

    monkeypatch.setattr(reranker_utils, "ClientV2", mock_client)

    docs = [
        {"filename": "no_content.txt"},
    ]

    res = reranker_utils.rerank_documents("test query", docs, "bge-reranker", "http://localhost:8000")

    assert len(res) == 1
    assert res[0][0]["filename"] == "no_content.txt"
    assert res[0][1] == 0.0


def test_rerank_documents_error_fallback(monkeypatch):
    mock_client = MagicMock()
    mock_client.return_value.rerank.side_effect = RuntimeError("Reranker down")

    monkeypatch.setattr(reranker_utils, "ClientV2", mock_client)

    docs = [
        {"page_content": "Doc A", "filename": "a.txt"},
        {"page_content": "Doc B", "filename": "b.txt"},
    ]

    res = reranker_utils.rerank_documents("test query", docs, "bge-reranker", "http://localhost:8000")

    assert len(res) == 2
    assert res[0] == (docs[0], 0.0)
    assert res[1] == (docs[1], 0.0)
