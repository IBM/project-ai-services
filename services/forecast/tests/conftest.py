"""
Pytest configuration and fixtures for forecast service tests.

The tests run without a real database or Triton.
"""

import os
from unittest.mock import patch

import pytest

# CRITICAL: Set environment variable BEFORE any imports that might use diagnostic_logger
# This prevents stderr monitoring from starting during test collection
os.environ["DISABLE_CRASH_HANDLER"] = "1"

# DISABLE_CRASH_HANDLER is already set above; importing diagnostic_logger here
# ensures the module is loaded before any app code so the env-var guard inside
# setup_comprehensive_crash_handler fires on the first real call.
import common.diagnostic_logger  # noqa: F401,E402


@pytest.fixture(scope="session", autouse=True)
def mock_diagnostic_crash_handler():
    """Keep DISABLE_CRASH_HANDLER set for any late-bound code paths."""
    # Nothing that starts the app has a database, so no boot recovery or scheduler can run either.
    with patch.dict(os.environ, {"DISABLE_CRASH_HANDLER": "1"}), patch(
        "forecast.app.check_db_configured", return_value=None
    ), patch("forecast.app.recover"), patch("forecast.app.start_scheduler"), patch(
        "forecast.app.register_missing_scheduled_jobs"
    ), patch("forecast.app.stop_scheduler"):
        yield


@pytest.fixture(autouse=True)
def enable_logger_propagation():
    """Ensure named loggers propagate to root so pytest's caplog captures records."""
    import logging

    loggers = [logging.getLogger(name) for name in ("forecast_server", "forecast_db", "forecast_triton", "forecast_scheduler", "forecast_recovery")]
    original_flags = [logger.propagate for logger in loggers]
    for logger in loggers:
        logger.propagate = True
    try:
        yield
    finally:
        for logger, original in zip(loggers, original_flags):
            logger.propagate = original
