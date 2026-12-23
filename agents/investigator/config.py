"""Environment-driven configuration for the Python investigation service."""

from __future__ import annotations

import os
from dataclasses import dataclass
from urllib.parse import urlparse


@dataclass(frozen=True)
class Settings:
    """Immutable runtime settings for the read-only investigation service."""

    go_api_base_url: str = "http://127.0.0.1:8080"
    http_timeout_seconds: float = 5.0
    operation_timeout_seconds: float = 12.0
    max_response_bytes: int = 2 * 1024 * 1024  # 2 MiB
    max_samples_in_context: int = 25
    log_level: str = "INFO"
    gemini_enabled: bool = False
    gemini_api_key: str = ""
    gemini_model: str = ""
    gemini_base_url: str = "https://generativelanguage.googleapis.com"
    gemini_timeout_seconds: float = 15.0
    gemini_max_output_tokens: int = 2048
    max_model_attempts: int = 2
    max_validation_retries: int = 1
    workflow_timeout_seconds: float = 35.0

    def __post_init__(self) -> None:
        base = self.go_api_base_url.strip()
        if not base:
            raise ValueError("CHAOSPILOT_GO_API_BASE_URL must not be empty")
        parsed = urlparse(base)
        if parsed.scheme not in ("http", "https") or not parsed.netloc:
            raise ValueError("CHAOSPILOT_GO_API_BASE_URL must be a valid http/https URL")
        if parsed.username is not None or parsed.password is not None:
            raise ValueError("CHAOSPILOT_GO_API_BASE_URL must not embed credentials")
        if parsed.query or parsed.fragment:
            raise ValueError("CHAOSPILOT_GO_API_BASE_URL must not include query or fragment")
        object.__setattr__(self, "go_api_base_url", base.rstrip("/"))

        if self.http_timeout_seconds <= 0 or self.http_timeout_seconds > 60:
            raise ValueError("http_timeout_seconds must be in (0, 60]")
        if self.operation_timeout_seconds <= 0 or self.operation_timeout_seconds > 120:
            raise ValueError("operation_timeout_seconds must be in (0, 120]")
        if self.operation_timeout_seconds < self.http_timeout_seconds:
            raise ValueError("operation_timeout_seconds must be >= http_timeout_seconds")
        if self.gemini_timeout_seconds <= 0 or self.gemini_timeout_seconds > 60:
            raise ValueError("gemini_timeout_seconds must be in (0, 60]")
        if self.max_model_attempts < 1 or self.max_model_attempts > 4:
            raise ValueError("max_model_attempts must be in [1, 4]")
        if self.max_validation_retries < 0 or self.max_validation_retries >= self.max_model_attempts:
            raise ValueError("max_validation_retries must be in [0, max_model_attempts)")
        if self.workflow_timeout_seconds <= 0 or self.workflow_timeout_seconds > 120:
            raise ValueError("workflow_timeout_seconds must be in (0, 120]")
        if self.workflow_timeout_seconds < self.operation_timeout_seconds:
            raise ValueError("workflow_timeout_seconds must be >= operation_timeout_seconds")
        if self.max_response_bytes < 1024 or self.max_response_bytes > 10 * 1024 * 1024:
            raise ValueError("max_response_bytes must be between 1 KiB and 10 MiB")
        if self.max_samples_in_context < 1 or self.max_samples_in_context > 121:
            raise ValueError("max_samples_in_context must be between 1 and 121")
        level = self.log_level.strip().upper()
        if level not in ("DEBUG", "INFO", "WARNING", "ERROR"):
            raise ValueError(f"invalid log level: {self.log_level!r}")
        object.__setattr__(self, "log_level", level)

        if self.gemini_enabled:
            if not self.gemini_api_key.strip():
                raise ValueError("CHAOSPILOT_GEMINI_API_KEY must be set when CHAOSPILOT_GEMINI_ENABLED=true")
            if not self.gemini_model.strip():
                raise ValueError("CHAOSPILOT_GEMINI_MODEL must be set when CHAOSPILOT_GEMINI_ENABLED=true")
            min_wf = self.gemini_timeout_seconds * self.max_model_attempts
            if self.workflow_timeout_seconds < min_wf:
                raise ValueError(
                    f"workflow_timeout_seconds ({self.workflow_timeout_seconds}s) must be >= "
                    f"gemini_timeout_seconds * max_model_attempts ({min_wf}s)"
                )


def _parse_bool(raw: str) -> bool:
    norm = raw.strip().lower()
    if norm in ("1", "true", "yes"):
        return True
    if norm in ("0", "false", "no", ""):
        return False
    raise ValueError(f"invalid boolean value: {raw!r}")


def load_settings(env: dict[str, str] | None = None) -> Settings:
    """Load validated Settings from the provided environment mapping or os.environ."""
    src = env if env is not None else os.environ
    return Settings(
        go_api_base_url=src.get("CHAOSPILOT_GO_API_BASE_URL", "http://127.0.0.1:8080"),
        http_timeout_seconds=float(src.get("CHAOSPILOT_INVESTIGATOR_HTTP_TIMEOUT_S", "5.0")),
        operation_timeout_seconds=float(src.get("CHAOSPILOT_INVESTIGATOR_OP_TIMEOUT_S", "12.0")),
        max_response_bytes=int(src.get("CHAOSPILOT_INVESTIGATOR_MAX_RESPONSE_BYTES", str(2 * 1024 * 1024))),
        max_samples_in_context=int(src.get("CHAOSPILOT_INVESTIGATOR_MAX_SAMPLES", "25")),
        log_level=src.get("CHAOSPILOT_LOG_LEVEL", "INFO"),
        gemini_enabled=_parse_bool(src.get("CHAOSPILOT_GEMINI_ENABLED", "false")),
        gemini_api_key=src.get("CHAOSPILOT_GEMINI_API_KEY", ""),
        gemini_model=src.get("CHAOSPILOT_GEMINI_MODEL", ""),
        gemini_base_url=src.get("CHAOSPILOT_GEMINI_BASE_URL", "https://generativelanguage.googleapis.com"),
        gemini_timeout_seconds=float(src.get("CHAOSPILOT_GEMINI_TIMEOUT_S", "15.0")),
        gemini_max_output_tokens=int(src.get("CHAOSPILOT_GEMINI_MAX_OUTPUT_TOKENS", "2048")),
        max_model_attempts=int(src.get("CHAOSPILOT_INVESTIGATOR_MAX_MODEL_ATTEMPTS", "2")),
        max_validation_retries=int(src.get("CHAOSPILOT_INVESTIGATOR_MAX_VALIDATION_RETRIES", "1")),
        workflow_timeout_seconds=float(src.get("CHAOSPILOT_INVESTIGATOR_WORKFLOW_TIMEOUT_S", "35.0")),
    )
