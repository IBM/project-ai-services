"""
Unit tests for is_llm_unreachable / raise_llm_error in common/llm_utils.py.

An unreachable LLM must surface as 503 LLM_UNAVAILABLE; any other upstream failure is a 500
LLM_ERROR that carries the upstream (LiteLLM/vLLM) message.
"""

import json

import httpx
import pytest
import requests
from fastapi import HTTPException

from common.llm_utils import LLM_CALL_ERRORS, is_llm_unreachable, raise_llm_error


def _requests_http_error(status_code: int, body) -> requests.exceptions.HTTPError:
    resp = requests.Response()
    resp.status_code = status_code
    resp._content = body if isinstance(body, bytes) else json.dumps(body).encode()
    return requests.exceptions.HTTPError(f"{status_code} error", response=resp)


@pytest.mark.unit
class TestIsLlmUnreachable:
    @pytest.mark.parametrize("exc", [
        requests.exceptions.ConnectionError("refused"),
        requests.exceptions.ReadTimeout("slow"),
        httpx.ConnectError("refused"),
        httpx.ReadTimeout("slow"),
    ])
    def test_no_response_is_unreachable(self, exc):
        assert is_llm_unreachable(exc)

    @pytest.mark.parametrize("status_code", [502, 503, 504])
    def test_gateway_statuses(self, status_code):
        assert is_llm_unreachable(_requests_http_error(status_code, b"down"))

    def test_litellm_500_connection_error(self):
        body = {"error": {"message": "litellm.APIConnectionError: Connection error."}}
        assert is_llm_unreachable(_requests_http_error(500, body))

    def test_litellm_500_vllm_backend_down(self):
        """The wording LiteLLM gives when the vLLM behind it refuses connections (aiohttp)."""
        body = {"error": {"message": (
            "litellm.InternalServerError: InternalServerError: Hosted_vllmException - "
            "Cannot connect to host llm:8000 ssl:<ssl.SSLContext object> [Connect call failed ('10.0.0.5', 8000)]"
        )}}
        assert is_llm_unreachable(_requests_http_error(500, body))

    def test_plain_500_is_not_unreachable(self):
        assert not is_llm_unreachable(_requests_http_error(500, {"error": {"message": "boom"}}))

    def test_4xx_is_not_unreachable(self):
        assert not is_llm_unreachable(_requests_http_error(400, {"error": {"message": "connection error"}}))


@pytest.mark.unit
class TestRaiseLlmError:
    def test_unreachable_is_503_without_host_detail(self):
        with pytest.raises(HTTPException) as info:
            raise_llm_error(requests.exceptions.ConnectionError("host 10.0.0.5 refused"), "Call failed.")
        assert info.value.status_code == 503
        assert info.value.detail["error"]["code"] == "LLM_UNAVAILABLE"
        assert "10.0.0.5" not in json.dumps(info.value.detail)

    def test_other_error_is_500_with_upstream_message(self):
        exc = _requests_http_error(400, {"error": {"message": "context too long"}})
        with pytest.raises(HTTPException) as info:
            raise_llm_error(exc, "Call failed.")
        assert info.value.status_code == 500
        assert info.value.detail["error"]["code"] == "LLM_ERROR"
        assert "context too long" in info.value.detail["error"]["message"]


@pytest.mark.unit
def test_llm_call_errors_cover_both_libraries():
    assert issubclass(requests.exceptions.ConnectionError, LLM_CALL_ERRORS)
    assert issubclass(httpx.ConnectError, LLM_CALL_ERRORS)
    assert issubclass(httpx.HTTPStatusError, LLM_CALL_ERRORS)
