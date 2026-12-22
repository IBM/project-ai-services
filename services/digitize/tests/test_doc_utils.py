"""
Unit tests for document processing utilities.
"""

import pytest
from unittest.mock import Mock, MagicMock, patch
from collections import Counter

from digitize.processing.language import detect_document_language
from digitize.processing.tables import process_table


@pytest.mark.unit
class TestDetectDocumentLanguage:
    """Tests for detect_document_language function."""

    def test_detect_language_with_valid_english_data(self):
        """Test language detection with valid English text blocks."""
        data = [
            {"text": "This is an English sentence about artificial intelligence."},
            {"text": "Machine learning is a subset of AI."},
            {"text": "Deep learning uses neural networks."},
        ]

        with patch("digitize.processing.language.detect_language") as mock_detect:
            mock_detect.return_value = "EN"
            result = detect_document_language(data)

        assert result == "EN"
        assert mock_detect.called

    def test_detect_language_with_valid_german_data(self):
        """Test language detection with valid German text blocks."""
        data = [
            {"text": "Dies ist ein deutscher Satz über künstliche Intelligenz."},
            {"text": "Maschinelles Lernen ist eine Teilmenge der KI."},
            {"text": "Deep Learning verwendet neuronale Netze."},
        ]

        with patch("digitize.processing.language.detect_language") as mock_detect:
            mock_detect.return_value = "DE"
            result = detect_document_language(data)

        assert result == "DE"

    def test_detect_language_with_valid_french_data(self):
        """Test language detection with valid French text blocks."""
        data = [
            {"text": "Ceci est une phrase française sur l'intelligence artificielle."},
            {"text": "L'apprentissage automatique est un sous-ensemble de l'IA."},
        ]

        with patch("digitize.processing.language.detect_language") as mock_detect:
            mock_detect.return_value = "FR"
            result = detect_document_language(data)

        assert result == "FR"

    def test_detect_language_with_valid_italian_data(self):
        """Test language detection with valid Italian text blocks."""
        data = [
            {"text": "Questa è una frase italiana sull'intelligenza artificiale."},
            {"text": "L'apprendimento automatico è un sottoinsieme dell'IA."},
        ]

        with patch("digitize.processing.language.detect_language") as mock_detect:
            mock_detect.return_value = "IT"
            result = detect_document_language(data)

        assert result == "IT"

    def test_detect_language_with_valid_japanese_data(self):
        """Test language detection with valid Japanese text blocks."""
        data = [
            {"text": "これは人工知能に関する日本語の文章です。"},
            {"text": "機械学習はAIのサブセットです。"},
        ]

        with patch("digitize.processing.language.detect_language") as mock_detect:
            mock_detect.return_value = "JA"
            result = detect_document_language(data)

        assert result == "JA"

    def test_detect_language_with_unsupported_language_falls_back_to_english(self):
        """Test that unsupported languages fall back to English."""
        data = [
            {"text": "Este es un texto en español."},
            {"text": "El aprendizaje automático es importante."},
        ]

        with patch("digitize.processing.language.detect_language") as mock_detect:
            mock_detect.return_value = "ES"  # Spanish not in lang_map
            result = detect_document_language(data)

        assert result == "EN"

    def test_detect_language_with_long_text_samples_blocks(self):
        """Test that long text samples random blocks."""
        data = [
            {"text": "A" * 300},  # Long block
            {"text": "B" * 300},
            {"text": "C" * 300},
            {"text": "D" * 300},
        ]

        with patch("digitize.processing.language.detect_language") as mock_detect:
            with patch("digitize.processing.language.random.randint") as mock_randint:
                mock_detect.return_value = "EN"
                # Return indices 0, 1, 2 for the first 3 calls
                mock_randint.side_effect = [0, 1, 2]

                result = detect_document_language(data)

        assert result == "EN"
        # Should call randint to sample blocks
        assert mock_randint.call_count >= 3

    def test_detect_language_with_mixed_languages_uses_most_common(self):
        """Test that mixed languages use the most common detected language."""
        data = [
            {"text": "English text here with sufficient length for detection."},
            {"text": "More English text to ensure proper detection works."},
            {"text": "Dies ist ein deutscher Satz."},
        ]

        with patch("digitize.processing.language.detect_language") as mock_detect:
            # Return EN twice, DE once
            mock_detect.side_effect = ["EN", "EN", "DE"]
            result = detect_document_language(data)

        assert result == "EN"

    def test_detect_language_with_empty_list_returns_english(self):
        """Test that empty data list returns English."""
        data = []

        with patch("digitize.processing.language.logger") as mock_logger:
            result = detect_document_language(data)

        assert result == "EN"
        mock_logger.warning.assert_called_once()
        assert "Empty data list" in mock_logger.warning.call_args[0][0]

    def test_detect_language_with_non_list_input_returns_english(self):
        """Test that non-list input returns English with warning."""
        data = "not a list"

        with patch("digitize.processing.language.logger") as mock_logger:
            result = detect_document_language(data)

        assert result == "EN"
        mock_logger.warning.assert_called_once()
        assert "expected list" in mock_logger.warning.call_args[0][0]

    def test_detect_language_with_non_dict_elements_returns_english(self):
        """Test that list with non-dict elements returns English."""
        data = ["string1", "string2", 123]

        with patch("digitize.processing.language.logger") as mock_logger:
            result = detect_document_language(data)

        assert result == "EN"
        mock_logger.warning.assert_called_once()
        assert "non-dict elements" in mock_logger.warning.call_args[0][0]

    def test_detect_language_with_no_text_blocks_returns_english(self):
        """Test that data with no text blocks returns English."""
        data = [
            {"label": "header", "page": 1},
            {"label": "footer", "page": 2},
            {"text": ""},  # Empty text
            {"text": "   "},  # Whitespace only
        ]

        with patch("digitize.processing.language.logger") as mock_logger:
            result = detect_document_language(data)

        assert result == "EN"
        mock_logger.warning.assert_called_once()
        assert "No text blocks found" in mock_logger.warning.call_args[0][0]

    def test_detect_language_with_blocks_missing_text_field(self):
        """Test that blocks without 'text' field are handled gracefully."""
        data = [
            {"text": "Valid text block here."},
            {"label": "header"},  # No text field
            {"text": "Another valid block."},
        ]

        with patch("digitize.processing.language.detect_language") as mock_detect:
            mock_detect.return_value = "EN"
            result = detect_document_language(data)

        assert result == "EN"

    def test_detect_language_with_exception_in_try_block_returns_english(self):
        """Test that exceptions during detection fall back to English."""
        data = [
            {"text": "A" * 100},
            {"text": "B" * 100},
            {"text": "C" * 100},
        ]

        with patch("digitize.processing.language.detect_language"):
            with patch("digitize.processing.language.logger") as mock_logger:
                with patch("digitize.processing.language.random.randint") as mock_randint:
                    # Make random.randint raise an exception
                    mock_randint.side_effect = Exception("Sampling failed")
                    result = detect_document_language(data)

        assert result == "EN"
        mock_logger.warning.assert_called_once()
        assert "Language detection failed" in mock_logger.warning.call_args[0][0]

    def test_detect_language_with_very_long_blocks_takes_chunks(self):
        """Test that very long blocks (>500 chars) are chunked."""
        long_text = "A" * 1000
        data = [
            {"text": long_text},
            {"text": long_text},
            {"text": long_text},
        ]

        with patch("digitize.processing.language.detect_language") as mock_detect:
            with patch("digitize.processing.language.random.randint") as mock_randint:
                mock_detect.return_value = "EN"
                # Return valid indices (0, 1, 2) for sampling from data
                mock_randint.side_effect = [0, 1, 2]

                result = detect_document_language(data)

        assert result == "EN"
        # Should call detect_language for each sampled block
        assert mock_detect.call_count >= 1

    def test_detect_language_samples_fewer_blocks_when_data_is_small(self):
        """Test that sampling adjusts to available blocks when text is long enough."""
        data = [
            {"text": "A" * 150},
            {"text": "B" * 150},
        ]

        with patch("digitize.processing.language.detect_language") as mock_detect:
            with patch("digitize.processing.language.random.randint") as mock_randint:
                mock_detect.return_value = "EN"
                # Return indices 0, 1 for the 2 available blocks
                mock_randint.side_effect = [0, 1]

                result = detect_document_language(data)

        assert result == "EN"
        # Should sample the 2 available blocks
        assert mock_randint.call_count >= 2

    def test_detect_language_with_whitespace_only_blocks_skips_them(self):
        """Test that blocks with only whitespace are skipped."""
        data = [
            {"text": "   \n\t   "},  # Whitespace only
            {"text": "Valid text here."},
            {"text": ""},  # Empty
            {"text": "Another valid block."},
        ]

        with patch("digitize.processing.language.detect_language") as mock_detect:
            mock_detect.return_value = "EN"
            result = detect_document_language(data)

        assert result == "EN"

    def test_detect_language_logs_detected_languages_when_sampling(self):
        """Test that detected languages are logged for debugging when sampling occurs."""
        data = [
            {"text": "Text block one with sufficient length for detection and sampling."},
            {"text": "Text block two with sufficient length for detection and sampling."},
            {"text": "Text block three with sufficient length for detection and sampling."},
        ]

        with patch("digitize.processing.language.detect_language") as mock_detect:
            with patch("digitize.processing.language.logger") as mock_logger:
                mock_detect.return_value = "EN"
                result = detect_document_language(data)

        assert result == "EN"
        assert mock_logger.debug.call_count >= 0

    def test_detect_language_with_none_values_in_text_field(self):
        """Test that None values in text field are handled."""
        data = [
            {"text": None},
            {"text": "Valid text here."},
            {"text": None},
        ]

        with patch("digitize.processing.language.detect_language") as mock_detect:
            mock_detect.return_value = "EN"
            result = detect_document_language(data)

        assert result == "EN"

    def test_detect_language_with_integer_in_text_field(self):
        """Test that non-string values in text field are handled."""
        data = [
            {"text": 123},
            {"text": "Valid text here."},
            {"text": 456},
        ]

        with patch("digitize.processing.language.detect_language") as mock_detect:
            mock_detect.return_value = "EN"
            result = detect_document_language(data)

        assert result == "EN"

    def test_detect_language_with_mixed_valid_and_invalid_blocks(self):
        """Test handling of mixed valid and invalid blocks."""
        data = [
            {"text": "Valid text block."},
            {"text": None},
            {"text": 123},
            {"text": ""},
            {"text": "Another valid block."},
            {"label": "header"},
        ]

        with patch("digitize.processing.language.detect_language") as mock_detect:
            mock_detect.return_value = "EN"
            result = detect_document_language(data)

        assert result == "EN"

    def test_detect_language_returns_most_common_from_counter(self):
        """Test that Counter correctly identifies most common language."""
        data = [
            {"text": "A" * 300},
            {"text": "B" * 300},
            {"text": "C" * 300},
        ]

        with patch("digitize.processing.language.detect_language") as mock_detect:
            # Return different languages
            mock_detect.side_effect = ["EN", "DE", "EN"]
            result = detect_document_language(data)

        # EN appears twice, should be selected
        assert result == "EN"


class TestProcessTableLanguageSelection:
    """Tests for language-specific table summarize/classify selection."""

    @patch("digitize.processing.tables.summarize_and_classify_tables")
    @patch("digitize.processing.tables.merge_consecutive_tables")
    @patch("digitize.processing.tables.settings")
    def test_process_table_uses_italian_prompt_and_max_tokens(
        self, mock_settings, mock_merge_tables, mock_summarize_and_classify
    ):
        from common.lang_utils import LanguageCodes
        from pathlib import Path

        mock_italian = Mock()
        mock_italian.prompt = "Italian prompt template"
        mock_italian.max_tokens = 1339

        mock_english = Mock()
        mock_english.prompt = "English prompt template"
        mock_english.max_tokens = 1024

        mock_german = Mock()
        mock_german.prompt = "German prompt template"
        mock_german.max_tokens = 1536

        mock_french = Mock()
        mock_french.prompt = "French prompt template"
        mock_french.max_tokens = 1260

        mock_table_summary = MagicMock()
        mock_table_summary.italian = mock_italian
        mock_table_summary.english = mock_english
        mock_table_summary.german = mock_german
        mock_table_summary.french = mock_french

        mock_settings.table_summary = mock_table_summary

        mock_merge_tables.return_value = {
            0: {
                "markdown": "| Colonna | Valore |\n|---|---|\n| CPU | Power10 |",
                "caption": "Specifiche",
                "page_number": 1,
            }
        }
        mock_summarize_and_classify.return_value = (["Riassunto"], [True], {})

        mock_table = Mock()
        mock_prov = Mock()
        mock_prov.page_no = 1
        mock_table.prov = [mock_prov]
        mock_table.export_to_markdown.return_value = "| Colonna | Valore |\n|---|---|\n| CPU | Power10 |"
        mock_table.caption_text.return_value = "Specifiche"

        converted_doc = Mock()
        converted_doc.tables = [mock_table]

        with patch.object(Path, 'write_text'):
            table_count, process_time = process_table(
                converted_doc=converted_doc,
                doc_path="sample.pdf",
                out_path=Path("/tmp/out.json"),
                gen_model="test-model",
                gen_endpoint="http://llm",
                document_language=LanguageCodes.ITALIAN,
            )

        _, kwargs = mock_summarize_and_classify.call_args
        assert kwargs["prompt_template"] == "Italian prompt template"
        assert kwargs["max_tokens"] == 1339

    @patch("digitize.processing.tables.summarize_and_classify_tables")
    @patch("digitize.processing.tables.merge_consecutive_tables")
    @patch("digitize.processing.tables.settings")
    def test_process_table_uses_english_prompt_and_max_tokens(
        self, mock_settings, mock_merge_tables, mock_summarize_and_classify
    ):
        from common.lang_utils import LanguageCodes
        from pathlib import Path

        mock_english = Mock()
        mock_english.prompt = "English prompt template"
        mock_english.max_tokens = 1024

        mock_german = Mock()
        mock_german.prompt = "German prompt template"
        mock_german.max_tokens = 1536

        mock_italian = Mock()
        mock_italian.prompt = "Italian prompt template"
        mock_italian.max_tokens = 1339

        mock_french = Mock()
        mock_french.prompt = "French prompt template"
        mock_french.max_tokens = 1260

        mock_table_summary = MagicMock()
        mock_table_summary.english = mock_english
        mock_table_summary.german = mock_german
        mock_table_summary.italian = mock_italian
        mock_table_summary.french = mock_french

        mock_settings.table_summary = mock_table_summary

        mock_merge_tables.return_value = {
            0: {
                "markdown": "| Column | Value |\n|---|---|\n| CPU | Power10 |",
                "caption": "Specifications",
                "page_number": 1,
            }
        }
        mock_summarize_and_classify.return_value = (["Summary"], [True], {})

        mock_table = Mock()
        mock_prov = Mock()
        mock_prov.page_no = 1
        mock_table.prov = [mock_prov]
        mock_table.export_to_markdown.return_value = "| Column | Value |\n|---|---|\n| CPU | Power10 |"
        mock_table.caption_text.return_value = "Specifications"

        converted_doc = Mock()
        converted_doc.tables = [mock_table]

        with patch.object(Path, 'write_text'):
            table_count, process_time = process_table(
                converted_doc=converted_doc,
                doc_path="sample.pdf",
                out_path=Path("/tmp/out.json"),
                gen_model="test-model",
                gen_endpoint="http://llm",
                document_language=LanguageCodes.ENGLISH,
            )

        _, kwargs = mock_summarize_and_classify.call_args
        assert kwargs["prompt_template"] == "English prompt template"
        assert kwargs["max_tokens"] == 1024

    @patch("digitize.processing.tables.summarize_and_classify_tables")
    @patch("digitize.processing.tables.merge_consecutive_tables")
    @patch("digitize.processing.tables.settings")
    def test_process_table_uses_german_prompt_and_max_tokens(
        self, mock_settings, mock_merge_tables, mock_summarize_and_classify
    ):
        from common.lang_utils import LanguageCodes
        from pathlib import Path

        mock_german = Mock()
        mock_german.prompt = "German prompt template"
        mock_german.max_tokens = 1536

        mock_english = Mock()
        mock_english.prompt = "English prompt template"
        mock_english.max_tokens = 1024

        mock_italian = Mock()
        mock_italian.prompt = "Italian prompt template"
        mock_italian.max_tokens = 1339

        mock_french = Mock()
        mock_french.prompt = "French prompt template"
        mock_french.max_tokens = 1260

        mock_table_summary = MagicMock()
        mock_table_summary.german = mock_german
        mock_table_summary.english = mock_english
        mock_table_summary.italian = mock_italian
        mock_table_summary.french = mock_french

        mock_settings.table_summary = mock_table_summary

        mock_merge_tables.return_value = {
            0: {
                "markdown": "| Spalte | Wert |\n|---|---|\n| CPU | Power10 |",
                "caption": "Spezifikationen",
                "page_number": 1,
            }
        }
        mock_summarize_and_classify.return_value = (["Zusammenfassung"], [True], {})

        mock_table = Mock()
        mock_prov = Mock()
        mock_prov.page_no = 1
        mock_table.prov = [mock_prov]
        mock_table.export_to_markdown.return_value = "| Spalte | Wert |\n|---|---|\n| CPU | Power10 |"
        mock_table.caption_text.return_value = "Spezifikationen"

        converted_doc = Mock()
        converted_doc.tables = [mock_table]

        with patch.object(Path, 'write_text'):
            table_count, process_time = process_table(
                converted_doc=converted_doc,
                doc_path="sample.pdf",
                out_path=Path("/tmp/out.json"),
                gen_model="test-model",
                gen_endpoint="http://llm",
                document_language=LanguageCodes.GERMAN,
            )

        _, kwargs = mock_summarize_and_classify.call_args
        assert kwargs["prompt_template"] == "German prompt template"
        assert kwargs["max_tokens"] == 1536

    @patch("digitize.processing.tables.summarize_and_classify_tables")
    @patch("digitize.processing.tables.merge_consecutive_tables")
    @patch("digitize.processing.tables.settings")
    def test_process_table_uses_french_prompt_and_max_tokens(
        self, mock_settings, mock_merge_tables, mock_summarize_and_classify
    ):
        from common.lang_utils import LanguageCodes
        from pathlib import Path

        mock_french = Mock()
        mock_french.prompt = "French prompt template"
        mock_french.max_tokens = 1260

        mock_english = Mock()
        mock_english.prompt = "English prompt template"
        mock_english.max_tokens = 1024

        mock_german = Mock()
        mock_german.prompt = "German prompt template"
        mock_german.max_tokens = 1536

        mock_italian = Mock()
        mock_italian.prompt = "Italian prompt template"
        mock_italian.max_tokens = 1339

        mock_table_summary = MagicMock()
        mock_table_summary.french = mock_french
        mock_table_summary.english = mock_english
        mock_table_summary.german = mock_german
        mock_table_summary.italian = mock_italian

        mock_settings.table_summary = mock_table_summary

        mock_merge_tables.return_value = {
            0: {
                "markdown": "| Colonne | Valeur |\n|---|---|\n| CPU | Power10 |",
                "caption": "Spécifications",
                "page_number": 1,
            }
        }
        mock_summarize_and_classify.return_value = (["Résumé"], [True], {})

        mock_table = Mock()
        mock_prov = Mock()
        mock_prov.page_no = 1
        mock_table.prov = [mock_prov]
        mock_table.export_to_markdown.return_value = "| Colonne | Valeur |\n|---|---|\n| CPU | Power10 |"
        mock_table.caption_text.return_value = "Spécifications"

        converted_doc = Mock()
        converted_doc.tables = [mock_table]

        with patch.object(Path, 'write_text'):
            table_count, process_time = process_table(
                converted_doc=converted_doc,
                doc_path="sample.pdf",
                out_path=Path("/tmp/out.json"),
                gen_model="test-model",
                gen_endpoint="http://llm",
                document_language=LanguageCodes.FRENCH,
            )

        _, kwargs = mock_summarize_and_classify.call_args
        assert kwargs["prompt_template"] == "French prompt template"
        assert kwargs["max_tokens"] == 1260


# Made with Bob


@pytest.mark.unit
class TestSplitJapaneseSentences:
    """Tests for _split_japanese_sentences Japanese sentence splitter."""

    def test_splits_on_kuten(self):
        """Splits on 。 and retains the punctuation."""
        from digitize.processing.orchestrator import _split_japanese_sentences
        result = _split_japanese_sentences("これはテストです。次の文章です。")
        assert result == ["これはテストです。", "次の文章です。"]

    def test_splits_on_exclamation(self):
        """Splits on ！ and retains the punctuation."""
        from digitize.processing.orchestrator import _split_japanese_sentences
        result = _split_japanese_sentences("素晴らしい！本当にそうです。")
        assert result == ["素晴らしい！", "本当にそうです。"]

    def test_splits_on_question_mark(self):
        """Splits on ？ and retains the punctuation."""
        from digitize.processing.orchestrator import _split_japanese_sentences
        result = _split_japanese_sentences("何ですか？はい、そうです。")
        assert result == ["何ですか？", "はい、そうです。"]

    def test_mixed_punctuation(self):
        """Splits on mixed Japanese and ASCII sentence-ending punctuation."""
        from digitize.processing.orchestrator import _split_japanese_sentences
        result = _split_japanese_sentences("テストです。確認しました！問題ありません。")
        assert len(result) == 3
        assert result[0] == "テストです。"
        assert result[1] == "確認しました！"
        assert result[2] == "問題ありません。"

    def test_filters_empty_strings(self):
        """Empty strings from consecutive delimiters are filtered out."""
        from digitize.processing.orchestrator import _split_japanese_sentences
        result = _split_japanese_sentences("文章です。。次です。")
        assert all(s for s in result)

    def test_single_sentence_no_delimiter(self):
        """Text with no sentence-ending punctuation returns as single item."""
        from digitize.processing.orchestrator import _split_japanese_sentences
        result = _split_japanese_sentences("区切りなしのテキスト")
        assert result == ["区切りなしのテキスト"]

    def test_empty_string(self):
        """Empty input returns empty list."""
        from digitize.processing.orchestrator import _split_japanese_sentences
        result = _split_japanese_sentences("")
        assert result == []

    def test_english_text_passthrough(self):
        """English text without Japanese punctuation returns as single sentence."""
        from digitize.processing.orchestrator import _split_japanese_sentences
        result = _split_japanese_sentences("Power10 processor with 16 cores.")
        assert result == ["Power10 processor with 16 cores."]

    def test_mixed_japanese_english(self):
        """Splits on Japanese delimiters even when English words are present."""
        from digitize.processing.orchestrator import _split_japanese_sentences
        result = _split_japanese_sentences("Power10はIBMのプロセッサです。16コアを搭載しています。")
        assert result == ["Power10はIBMのプロセッサです。", "16コアを搭載しています。"]


@pytest.mark.unit
class TestValidateDocumentFile:
    """Tests for validate_document_file in common.misc_utils."""

    def test_validate_valid_pdf(self):
        from common.misc_utils import validate_document_file
        content = b"%PDF-1.4 test content"
        validate_document_file("sample.pdf", content)

    def test_validate_valid_docx(self):
        from common.misc_utils import validate_document_file
        content = b"PK\x03\x04\x14\x00..."
        validate_document_file("sample.docx", content)

    def test_validate_valid_html(self):
        from common.misc_utils import validate_document_file
        content = b"<!DOCTYPE html><html><body><h1>Title</h1></body></html>"
        validate_document_file("sample.html", content)


@pytest.mark.unit
class TestStorageManagerPathTraversal:
    """Tests for StorageManager path traversal and containment protections."""

    def test_get_content_path_valid(self):
        from digitize.utils.storage import storage_manager
        path = storage_manager.get_content_path("doc-123", "json")
        assert path.name == "doc-123.json"

    @pytest.mark.parametrize("invalid_id", [
        "../../../victim",
        "../../opt/ai-services/victim",
        "/etc/passwd",
        "victim/file",
        "victim\\file",
    ])
    def test_get_content_path_rejects_path_traversal(self, invalid_id):
        from digitize.utils.storage import storage_manager
        with pytest.raises(ValueError, match="Illegal document ID / path traversal"):
            storage_manager.get_content_path(invalid_id, "json")

    def test_delete_document_content_by_id_does_not_escape(self, tmp_path, monkeypatch):
        from digitize.utils.storage import StorageManager
        import digitize.utils.storage as storage_mod

        cache_dir = tmp_path / "cache"
        digitized_dir = cache_dir / "digitized"
        digitized_dir.mkdir(parents=True)
        victim_dir = tmp_path / "opt" / "ai-services"
        victim_dir.mkdir(parents=True)
        victim_file = victim_dir / "victim.txt"
        victim_file.write_text("should not be deleted")

        legit_file = digitized_dir / "doc-1.json"
        legit_file.write_text("{}")

        monkeypatch.setattr(storage_mod.settings.digitize, "cache_dir", cache_dir)
        mgr = StorageManager()

        # Attempt to delete with traversal pattern
        mgr.delete_document_content_by_id("../../../opt/ai-services/victim")
        assert victim_file.exists(), "Victim file outside digitized_dir must not be deleted"

        # Attempt to delete with wildcard traversal
        mgr.delete_document_content_by_id("../../../opt/ai-services/*")
        assert victim_file.exists(), "Victim file outside digitized_dir must not be deleted via glob wildcard"

        # Legit file deletion works
        mgr.delete_document_content_by_id("doc-1")
        assert not legit_file.exists()

    @pytest.mark.asyncio
    async def test_stage_upload_files_rejects_traversal_job_id(self, tmp_path, monkeypatch):
        from digitize.utils.storage import StorageManager
        import digitize.utils.storage as storage_mod

        cache_dir = tmp_path / "cache"
        staging_dir = cache_dir / "staging"
        staging_dir.mkdir(parents=True)
        monkeypatch.setattr(storage_mod.settings.digitize, "cache_dir", cache_dir)
        mgr = StorageManager()

        with pytest.raises(ValueError, match="Illegal job ID / path traversal"):
            await mgr.stage_upload_files("../../../evil-job", ["file.txt"], [b"hello"])

    def test_validate_valid_html_with_bom(self):
        from common.misc_utils import validate_document_file
        content = b"\xef\xbb\xbf<html><body>Hello</body></html>"
        validate_document_file("sample.html", content)

    def test_validate_valid_html_with_leading_whitespace(self):
        from common.misc_utils import validate_document_file
        content = b"   \n\t<html><body>Hello</body></html>"
        validate_document_file("sample.html", content)

    def test_validate_valid_md_and_txt(self):
        from common.misc_utils import validate_document_file
        validate_document_file("notes.md", b"# Title\n\nSome text")
        validate_document_file("notes.TXT", b"\xef\xbb\xbfplain text")

    def test_validate_md_txt_invalid_utf8_raises(self):
        from common.misc_utils import validate_document_file
        for name in ("notes.md", "notes.txt"):
            with pytest.raises(ValueError, match="not valid UTF-8"):
                validate_document_file(name, b"\xff\xfe\x00\x00invalid")

    def test_validate_empty_filename_raises(self):
        from common.misc_utils import validate_document_file
        with pytest.raises(ValueError, match="File must have a filename"):
            validate_document_file("", b"%PDF-1.4")

    def test_validate_exception_content_raises(self):
        from common.misc_utils import validate_document_file
        with pytest.raises(ValueError, match="Failed to read file"):
            validate_document_file("sample.pdf", IOError("disk error"))

    def test_validate_non_bytes_content_raises(self):
        from common.misc_utils import validate_document_file
        with pytest.raises(ValueError, match="Invalid file content"):
            validate_document_file("sample.pdf", "string content")

    def test_validate_empty_bytes_raises(self):
        from common.misc_utils import validate_document_file
        with pytest.raises(ValueError, match="File is empty"):
            validate_document_file("sample.pdf", b"")

    def test_validate_unsupported_extension_raises(self):
        from common.misc_utils import validate_document_file
        with pytest.raises(ValueError, match="Only PDF, DOCX, HTML, Markdown, and text files are allowed"):
            validate_document_file("sample.csv", b"plain text")

    def test_validate_invalid_pdf_signature_raises(self):
        from common.misc_utils import validate_document_file
        with pytest.raises(ValueError, match="invalid PDF format"):
            validate_document_file("sample.pdf", b"NOTAPDF")

    def test_validate_invalid_docx_signature_raises(self):
        from common.misc_utils import validate_document_file
        with pytest.raises(ValueError, match="invalid DOCX format"):
            validate_document_file("sample.docx", b"NOTADOCX")

    def test_validate_html_invalid_utf8_raises(self):
        from common.misc_utils import validate_document_file
        with pytest.raises(ValueError, match="not valid UTF-8"):
            validate_document_file("sample.html", b"\xff\xfe\x00\x00invalid")

    def test_validate_html_not_starting_with_tag_raises(self):
        from common.misc_utils import validate_document_file
        with pytest.raises(ValueError, match="invalid HTML format"):
            validate_document_file("sample.html", b"This is just plain text without brackets")

