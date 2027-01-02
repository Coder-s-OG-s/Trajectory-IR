"""Shared redaction heuristics for package export and context projection.

This is a keyword/pattern heuristic, not a general secret scanner. See
SECURITY.md. Used by:
- ``package/tir.py`` redacted export
- projection redaction (R08)
"""

from __future__ import annotations

import re
from typing import Any

# Keys whose values are redacted (case-insensitive substring match).
SECRET_KEY_RE = re.compile(
    r"(password|passwd|pass[_-]?phrase|secret|api[_-]?key|access[_-]?key"
    r"|authorization|credential|private[_-]?key"
    r"|database[_-]?url|connection[_-]?string|db[_-]?url|dsn)",
    re.IGNORECASE,
)

# Split names to recognize author metadata without weakening auth matching.
KEY_SEPARATOR_RE = re.compile(r"[^a-zA-Z0-9]+")
CAMEL_CASE_RE = re.compile(r"([a-z0-9])([A-Z])")
ACRONYM_RE = re.compile(r"([A-Z])([A-Z][a-z])")
AUTHOR_WORDS = frozenset({"author", "authors", "authored", "authorship"})
TOKEN_COUNT_SUFFIX_RE = re.compile(r"(?:(?i:[_-]tokens)|Tokens)\Z")
CREDENTIAL_TOKEN_RE = re.compile(r"otp|csrf|access|refresh|reset|session", re.IGNORECASE)

# Value shapes that look like a secret regardless of field name.
SECRET_VALUE_RE = re.compile(
    r"(AKIA[0-9A-Z]{16}"  # AWS access key id
    r"|[Bb]earer\s+[A-Za-z0-9\-_.=]{10,}"  # bearer token
    r"|gh[pousr]_[A-Za-z0-9]{20,}"  # GitHub token
    r"|sk-[A-Za-z0-9]{20,}"  # OpenAI-style secret key
    r"|[sr]k_live_[A-Za-z0-9]{8,}"  # Stripe live secret/restricted key
    r"|[sr]k_test_[A-Za-z0-9]{8,}"  # Stripe test secret/restricted key
    r"|xox[baprs]-[A-Za-z0-9-]{10,}"  # Slack token
    r"|AIza[0-9A-Za-z\-_]{35}"  # GCP API key
    r"|-----BEGIN[ A-Z]*PRIVATE KEY-----"  # PEM private key block
    r"|trajir-private-key:[0-9a-fA-F]{16,}"  # trajir keygen private key, whole or cut
    r"|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}"  # JWT
    r"|[a-zA-Z][a-zA-Z0-9+.-]*://[^:@\s]*:[^@\s]+@)"  # credential URI (scheme://user:pass@ or scheme://:pass@)
)

REDACTED = "[REDACTED]"


def _has_auth_key(key: str) -> bool:
    if "auth" not in key.lower():
        return False
    for part in KEY_SEPARATOR_RE.split(key):
        if part.lower() in AUTHOR_WORDS:
            continue
        words = ACRONYM_RE.sub(r"\1_\2", part)
        words = CAMEL_CASE_RE.sub(r"\1_\2", words)
        # Rejoin the other words to retain substring matching across case changes.
        remaining = "".join(
            "_" if word.lower() in AUTHOR_WORDS else word for word in words.split("_")
        )
        if "auth" in remaining.lower():
            return True
    return False


def _is_secret_key(key: str, value: Any) -> bool:
    if SECRET_KEY_RE.search(key) or _has_auth_key(key):
        return True

    if key.lower() == "tokenizer":
        return False

    # Ignore only the count suffix so other secret markers still apply.
    count_suffix = TOKEN_COUNT_SUFFIX_RE.search(key)
    if (
        count_suffix
        and count_suffix.start() > 0
        and isinstance(value, (int, float))
        and not isinstance(value, bool)
        and not CREDENTIAL_TOKEN_RE.search(key[: count_suffix.start()])
    ):
        key = key[: count_suffix.start()]
    return "token" in key.lower()


def redact_value(key: str, value: Any) -> Any:
    """Redact a single value by key name or secret-shaped string content."""
    if _is_secret_key(key, value):
        return REDACTED
    if isinstance(value, dict):
        return {k: redact_value(str(k), v) for k, v in value.items()}
    if isinstance(value, list):
        return [redact_value(key, item) for item in value]
    if isinstance(value, str) and SECRET_VALUE_RE.search(value):
        return REDACTED
    return value


def redact_payload(kind: str, payload: Any) -> dict[str, Any]:
    """Redact a node payload for projection or export.

    THOUGHT bodies are replaced with ``{\"redacted\": true}`` so private
    reasoning never enters projected context (R08) or shared packages.
    CONSTRAINT payloads are still redacted for secrets but keep structure
    (R04: never drop the node; only scrub fields).
    """
    if kind == "THOUGHT":
        return {"redacted": True}
    if isinstance(payload, dict):
        return {k: redact_value(str(k), v) for k, v in payload.items()}
    return {"redacted": True}


def redact_projection_context(context: dict[str, Any]) -> dict[str, Any]:
    """Return a copy of a projector-style context with secrets/thoughts scrubbed.

    Expected shape (from R04 ``ProjectResult.context`` or equivalent)::

        {\"items\": [{\"id\", \"kind\", \"payload\", ...}, ...], ...}

    CONSTRAINT items stay present; only payload fields are redacted in place.
    """
    items_in = context.get("items")
    if not isinstance(items_in, list):
        # Treat free-form context dict as a single redaction pass on top-level keys.
        return {k: redact_value(str(k), v) for k, v in context.items()}

    new_items: list[dict[str, Any]] = []
    for item in items_in:
        if not isinstance(item, dict):
            continue
        kind = str(item.get("kind") or "")
        payload = item.get("payload")
        new_item = dict(item)
        new_item["payload"] = redact_payload(kind, payload)
        new_items.append(new_item)

    out = dict(context)
    out["items"] = new_items
    out["redacted"] = True
    return out
