IMAGE=forecast-service
TAG?=v0.0.10

run:
	PORT=$${PORT:-8500} /var/venv/bin/python -m uvicorn app:app --host 0.0.0.0 --port $$PORT
.PHONY: run
