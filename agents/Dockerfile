# ChaosPilot Python Investigation Service (non-root, pinned runtime deps, internal-only)
# Build from repository root so both agents/ and contracts/ are available:
#   docker build -f agents/Dockerfile -t chaospilot/investigator:v1 .

FROM python:3.12-slim

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    PIP_DISABLE_PIP_VERSION_CHECK=1 \
    PIP_NO_CACHE_DIR=1

WORKDIR /app/agents

# Install strictly pinned runtime dependencies (no dev/test tools, no .venv).
COPY agents/requirements.txt /app/agents/requirements.txt
RUN pip install --no-cache-dir -r /app/agents/requirements.txt

# Preserve repository layout so DEFAULT_CONTRACTS_DIR resolves to /app/contracts.
COPY contracts/*.schema.json /app/contracts/
COPY agents/investigator /app/agents/investigator

# Run as unprivileged fixed numeric UID/GID without creating unnecessary home files.
USER 65532:65532

EXPOSE 8090

HEALTHCHECK --interval=10s --timeout=3s --start-period=10s --retries=3 \
    CMD ["python", "-c", "import urllib.request; urllib.request.urlopen('http://127.0.0.1:8090/healthz', timeout=2).read()"]

CMD ["uvicorn", "investigator.app:create_app", "--factory", "--host", "0.0.0.0", "--port", "8090"]
