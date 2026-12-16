"""
Unit tests for production summarization scenarios:
1. pdf1.pdf on CPU-based summarization service (8k/8096 context window).
   Handles local token density variance (e.g. dense JSON/tables/code with ratio ~0.2-0.3 words/token)
   by applying a safety factor in split_text_into_chunks so that all chunks fit in the context window.
2. IBM_TS7700_release_4_2_guide.pdf on Spyre-based summarization service (32k context window).
   Ensures that massive documents whose estimated chunk summaries exceed the single-pass merge step
   context window fail gracefully with a descriptive error and JobStatus.FAILED.
"""

import asyncio
from pathlib import Path
from unittest.mock import MagicMock, patch

import pytest

from summarize.chunk_utils import split_text_into_chunks
from summarize.summ_utils import word_count
from summarize.app import process_summarization_job
from summarize.models import JobStatus


def _make_db_job(metadata=None):
    """Minimal mock SummarizeJob with controllable metadata."""
    job = MagicMock()
    job.job_metadata = dict(metadata) if metadata else {}
    return job


def _make_settings(staging_dir, results_dir=None, max_model_len=8192):
    """Mock settings with controllable paths and model length."""
    s = MagicMock()
    s.summarize.staging_dir = staging_dir
    res_dir = results_dir or Path("/tmp/results")
    res_dir.mkdir(parents=True, exist_ok=True)
    s.summarize.results_dir = res_dir
    s.summarize.summarization_prompt_token_count = 200
    s.summarize.summarization_temperature = 0.3
    s.summarize.summarization_seed = None
    s.summarize.chunk_parallelism = 4
    s.summarize.chunk_overlap_sentences = 1
    s.summarize.minimum_summary_words = 200
    s.summarize.summarization_coefficient = 0.3
    s.summarize.summarization_levels.standard.multiplier = 1.0
    s.summarize.summarization_levels.standard.description = "Balanced summary"
    s.summarize.summarize_system_prompt = "system"
    s.summarize.summarize_user_prompt_with_length = "prompt {text}"
    s.summarize.summarize_user_prompt_without_length = "prompt {text}"
    s.summarize.merge_system_prompt = "merge system"
    s.summarize.merge_user_prompt = "merge {merged_chunk_summaries}"
    s.common.llm.token_to_word_ratio_en = 0.75
    s.common.llm.max_model_len = max_model_len
    s.common.llm.endpoint = "http://localhost:8000"
    s.common.llm.model = "test-model"
    s.common.llm.api_key.get_secret_value.return_value = ""
    return s


@pytest.mark.unit
class TestPdf1CpuLocalTokenDensityHandling:
    """
    Tests handling of documents with local token density spikes (mimicking pdf1.pdf on CPU).
    """

    def test_chunking_with_safety_factor_keeps_dense_sections_within_context_limit(self):
        """
        Verifies that split_text_into_chunks scales max_words with safety factor when
        document_tokens is provided, keeping high-density sections within context limits.
        """
        max_model_len = 8096
        prompt_tokens = 200
        configured_ratio = 0.75
        coeff = 0.3

        max_input_words = int(
            (max_model_len - prompt_tokens) * configured_ratio / (1 + coeff)
        )

        # Normal paragraphs: ratio ~0.75 (1 word = 1.33 tokens)
        normal_paras = ["This is standard prose explaining general concepts. " * 30 for _ in range(20)]
        # Dense paragraphs: ratio ~0.35 (1 word = 2.85 tokens)
        dense_paras = ['{"key_id": 12345, "param": "value_x", "status": [1, 2, 3]}, ' * 30 for _ in range(10)]

        all_paras = normal_paras[:10] + dense_paras + normal_paras[10:]
        full_text = "\n\n".join(all_paras)

        doc_words = word_count(full_text)
        normal_words = sum(word_count(p) for p in normal_paras)
        dense_words = sum(word_count(p) for p in dense_paras)
        doc_tokens = int(normal_words * 1.33 + dense_words * 2.85)

        chunks = split_text_into_chunks(
            full_text,
            max_words=max_input_words,
            overlap_sentences=1,
            document_tokens=doc_tokens,
            document_words=doc_words,
        )

        def mock_tokenize(text):
            words = word_count(text)
            if "{" in text or "key_id" in text:
                return list(range(int(words * 2.85)))
            return list(range(int(words * 1.33)))

        max_allowed_chunk_tokens = max_model_len - prompt_tokens
        for i, chunk in enumerate(chunks):
            chunk_tokens = len(mock_tokenize(chunk))
            assert chunk_tokens <= max_allowed_chunk_tokens, (
                f"Chunk {i} has {chunk_tokens} tokens, exceeding max_allowed {max_allowed_chunk_tokens}"
            )

    @pytest.mark.asyncio
    async def test_process_job_succeeds_with_dense_chunks(self, tmp_path):
        """
        Simulates process_summarization_job execution with chunked document and verifies completion.
        """
        job_id = "11111111-2222-3333-4444-555555555555"
        mock_db_repo = MagicMock()
        mock_db_repo.get_job_by_id.return_value = _make_db_job({"total_chunks": 2, "completed_chunks": 0})
        mock_db_repo.update_job.return_value = True

        staging_dir = tmp_path / "staging" / job_id
        staging_dir.mkdir(parents=True)
        sample_file = staging_dir / "input.txt"
        sample_file.write_text("sample document text for summarization", encoding="utf-8")

        mock_settings = _make_settings(tmp_path / "staging", tmp_path / "results", max_model_len=8096)

        chunks = ["chunk-1", "chunk-2"]

        def mock_tokenize(text, *args, **kwargs):
            if text == "sample document text for summarization":
                return list(range(85395))
            return list(range(3500))

        def mock_query_vllm(llm_endpoint, messages, model, max_tokens, **kwargs):
            return "Valid chunk summary.", 3500, 200

        with patch("summarize.app.settings", mock_settings), \
             patch("summarize.app.llm_model_dict", {"llm_endpoint": "http://localhost:8000", "llm_model": "test"}, create=True), \
             patch("summarize.db.manager.db_repo", mock_db_repo), \
             patch("summarize.app.tokenize_with_llm", side_effect=mock_tokenize), \
             patch("summarize.app.get_llm_max_model_len", return_value=8096), \
             patch("summarize.chunk_utils.split_text_into_chunks", return_value=chunks), \
             patch("summarize.app.query_vllm_summarize", side_effect=mock_query_vllm), \
             patch("summarize.app.cleanup_staging_directory"):

            await process_summarization_job(job_id, "standard")

            result_file = tmp_path / "results" / f"{job_id}_result.json"
            assert result_file.exists(), "Expected summarization job to succeed and generate result file"
            completed_calls = [
                call for call in mock_db_repo.update_job.call_args_list
                if call[1].get("status") == JobStatus.COMPLETED
            ]
            assert len(completed_calls) >= 1, "Expected job status to be updated to COMPLETED"


@pytest.mark.unit
class TestTS7700SpyreMergeContextOverflowGracefulFailure:
    """
    Tests graceful failure when a massive document exceeds single-pass merge capacity (mimicking IBM_TS7700 guide).
    """

    @pytest.mark.asyncio
    async def test_process_job_fails_gracefully_with_descriptive_error(self, tmp_path):
        """
        Simulates process_summarization_job execution for a massive 26-chunk document under 32k context window.
        Verifies that it raises a descriptive JobError, marks the job as FAILED in the DB, and cleans up staging.
        """
        job_id = "22222222-3333-4444-5555-666666666666"
        mock_db_repo = MagicMock()
        mock_db_repo.get_job_by_id.return_value = _make_db_job({"total_chunks": 26, "completed_chunks": 0})
        mock_db_repo.update_job.return_value = True

        staging_dir = tmp_path / "staging" / job_id
        staging_dir.mkdir(parents=True)
        sample_file = staging_dir / "large_guide.txt"
        sample_file.write_text("sample large guide text", encoding="utf-8")

        mock_settings = _make_settings(tmp_path / "staging", tmp_path / "results", max_model_len=32768)

        chunks = [f"Chunk content section {i}" for i in range(26)]

        def mock_tokenize(text, *args, **kwargs):
            if text == "sample large guide text":
                return list(range(621565))  # Full document tokens
            return list(range(23000))  # Per-chunk tokens

        with patch("summarize.app.settings", mock_settings), \
             patch("summarize.app.llm_model_dict", {"llm_endpoint": "http://localhost:8000", "llm_model": "test"}, create=True), \
             patch("summarize.db.manager.db_repo", mock_db_repo), \
             patch("summarize.app.tokenize_with_llm", side_effect=mock_tokenize), \
             patch("summarize.app.get_llm_max_model_len", return_value=32768), \
             patch("summarize.chunk_utils.split_text_into_chunks", return_value=chunks), \
             patch("summarize.app.cleanup_staging_directory") as mock_cleanup:

            await process_summarization_job(job_id, "standard")

            failed_calls = [
                call for call in mock_db_repo.update_job.call_args_list
                if call[1].get("status") == JobStatus.FAILED
            ]
            assert len(failed_calls) == 1, "Expected job status to be updated to FAILED"
            error_msg = failed_calls[0][1].get("error", "")
            assert "Document is too long to summarize" in error_msg
            assert "exceeding context window of 32768 tokens" in error_msg

            mock_cleanup.assert_called_once()
