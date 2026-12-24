from types import SimpleNamespace
from typing import cast
from unittest.mock import AsyncMock, Mock, patch

import pytest
from fastapi.testclient import TestClient

import digitize.app as digitize_app
import digitize.api.v1.admin as jobs_router_module
import digitize.api.v1.documents as documents_router_module
import digitize.api.v1.jobs as jobs_router
import digitize.utils.db as db_ops
import digitize.db.connection as db_conn
from digitize.models import JobStatus, OperationType, OutputFormat, ImportRequest, ImportResponse, ExportResponse


@pytest.fixture
def digitize_test_client(monkeypatch, tmp_path, mock_db_operations):
    import digitize.api.v1.jobs as jobs_router_module

    digitized_dir = tmp_path / "digitized"
    staging_dir = tmp_path / "staging"

    for path in (digitized_dir, staging_dir):
        path.mkdir(parents=True, exist_ok=True)

    fake_settings = SimpleNamespace(
        common=SimpleNamespace(app=SimpleNamespace(log_level="INFO")),
        digitize=SimpleNamespace(
            digitized_docs_dir=digitized_dir,
            staging_dir=staging_dir,
            ingestion_queue_quota=10,
            digitization_queue_quota=5,
            heavy_doc_page_threshold=500,
            conversion_poll_interval=2.0,
        ),
    )

    monkeypatch.setattr(digitize_app, "settings", fake_settings, raising=False)
    monkeypatch.setattr(digitize_app.dg_util, "settings", fake_settings, raising=False)

    # Build a single mock db_manager that covers all DB calls made by jobs.py.
    # This must be set before TestClient is created so the patched reference is
    # seen by every request handler.
    mock_db_manager = Mock()
    # check_quota_atomic returns (quota_ok=True, queued_count=0) by default → always admitted.
    mock_db_manager.check_quota_atomic = Mock(return_value=(True, 0))
    mock_db_manager.create_conversion_task = Mock(return_value=None)
    # get_file_owner returns None → no owner, every file is treated as novel.
    mock_db_manager.get_file_owner = Mock(return_value=None)
    monkeypatch.setattr(jobs_router_module, "db_manager", mock_db_manager)

    # Stub out page count inside dg_util so enqueue_conversion_tasks doesn't read disk.
    monkeypatch.setattr(digitize_app.dg_util, "get_document_page_count", Mock(return_value=0))
    # Stub out enqueue_conversion_tasks so tests don't insert DB rows.
    monkeypatch.setattr(digitize_app.dg_util, "enqueue_conversion_tasks", AsyncMock())
    # Stub out hash generation to hash content dynamically.
    import hashlib
    monkeypatch.setattr(
        jobs_router_module,
        "generate_file_checksum",
        Mock(side_effect=lambda content: hashlib.md5(content if isinstance(content, bytes) else str(content).encode()).hexdigest())
    )

    # Stub out pipeline background tasks so TestClient doesn't execute them.
    # Must be AsyncMock — asyncio.create_task() requires a coroutine.
    monkeypatch.setattr(digitize_app.dg_util, "launch_ingest_pipeline", AsyncMock())
    monkeypatch.setattr(
        digitize_app.dg_util, "initialize_and_launch", AsyncMock(return_value={"sample.pdf": "doc-1"})
    )
    monkeypatch.setattr(digitize_app.dg_util, "generate_uuid", Mock(return_value="job-123"))
    monkeypatch.setattr(digitize_app.dg_util, "stage_upload_files", AsyncMock())
    monkeypatch.setattr(digitize_app.dg_util, "initialize_job_state", Mock(return_value={"sample.pdf": "doc-1"}))
    monkeypatch.setattr(digitize_app.dg_util, "get_document_content", Mock())
    monkeypatch.setattr(digitize_app.dg_util, "is_document_in_active_job", Mock(return_value=False))
    # reset_db is now imported inside documents_router_module, not in app.py
    monkeypatch.setattr(documents_router_module, "reset_db", Mock())
    monkeypatch.setattr(digitize_app, "configure_uvicorn_logging", Mock())

    return TestClient(digitize_app.app)


@pytest.mark.unit
class TestHealthAndDocs:
    def test_health_returns_ok(self, digitize_test_client):
        response = digitize_test_client.get("/health")

        assert response.status_code == 200
        assert response.json() == {"status": "ok"}

    def test_root_returns_swagger_ui(self, digitize_test_client):
        response = digitize_test_client.get("/")

        assert response.status_code == 200
        assert "Swagger UI" in response.text


@pytest.mark.unit
class TestRequestIdMiddleware:
    def test_existing_request_id_is_echoed(self, digitize_test_client):
        with patch("digitize.app.set_request_id") as mock_set_request_id:
            response = digitize_test_client.get("/health", headers={"X-Request-ID": "req-123"})

        assert response.status_code == 200
        assert response.headers["X-Request-ID"] == "req-123"
        mock_set_request_id.assert_called_once_with("req-123")

    def test_missing_request_id_is_generated(self, digitize_test_client):
        with patch("digitize.app.set_request_id") as mock_set_request_id:
            response = digitize_test_client.get("/health")

        assert response.status_code == 200
        assert response.headers["X-Request-ID"]
        mock_set_request_id.assert_called_once()


@pytest.mark.unit
class TestCreateJobs:
    def test_successful_digitization_job_creation(self, digitize_test_client):
        stage_upload_files_mock = cast(AsyncMock, digitize_app.dg_util.stage_upload_files)
        initialize_and_launch_mock = cast(AsyncMock, digitize_app.dg_util.initialize_and_launch)

        response = digitize_test_client.post(
            "/v1/jobs?operation=digitization&output_format=json",
            files=[("files", ("sample.pdf", b"%PDF-1.4 test", "application/pdf"))],
        )

        assert response.status_code == 202
        assert response.json()["job_id"] == "job-123"
        assert "warnings" not in response.json()
        stage_upload_files_mock.assert_awaited_once()
        initialize_and_launch_mock.assert_awaited_once()
        call_kwargs = initialize_and_launch_mock.call_args.kwargs
        assert call_kwargs["job_id"] == "job-123"
        assert call_kwargs["operation"] == OperationType.DIGITIZATION
        assert call_kwargs["output_format"] == OutputFormat.JSON
        assert call_kwargs["filenames"] == ["sample.pdf"]
        assert call_kwargs["job_name"] is None
        assert call_kwargs["already_exists_files"] == []

    def test_successful_ingestion_job_creation(self, digitize_test_client):
        response = digitize_test_client.post(
            "/v1/jobs?operation=ingestion",
            files=[("files", ("sample.pdf", b"%PDF-1.4 test", "application/pdf"))],
        )

        assert response.status_code == 202
        assert response.json()["job_id"] == "job-123"

    def test_rejects_multiple_files_for_digitization(self, digitize_test_client):
        response = digitize_test_client.post(
            "/v1/jobs?operation=digitization",
            files=[
                ("files", ("a.pdf", b"%PDF-1.4 test", "application/pdf")),
                ("files", ("b.pdf", b"%PDF-1.4 test", "application/pdf")),
            ],
        )

        assert response.status_code == 400
        message = response.json()["error"]["message"]
        assert "maximum of 1 file" in message
        assert "2 files were submitted" in message

    def test_rejects_when_ingestion_queue_full(self, digitize_test_client, monkeypatch):
        import digitize.api.v1.jobs as jobs_router
        # check_quota_atomic returns (False, 10) → quota full → 429
        monkeypatch.setattr(jobs_router.db_manager, "check_quota_atomic", Mock(return_value=(False, 10)))

        response = digitize_test_client.post(
            "/v1/jobs?operation=ingestion",
            files=[("files", ("sample.pdf", b"%PDF-1.4 test", "application/pdf"))],
        )

        assert response.status_code == 429

    def test_rejects_invalid_pdf_file(self, digitize_test_client):
        response = digitize_test_client.post(
            "/v1/jobs?operation=digitization",
            files=[("files", ("sample.pdf", b"not-a-pdf", "application/pdf"))],
        )

        assert response.status_code == 415

    def test_output_format_and_job_name_parameters(self, digitize_test_client):
        initialize_and_launch_mock = cast(AsyncMock, digitize_app.dg_util.initialize_and_launch)

        response = digitize_test_client.post(
            "/v1/jobs?operation=digitization&output_format=md&job_name=My+Job",
            files=[("files", ("sample.pdf", b"%PDF-1.4 test", "application/pdf"))],
        )

        assert response.status_code == 202
        initialize_and_launch_mock.assert_awaited()
        call_kwargs = initialize_and_launch_mock.call_args.kwargs
        assert call_kwargs["job_id"] == "job-123"
        assert call_kwargs["operation"] == OperationType.DIGITIZATION
        assert call_kwargs["output_format"] == OutputFormat.MD
        assert call_kwargs["filenames"] == ["sample.pdf"]
        assert call_kwargs["job_name"] == "My Job"
        assert call_kwargs["already_exists_files"] == []

    def test_successful_digitization_job_creation_with_docx(self, digitize_test_client):
        """Test successful digitization job creation with DOCX file."""
        stage_upload_files_mock = cast(AsyncMock, digitize_app.dg_util.stage_upload_files)
        initialize_and_launch_mock = cast(AsyncMock, digitize_app.dg_util.initialize_and_launch)

        # DOCX file signature: PK\x03\x04 (ZIP format)
        docx_header = b"PK\x03\x04\x14\x00\x06\x00"

        response = digitize_test_client.post(
            "/v1/jobs?operation=digitization&output_format=json",
            files=[("files", ("document.docx", docx_header, "application/vnd.openxmlformats-officedocument.wordprocessingml.document"))],
        )

        assert response.status_code == 202
        assert response.json()["job_id"] == "job-123"
        assert "warnings" not in response.json()
        stage_upload_files_mock.assert_awaited_once()
        initialize_and_launch_mock.assert_awaited_once()
        call_kwargs = initialize_and_launch_mock.call_args.kwargs
        assert call_kwargs["job_id"] == "job-123"
        assert call_kwargs["operation"] == OperationType.DIGITIZATION
        assert call_kwargs["output_format"] == OutputFormat.JSON
        assert call_kwargs["filenames"] == ["document.docx"]
        assert call_kwargs["job_name"] is None
        assert call_kwargs["already_exists_files"] == []

    def test_successful_ingestion_job_creation_with_docx(self, digitize_test_client):
        """Test successful ingestion job creation with DOCX file."""
        docx_header = b"PK\x03\x04\x14\x00\x06\x00"
        
        response = digitize_test_client.post(
            "/v1/jobs?operation=ingestion",
            files=[("files", ("document.docx", docx_header, "application/vnd.openxmlformats-officedocument.wordprocessingml.document"))],
        )

        assert response.status_code == 202
        assert response.json()["job_id"] == "job-123"

    def test_rejects_invalid_docx_file(self, digitize_test_client):
        """Test rejection of invalid DOCX file (not a valid ZIP/DOCX)."""
        response = digitize_test_client.post(
            "/v1/jobs?operation=digitization",
            files=[("files", ("document.docx", b"not-a-docx-file", "application/vnd.openxmlformats-officedocument.wordprocessingml.document"))],
        )

        assert response.status_code == 415

    def test_accepts_docx_with_uppercase_extension(self, digitize_test_client):
        """Test that DOCX files with uppercase extension are accepted."""
        stage_upload_files_mock = cast(AsyncMock, digitize_app.dg_util.stage_upload_files)
        docx_header = b"PK\x03\x04\x14\x00\x06\x00"
        
        response = digitize_test_client.post(
            "/v1/jobs?operation=digitization&output_format=json",
            files=[("files", ("DOCUMENT.DOCX", docx_header, "application/vnd.openxmlformats-officedocument.wordprocessingml.document"))],
        )

        assert response.status_code == 202
        stage_upload_files_mock.assert_awaited_once()

    def test_mixed_pdf_and_docx_ingestion(self, digitize_test_client):
        """Test ingestion job with both PDF and DOCX files."""
        pdf_header = b"%PDF-1.4 test"
        docx_header = b"PK\x03\x04\x14\x00\x06\x00"
        
        response = digitize_test_client.post(
            "/v1/jobs?operation=ingestion",
            files=[
                ("files", ("document.pdf", pdf_header, "application/pdf")),
                ("files", ("document.docx", docx_header, "application/vnd.openxmlformats-officedocument.wordprocessingml.document")),
            ],
        )

        assert response.status_code == 202
        assert response.json()["job_id"] == "job-123"

    def test_successful_digitization_job_creation_with_html(self, digitize_test_client):
        """Test successful digitization job creation with HTML file."""
        stage_upload_files_mock = cast(AsyncMock, digitize_app.dg_util.stage_upload_files)
        initialize_and_launch_mock = cast(AsyncMock, digitize_app.dg_util.initialize_and_launch)
        html_content = b"<!DOCTYPE html><html><body><h1>Title</h1></body></html>"

        response = digitize_test_client.post(
            "/v1/jobs?operation=digitization&output_format=json",
            files=[("files", ("document.html", html_content, "text/html"))],
        )

        assert response.status_code == 202
        assert response.json()["job_id"] == "job-123"
        stage_upload_files_mock.assert_awaited_once()
        initialize_and_launch_mock.assert_awaited_once()
        call_kwargs = initialize_and_launch_mock.call_args.kwargs
        assert call_kwargs["filenames"] == ["document.html"]

    def test_successful_ingestion_job_creation_with_html(self, digitize_test_client):
        """Test successful ingestion job creation with HTML file."""
        html_content = b"<!DOCTYPE html><html><body><h1>Title</h1></body></html>"

        response = digitize_test_client.post(
            "/v1/jobs?operation=ingestion",
            files=[("files", ("document.html", html_content, "text/html"))],
        )

        assert response.status_code == 202
        assert response.json()["job_id"] == "job-123"

    def test_rejects_invalid_html_file(self, digitize_test_client):
        """Test rejection of invalid HTML file (does not start with '<')."""
        response = digitize_test_client.post(
            "/v1/jobs?operation=digitization",
            files=[("files", ("document.html", b"plain text without tag", "text/html"))],
        )

        assert response.status_code == 415

    def test_accepts_html_with_uppercase_extension(self, digitize_test_client):
        """Test that HTML files with uppercase extension are accepted."""
        stage_upload_files_mock = cast(AsyncMock, digitize_app.dg_util.stage_upload_files)
        html_content = b"<!DOCTYPE html><html><body><h1>Title</h1></body></html>"

        response = digitize_test_client.post(
            "/v1/jobs?operation=digitization&output_format=json",
            files=[("files", ("DOCUMENT.HTML", html_content, "text/html"))],
        )

        assert response.status_code == 202
        stage_upload_files_mock.assert_awaited_once()

    @pytest.mark.parametrize("filename,content,mime", [
        ("notes.md", b"# Title\n\nBody", "text/markdown"),
        ("notes.txt", b"plain text", "text/plain"),
    ])
    def test_successful_ingestion_job_creation_with_md_and_txt(self, digitize_test_client, filename, content, mime):
        """Markdown and plain-text files are accepted."""
        response = digitize_test_client.post(
            "/v1/jobs?operation=ingestion",
            files=[("files", (filename, content, mime))],
        )

        assert response.status_code == 202
        assert response.json()["job_id"] == "job-123"

    @pytest.mark.parametrize("filename,expected,content,mime", [
        ("notes.md", "notes.md", b"# Title\n\nBody", "text/markdown"),
        ("NOTES.TXT", "NOTES.txt", b"plain text", "text/plain"),
    ])
    def test_successful_digitization_job_creation_with_md_and_txt(self, digitize_test_client, filename, expected, content, mime):
        """Digitization accepts Markdown and plain-text files (extension case-insensitive, suffix normalised)."""
        initialize_and_launch_mock = cast(AsyncMock, digitize_app.dg_util.initialize_and_launch)

        response = digitize_test_client.post(
            "/v1/jobs?operation=digitization&output_format=json",
            files=[("files", (filename, content, mime))],
        )

        assert response.status_code == 202
        assert initialize_and_launch_mock.call_args.kwargs["filenames"] == [expected]

    @pytest.mark.parametrize("filename", ["notes.md", "notes.txt"])
    def test_rejects_md_and_txt_with_invalid_utf8(self, digitize_test_client, filename):
        """Markdown/text files that are not valid UTF-8 are rejected."""
        response = digitize_test_client.post(
            "/v1/jobs?operation=digitization",
            files=[("files", (filename, b"\xff\xfe\x00\x00bad", "text/plain"))],
        )

        assert response.status_code == 415

    def test_mixed_all_formats_ingestion(self, digitize_test_client):
        """Test ingestion job with PDF, DOCX, HTML, Markdown, and text files."""
        pdf_header = b"%PDF-1.4 test"
        docx_header = b"PK\x03\x04\x14\x00\x06\x00"
        html_content = b"<!DOCTYPE html><html><body><h1>Title</h1></body></html>"
        md_content = b"# Markdown Title\n\nSome content"
        txt_content = b"Plain text content"

        response = digitize_test_client.post(
            "/v1/jobs?operation=ingestion",
            files=[
                ("files", ("document.pdf", pdf_header, "application/pdf")),
                ("files", ("document.docx", docx_header, "application/vnd.openxmlformats-officedocument.wordprocessingml.document")),
                ("files", ("document.html", html_content, "text/html")),
                ("files", ("document.md", md_content, "text/markdown")),
                ("files", ("document.txt", txt_content, "text/plain")),
            ],
        )

        assert response.status_code == 202
        assert response.json()["job_id"] == "job-123"

    def test_mixed_batch_returns_202_without_warnings(self, digitize_test_client, monkeypatch):
        """202 response for a mixed batch contains only job_id — no warnings field.

        One file already exists in the DB (get_file_owner returns a completed
        owner); the second is novel.  The endpoint must accept the job (202).
        Skipped files are recorded directly on the job's document list with status
        'already_exists'; the response body carries no warnings.
        """
        import digitize.api.v1.jobs as jobs_router_module

        existing_doc = SimpleNamespace(
            doc_id="existing-doc-id", name="old.pdf", job_id="old-job", status="completed"
        )

        # First file already exists; second is novel.
        mock_hash_db = Mock()
        mock_hash_db.check_quota_atomic = Mock(return_value=(True, 0))
        mock_hash_db.get_file_owner = Mock(side_effect=[existing_doc, None])
        monkeypatch.setattr(jobs_router_module, "db_manager", mock_hash_db)

        response = digitize_test_client.post(
            "/v1/jobs?operation=ingestion",
            files=[
                ("files", ("old.pdf", b"%PDF-1.4 old", "application/pdf")),
                ("files", ("new.pdf", b"%PDF-1.4 new", "application/pdf")),
            ],
        )

        assert response.status_code == 202
        body = response.json()
        assert body["job_id"] == "job-123"
        assert "warnings" not in body


@pytest.mark.unit
class TestJobsEndpoints:
    def test_list_jobs_with_filters_and_latest(self, digitize_test_client, monkeypatch):
        jobs = [
            SimpleNamespace(
                status=JobStatus.COMPLETED,
                operation="digitization",
                submitted_at="2024-01-02T00:00:00Z",
                to_dict=lambda: {"job_id": "job-2", "status": "completed"},
            ),
            SimpleNamespace(
                status=JobStatus.ACCEPTED,
                operation="digitization",
                submitted_at="2024-01-01T00:00:00Z",
                to_dict=lambda: {"job_id": "job-1", "status": "accepted"},
            ),
        ]
        monkeypatch.setattr(db_ops, "get_all_jobs", Mock(return_value=([job.to_dict() for job in jobs], 2)))

        response = digitize_test_client.get("/v1/jobs?latest=true&operation=digitization")

        assert response.status_code == 200
        body = response.json()
        assert body["pagination"]["total"] == 1
        assert body["data"][0]["job_id"] == "job-2"

    def test_get_job_by_id(self, digitize_test_client, monkeypatch, tmp_path):
        monkeypatch.setattr(
            db_ops,
            "get_job",
            Mock(return_value={"job_id": "job-123"}),
        )

        response = digitize_test_client.get("/v1/jobs/job-123")

        assert response.status_code == 200
        assert response.json() == {"job_id": "job-123"}

    def test_get_missing_job_returns_404(self, digitize_test_client, monkeypatch):
        monkeypatch.setattr(
            db_ops,
            "get_job",
            Mock(return_value=None),
        )

        response = digitize_test_client.get("/v1/jobs/job-404")

        assert response.status_code == 404

    def test_delete_completed_job_succeeds(self, digitize_test_client, monkeypatch):
        import digitize.api.v1.jobs as jobs_router_module

        monkeypatch.setattr(
            db_ops,
            "get_job",
            Mock(return_value={"job_id": "job-123", "status": JobStatus.COMPLETED.value}),
        )
        mock_delete = Mock()
        # jobs.py references db_manager through its own module namespace, which the
        # fixture replaced with a mock.  Patch delete_job on that mock directly.
        monkeypatch.setattr(jobs_router_module.db_manager, "delete_job", mock_delete)

        response = digitize_test_client.delete("/v1/jobs/job-123")

        assert response.status_code == 204
        mock_delete.assert_called_once_with("job-123")

    def test_delete_active_job_returns_409(self, digitize_test_client, monkeypatch):
        monkeypatch.setattr(
            db_ops,
            "get_job",
            Mock(return_value={"job_id": "job-123", "status": JobStatus.IN_PROGRESS.value}),
        )

        response = digitize_test_client.delete("/v1/jobs/job-123")

        assert response.status_code == 409


@pytest.mark.unit
class TestDocumentEndpoints:
    def test_list_documents_with_status_and_name(self, digitize_test_client, monkeypatch):
        docs = [
            {
                "id": "doc-1",
                "name": "alpha.pdf",
                "type": "digitization",
                "status": "completed",
                "submitted_at": "2024-01-01T00:00:00Z",
            }
        ]
        monkeypatch.setattr(db_ops, "get_all_documents_paginated", Mock(return_value=(docs, 1)))

        response = digitize_test_client.get("/v1/documents?status=completed&name=alp")

        assert response.status_code == 200
        assert response.json()["data"][0]["id"] == "doc-1"

    def test_list_documents_invalid_status_returns_400(self, digitize_test_client):
        response = digitize_test_client.get("/v1/documents?status=bad-status")

        assert response.status_code == 400

    def test_get_document_metadata_without_and_with_details(self, digitize_test_client, monkeypatch):
        from digitize.models import DocumentDetailResponse
        mock_doc = DocumentDetailResponse(
            id="doc-1",
            job_id="job-1",
            name="sample.pdf",
            type="digitization",
            status="completed",
            output_format="json"
        )
        get_document_mock = Mock(return_value=mock_doc)
        monkeypatch.setattr(db_ops, "get_document", get_document_mock)
        monkeypatch.setattr(db_ops, "get_shadow_documents_for", Mock(return_value=[]))

        response = digitize_test_client.get("/v1/documents/doc-1")
        detailed = digitize_test_client.get("/v1/documents/doc-1?details=true")

        assert response.status_code == 200
        assert detailed.status_code == 200
        assert get_document_mock.call_args_list[0][1]["include_details"] is False
        assert get_document_mock.call_args_list[1][1]["include_details"] is True

    def test_get_document_metadata_includes_duplicate_names(self, digitize_test_client, monkeypatch):
        """GET /v1/documents/{id} must include duplicate_names from get_shadow_documents_for."""
        from digitize.models import DocumentDetailResponse
        mock_doc = DocumentDetailResponse(
            id="doc-1",
            job_id="job-1",
            name="original.pdf",
            type="ingestion",
            status="completed",
            output_format="json",
        )
        monkeypatch.setattr(db_ops, "get_document", Mock(return_value=mock_doc))
        monkeypatch.setattr(
            db_ops,
            "get_shadow_documents_for",
            Mock(return_value=["copy1.pdf", "copy2.pdf"]),
        )

        response = digitize_test_client.get("/v1/documents/doc-1")

        assert response.status_code == 200
        body = response.json()
        assert body["duplicate_names"] == ["copy1.pdf", "copy2.pdf"]

    def test_get_document_metadata_no_duplicates_returns_empty_list(self, digitize_test_client, monkeypatch):
        """GET /v1/documents/{id} returns duplicate_names: [] when there are no shadows."""
        from digitize.models import DocumentDetailResponse
        mock_doc = DocumentDetailResponse(
            id="doc-2",
            job_id="job-2",
            name="unique.pdf",
            type="ingestion",
            status="completed",
            output_format="json",
        )
        monkeypatch.setattr(db_ops, "get_document", Mock(return_value=mock_doc))
        monkeypatch.setattr(db_ops, "get_shadow_documents_for", Mock(return_value=[]))

        response = digitize_test_client.get("/v1/documents/doc-2")

        assert response.status_code == 200
        assert response.json()["duplicate_names"] == []

    def test_get_missing_document_returns_404(self, digitize_test_client, monkeypatch):
        # Mock get_document to raise FileNotFoundError which should be caught and converted to 404
        def mock_get_document(doc_id, include_details=False):
            raise FileNotFoundError(f"Document with ID '{doc_id}' not found")

        monkeypatch.setattr(db_ops, "get_document", mock_get_document)

        response = digitize_test_client.get("/v1/documents/doc-404")

        assert response.status_code == 404

    def test_get_document_content(self, digitize_test_client, monkeypatch):
        monkeypatch.setattr(
            digitize_app.dg_util,
            "get_document_content",
            Mock(return_value={"result": {"text": "hello"}, "output_format": "json"}),
        )

        response = digitize_test_client.get("/v1/documents/doc-1/content")

        assert response.status_code == 200
        assert response.json()["output_format"] == "json"

    def test_delete_document_success(self, digitize_test_client, monkeypatch):
        from digitize.models import DocumentDetailResponse
        from digitize.utils.storage import storage_manager
        mock_doc = DocumentDetailResponse(
            id="doc-1",
            job_id="job-1",
            name="test.pdf",
            type="digitization",
            status="completed",
            output_format="json"
        )
        # The delete endpoint uses dg_util.get_document, not db_ops.get_document
        monkeypatch.setattr(
            digitize_app.dg_util,
            "get_document",
            Mock(return_value=mock_doc),
        )
        # File deletion now goes through StorageManager
        delete_content_mock = Mock()
        monkeypatch.setattr(storage_manager, "delete_document_content", delete_content_mock)

        fake_vector_store = Mock()
        fake_vector_store.delete_document_by_id.return_value = 5

        with patch("common.db_utils.get_vector_store", return_value=fake_vector_store):
            response = digitize_test_client.delete("/v1/documents/doc-1")

        assert response.status_code == 204
        fake_vector_store.delete_document_by_id.assert_called_once_with("doc-1")
        delete_content_mock.assert_called_once_with("doc-1", output_format="json")

    def test_delete_active_document_returns_409(self, digitize_test_client, monkeypatch):
        from digitize.models import DocumentDetailResponse
        mock_doc = DocumentDetailResponse(
            id="doc-1",
            job_id="job-1",
            name="test.pdf",
            type="digitization",
            status="in_progress",
            output_format="json"
        )
        # The delete endpoint uses dg_util.get_document, not db_ops.get_document
        monkeypatch.setattr(
            digitize_app.dg_util,
            "get_document",
            Mock(return_value=mock_doc),
        )
        monkeypatch.setattr(digitize_app.dg_util, "is_document_in_active_job", Mock(return_value=True))

        response = digitize_test_client.delete("/v1/documents/doc-1")

        assert response.status_code == 409

    def test_bulk_delete_requires_confirmation(self, digitize_test_client):
        response = digitize_test_client.delete("/v1/documents?confirm=false")

        assert response.status_code == 400

    def test_bulk_delete_with_active_jobs_returns_409(self, digitize_test_client, monkeypatch):
        monkeypatch.setattr(digitize_app.dg_util, "has_active_jobs", Mock(return_value=(True, ["job-1"])))

        response = digitize_test_client.delete("/v1/documents?confirm=true")

        assert response.status_code == 409

    def test_bulk_delete_success(self, digitize_test_client):
        # reset_db now lives in documents_router_module (api/v1/documents.py)
        reset_db_mock = cast(Mock, documents_router_module.reset_db)

        response = digitize_test_client.delete("/v1/documents?confirm=true")

        assert response.status_code == 204
        reset_db_mock.assert_called_once()


@pytest.mark.unit
class TestImportExportEndpoints:
    def test_import_metadata_success(self, digitize_test_client, monkeypatch):
        payload = {
            "data": {
                "jobs": [
                    {
                        "job_id": "job-1",
                        "operation": "ingestion",
                        "status": "completed",
                        "job_name": "Import Job",
                        "submitted_at": "2024-01-01T00:00:00Z",
                        "completed_at": "2024-01-01T01:00:00Z",
                        "stats": {"total_documents": 1, "completed": 1, "failed": 0, "in_progress": 0},
                        "error": None,
                    }
                ],
                "documents": [
                    {
                        "id": "doc-1",
                        "job_id": "job-1",
                        "name": "sample.pdf",
                        "type": "ingestion",
                        "status": "completed",
                        "output_format": "json",
                        "submitted_at": "2024-01-01T00:00:00Z",
                        "completed_at": "2024-01-01T00:30:00Z",
                        "error": None,
                        "metadata": {"pages": 2},
                    }
                ],
            },
            "validate_only": False,
        }

        monkeypatch.setattr(digitize_app.dg_util, "has_active_jobs", Mock(return_value=(False, [])))
        monkeypatch.setattr(
            db_ops,
            "import_metadata",
            Mock(
                return_value=ImportResponse(
                    status="completed",
                    summary={
                        "jobs": {"total_received": 1, "imported": 1, "skipped": 0, "failed": 0},
                        "documents": {"total_received": 1, "imported": 1, "skipped": 0, "failed": 0},
                    },
                    duration_seconds=0.1,
                )
            ),
        )

        response = digitize_test_client.post("/v1/import", json=payload)

        assert response.status_code == 200
        assert response.json()["summary"]["jobs"]["imported"] == 1

    def test_import_metadata_rejects_when_active_jobs_exist(self, digitize_test_client, monkeypatch):
        monkeypatch.setattr(digitize_app.dg_util, "has_active_jobs", Mock(return_value=(True, ["job-active"])))

        response = digitize_test_client.post(
            "/v1/import",
            json={
                "data": {
                    "jobs": [{"job_id": "job-1", "operation": "ingestion", "status": "completed", "submitted_at": "2024-01-01T00:00:00Z", "stats": {}}],
                    "documents": [],
                }
            },
        )

        assert response.status_code == 409
        assert "job-active" in response.text

    def test_import_metadata_rejects_too_many_records(self, digitize_test_client, monkeypatch):
        monkeypatch.setattr(digitize_app.dg_util, "has_active_jobs", Mock(return_value=(False, [])))
        # MAX_IMPORT_RECORDS lives in the admin router module (api/v1/admin.py)
        monkeypatch.setattr(jobs_router_module, "MAX_IMPORT_RECORDS", 1)

        response = digitize_test_client.post(
            "/v1/import",
            json={
                "data": {
                    "jobs": [
                        {"job_id": "job-1", "operation": "ingestion", "status": "completed", "submitted_at": "2024-01-01T00:00:00Z", "stats": {}},
                        {"job_id": "job-2", "operation": "ingestion", "status": "completed", "submitted_at": "2024-01-01T00:00:00Z", "stats": {}},
                    ],
                    "documents": [],
                }
            },
        )

        assert response.status_code == 413

    def test_import_metadata_record_limit_counts_document_checksums(self, digitize_test_client, monkeypatch):
        monkeypatch.setattr(digitize_app.dg_util, "has_active_jobs", Mock(return_value=(False, [])))
        monkeypatch.setattr(jobs_router_module, "MAX_IMPORT_RECORDS", 1)

        response = digitize_test_client.post(
            "/v1/import",
            json={
                "data": {
                    "document_checksums": [
                        {"checksum": "a", "type": "ingestion", "doc_id": "doc-1"},
                        {"checksum": "b", "type": "ingestion", "doc_id": "doc-2"},
                    ],
                }
            },
        )

        assert response.status_code == 413

    def test_export_metadata_default_limit(self, digitize_test_client, monkeypatch):
        export_metadata_mock = Mock(
            return_value=ExportResponse(
                status="completed",
                data={"jobs": [], "documents": []},
                summary={
                    "jobs": {"total_exported": 0, "completed": 0, "failed": 0},
                    "documents": {"total_exported": 0, "completed": 0, "failed": 0},
                },
                export_timestamp="2024-01-01T00:00:00Z",
                duration_seconds=0.1,
                pagination={
                    "limit": db_ops.IMPORT_EXPORT_DEFAULT_LIMIT,
                    "offset": 0,
                    "has_more": False,
                    "total_records": 0,
                    "returned_records": 0,
                },
            )
        )
        monkeypatch.setattr(db_ops, "export_metadata", export_metadata_mock)

        response = digitize_test_client.get("/v1/export")

        assert response.status_code == 200
        export_metadata_mock.assert_called_once_with(
            limit=db_ops.IMPORT_EXPORT_DEFAULT_LIMIT, offset=0
        )

    def test_export_metadata_limit_minus_one(self, digitize_test_client, monkeypatch):
        export_metadata_mock = Mock(
            return_value=ExportResponse(
                status="completed",
                data={"jobs": [{"job_id": "job-1", "operation": "ingestion", "status": "completed", "submitted_at": "2024-01-01T00:00:00Z", "stats": {}}], "documents": []},
                summary={
                    "jobs": {"total_exported": 1, "completed": 1, "failed": 0},
                    "documents": {"total_exported": 0, "completed": 0, "failed": 0},
                },
                export_timestamp="2024-01-01T00:00:00Z",
                duration_seconds=0.1,
                pagination={
                    "limit": 1,
                    "offset": 0,
                    "has_more": False,
                    "total_records": 1,
                    "returned_records": 1,
                },
            )
        )
        monkeypatch.setattr(db_ops, "export_metadata", export_metadata_mock)

        response = digitize_test_client.get("/v1/export?limit=-1")

        assert response.status_code == 200
        export_metadata_mock.assert_called_once_with(limit=-1, offset=0)

    def test_export_metadata_invalid_limit_returns_400(self, digitize_test_client):
        response = digitize_test_client.get("/v1/export?limit=0")

        assert response.status_code == 400


@pytest.mark.unit
class TestImportContentEndpoint:
    @pytest.fixture
    def content_env(self, digitize_test_client, monkeypatch, tmp_path):
        """Stub lock/active-job/DB lookups and point storage at tmp_path."""
        import digitize.utils.storage as storage_module

        digitized_dir = tmp_path / "content"
        digitized_dir.mkdir()
        monkeypatch.setattr(
            storage_module,
            "settings",
            SimpleNamespace(digitize=SimpleNamespace(digitized_docs_dir=digitized_dir)),
        )
        monkeypatch.setattr(db_ops, "acquire_import_export_lock", AsyncMock(return_value=True))
        monkeypatch.setattr(db_ops, "release_import_export_lock", AsyncMock())
        monkeypatch.setattr(digitize_app.dg_util, "has_active_jobs", Mock(return_value=(False, [])))
        monkeypatch.setattr(
            digitize_app.dg_util,
            "get_document",
            Mock(return_value=SimpleNamespace(output_format="json")),
        )
        return digitize_test_client, digitized_dir

    def test_writes_json_content(self, content_env):
        client, digitized_dir = content_env

        response = client.post(
            "/v1/import/content/doc-1",
            json={"result": {"pages": [1, 2]}, "output_format": "json"},
        )

        assert response.status_code == 200
        assert response.json() == {"doc_id": "doc-1", "status": "imported"}
        assert (digitized_dir / "doc-1.json").read_text(encoding="utf-8") == '{"pages": [1, 2]}'

    def test_existing_content_is_not_overwritten(self, content_env):
        client, digitized_dir = content_env
        (digitized_dir / "doc-1.json").write_text('{"keep": true}', encoding="utf-8")

        response = client.post(
            "/v1/import/content/doc-1",
            json={"result": {"keep": False}, "output_format": "json"},
        )

        assert response.status_code == 200
        assert response.json()["status"] == "skipped"
        assert (digitized_dir / "doc-1.json").read_text(encoding="utf-8") == '{"keep": true}'

    def test_unknown_document_returns_404(self, content_env, monkeypatch):
        client, digitized_dir = content_env
        monkeypatch.setattr(
            digitize_app.dg_util, "get_document", Mock(side_effect=FileNotFoundError("nope"))
        )

        response = client.post(
            "/v1/import/content/ghost",
            json={"result": {}, "output_format": "json"},
        )

        assert response.status_code == 404
        assert not list(digitized_dir.iterdir())

    def test_format_mismatch_returns_400(self, content_env):
        client, digitized_dir = content_env

        response = client.post(
            "/v1/import/content/doc-1",
            json={"result": "# md", "output_format": "md"},
        )

        assert response.status_code == 400
        assert not list(digitized_dir.iterdir())

    def test_rejects_when_active_jobs_exist(self, content_env, monkeypatch):
        client, digitized_dir = content_env
        monkeypatch.setattr(
            digitize_app.dg_util, "has_active_jobs", Mock(return_value=(True, ["job-active"]))
        )

        response = client.post(
            "/v1/import/content/doc-1",
            json={"result": {}, "output_format": "json"},
        )

        assert response.status_code == 409
        assert not list(digitized_dir.iterdir())

    def test_text_content_requires_string(self, content_env, monkeypatch):
        client, digitized_dir = content_env
        monkeypatch.setattr(
            digitize_app.dg_util,
            "get_document",
            Mock(return_value=SimpleNamespace(output_format="txt")),
        )

        response = client.post(
            "/v1/import/content/doc-1",
            json={"result": {"not": "a string"}, "output_format": "txt"},
        )

        assert response.status_code == 400
        assert not list(digitized_dir.iterdir())

    def test_path_traversal_doc_id_cannot_escape(self, content_env, monkeypatch):
        client, digitized_dir = content_env
        monkeypatch.setattr(
            digitize_app.dg_util, "get_document", Mock(side_effect=FileNotFoundError("nope"))
        )

        response = client.post(
            "/v1/import/content/..%2F..%2Fevil",
            json={"result": {}, "output_format": "json"},
        )

        assert response.status_code in (404, 400)
        assert not list(digitized_dir.parent.glob("**/evil*"))
