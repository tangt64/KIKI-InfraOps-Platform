from __future__ import annotations

import re


KEY_VALUE_SECRET_RE = re.compile(
    r"(?i)\b(password|passwd|token|secret|api[_-]?key|authorization|private[_-]?key)"
    r"\b(\s*[:=]\s*)([^\s,;]+)"
)
BEARER_TOKEN_RE = re.compile(r"(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+")
URL_CREDENTIAL_RE = re.compile(r"(?P<scheme>https?://)(?P<credentials>[^/@\s:]+:[^/@\s]+)@")
PRIVATE_KEY_BLOCK_RE = re.compile(
    r"-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----",
    flags=re.DOTALL,
)


def redact_sensitive_text(text: str) -> str:
    value = str(text or "")
    value = PRIVATE_KEY_BLOCK_RE.sub("[REDACTED PRIVATE KEY]", value)
    value = BEARER_TOKEN_RE.sub("Bearer [REDACTED]", value)
    value = URL_CREDENTIAL_RE.sub(r"\g<scheme>[REDACTED]@", value)
    return KEY_VALUE_SECRET_RE.sub(r"\1\2[REDACTED]", value)
