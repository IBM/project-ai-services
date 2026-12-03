import pytest
from opensearchpy import exceptions as os_exc
from opensearchpy.helpers import BulkIndexError
from common.opensearch import (
    classify_opensearch_error,
    OpenSearchErrorInfo,
)


def test_classify_connection_error():
    exc = os_exc.ConnectionError("N/A", "Connection refused")
    info = classify_opensearch_error(exc)
    assert info.code == "VECTOR_DB_UNREACHABLE"
    assert info.retryable is True
    assert "Unable to connect" in info.message


def test_classify_connection_timeout():
    exc = os_exc.ConnectionTimeout("N/A", "Timeout")
    info = classify_opensearch_error(exc)
    assert info.code == "VECTOR_DB_UNREACHABLE"
    assert info.retryable is True


def test_classify_index_create_block_exception():
    exc = os_exc.AuthorizationException(
        403,
        "index_create_block_exception",
        "blocked by: [FORBIDDEN/10/cluster create-index blocked (api)];",
    )
    info = classify_opensearch_error(exc)
    assert info.code == "VECTOR_DB_STORAGE_FULL"
    assert info.retryable is False
    assert "storage limit reached" in info.message


def test_classify_cluster_block_exception():
    exc = os_exc.TransportError(
        403,
        "cluster_block_exception",
        {"error": {"type": "cluster_block_exception", "reason": "blocked by: [FORBIDDEN/12/index read-only / allow delete (api)];"}},
    )
    info = classify_opensearch_error(exc)
    assert info.code == "VECTOR_DB_READ_ONLY"
    assert info.retryable is False


def test_classify_mapper_parsing_exception():
    exc = os_exc.RequestError(
        400,
        "mapper_parsing_exception",
        {"error": {"type": "mapper_parsing_exception", "reason": "failed to parse field [vector]"}},
    )
    info = classify_opensearch_error(exc)
    assert info.code == "VECTOR_SCHEMA_MISMATCH"
    assert info.retryable is False


def test_classify_dimension_mismatch_illegal_argument():
    exc = os_exc.RequestError(
        400,
        "illegal_argument_exception",
        "The number of dimensions does not match the vector dimension requirement",
    )
    info = classify_opensearch_error(exc)
    assert info.code == "VECTOR_SCHEMA_MISMATCH"
    assert info.retryable is False


def test_classify_circuit_breaking_exception():
    exc = os_exc.TransportError(
        503,
        "circuit_breaking_exception",
        {"error": {"type": "circuit_breaking_exception"}},
    )
    info = classify_opensearch_error(exc)
    assert info.code == "VECTOR_DB_OVERLOADED"
    assert info.retryable is True


def test_classify_bulk_index_error():
    exc = BulkIndexError(
        "1 document(s) failed to index.",
        [{"index": {"error": {"type": "index_create_block_exception"}}}],
    )
    info = classify_opensearch_error(exc)
    assert info.code == "VECTOR_DB_STORAGE_FULL"
    assert info.retryable is False


def test_classify_auth_failure():
    exc = os_exc.AuthenticationException(401, "unauthorized", "Invalid credentials")
    info = classify_opensearch_error(exc)
    assert info.code == "VECTOR_DB_AUTH_FAILED"
    assert info.retryable is False


def test_classify_generic_forbidden():
    exc = os_exc.AuthorizationException(403, "security_exception", "No permission to create index")
    info = classify_opensearch_error(exc)
    assert info.code == "VECTOR_DB_PERMISSION_DENIED"
    assert info.retryable is False


def test_classify_generic_exception_fallback():
    exc = RuntimeError("Unexpected internal engine fault")
    info = classify_opensearch_error(exc)
    assert info.code == "VECTOR_DB_INDEX_FAILED"
    assert info.retryable is False
    assert "Failed to index document" in info.summary
