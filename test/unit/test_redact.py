"""Unit coverage for trajectory_ir.runtime.redact (R08)."""

from __future__ import annotations

import json
from pathlib import Path

from trajectory_ir.runtime.redact import (
    REDACTED,
    redact_payload,
    redact_projection_context,
    redact_value,
)


def test_redact_payload_shared_cases():
    fixture = Path(__file__).resolve().parents[2] / "testdata" / "redaction_cases.json"
    cases = json.loads(fixture.read_text(encoding="utf-8"))
    assert cases
    for case in cases:
        assert redact_payload("INPUT", case["payload"]) == case["expected"], case["name"]


def test_redact_value_by_key_name():
    assert redact_value("api_key", "secret-value") == REDACTED
    assert redact_value("password", "x") == REDACTED
    assert redact_value("note", "hello") == "hello"


def test_redact_value_by_shape():
    assert redact_value("note", "AKIAABCDEFGHIJKLMNOP") == REDACTED
    assert redact_value("note", "sk-" + "x" * 20) == REDACTED
    assert redact_value("note", "plain text") == "plain text"


def test_redact_nested_dict_and_list():
    out = redact_value(
        "body",
        {"token": "abc", "items": [{"password": "p"}, "ok"]},
    )
    assert out["token"] == REDACTED
    assert out["items"][0]["password"] == REDACTED
    assert out["items"][1] == "ok"


def test_redact_payload_thought():
    assert redact_payload("THOUGHT", {"text": "private"}) == {"redacted": True}


def test_redact_payload_constraint_keeps_structure():
    out = redact_payload("CONSTRAINT", {"rule": "keep", "secret": "nope"})
    assert out["rule"] == "keep"
    assert out["secret"] == REDACTED


def test_redact_projection_context_items():
    ctx = {
        "items": [
            {"id": "1", "kind": "THOUGHT", "payload": {"text": "x"}},
            {"id": "2", "kind": "CONSTRAINT", "payload": {"api_key": "k", "rule": "r"}},
        ],
        "budget": 10,
    }
    out = redact_projection_context(ctx)
    assert out["redacted"] is True
    assert out["budget"] == 10
    by_id = {i["id"]: i for i in out["items"]}
    assert by_id["1"]["payload"] == {"redacted": True}
    assert by_id["2"]["payload"]["api_key"] == REDACTED
    assert by_id["2"]["payload"]["rule"] == "r"


def test_redact_projection_context_free_form():
    out = redact_projection_context({"password": "x", "goal": "ship"})
    assert out["password"] == REDACTED
    assert out["goal"] == "ship"


def test_redact_value_credential_uri():
    assert redact_value("config", "postgres://user:s3cret@host/db") == REDACTED
    assert redact_value("config", "mongodb+srv://admin:password@cluster") == REDACTED
    assert redact_value("config", "redis://default:hunter2@cache.internal:6379") == REDACTED
    assert redact_value("config", "amqp://guest:guest@rabbitmq:5672") == REDACTED
    assert redact_value("config", "redis://:hunter2@cache.internal:6379") == REDACTED


def test_redact_value_credential_uri_no_password():
    assert redact_value("url", "https://example.com/path") == "https://example.com/path"
    assert redact_value("url", "ssh://git@github.com/repo") == "ssh://git@github.com/repo"
    assert redact_value("url", "https://api.example.com") == "https://api.example.com"


def test_redact_value_stripe_key():
    assert redact_value("key", "sk_live_abc123def456ghi789") == REDACTED
    assert redact_value("key", "rk_live_abc123def456ghi789") == REDACTED
    assert redact_value("key", "sk_test_abc123def456ghi789") == REDACTED


def test_redact_value_gcp_api_key():
    assert redact_value("key", "AIzaSyD-" + "a" * 31) == REDACTED


def test_redact_value_connection_key_names():
    assert redact_value("db_url", "postgres://user:s3cret@host/db") == REDACTED
    assert redact_value("database_url", "mysql://root:pass@localhost/app") == REDACTED
    assert redact_value("connection_string", "Server=host;Password=x") == REDACTED
    assert redact_value("dsn", "host=db user=app password=secret") == REDACTED


def test_redact_value_trajir_private_key():
    key = "trajir-private-key:" + "0a" * 64
    assert redact_value("output", key) == REDACTED
    assert redact_value("output", "trajir-private-key:" + "0A" * 64) == REDACTED
    assert redact_value("output", f"cat rel.key => {key}\n") == REDACTED
    assert redact_payload("TOOL_RESULT", {"output": key})["output"] == REDACTED
    assert redact_value("output", "trajir-private-key:<hex>") == "trajir-private-key:<hex>"
    assert redact_value("output", "0a" * 32) == "0a" * 32


def test_redact_value_partial_trajir_private_key():
    # The first 64 hex digits are the seed, which is enough to rebuild the key.
    prefix = "trajir-private-key:"
    assert redact_value("output", prefix + "0a" * 32) == REDACTED
    assert redact_value("output", prefix + "0a" * 50 + "0") == REDACTED
    assert redact_value("output", prefix + "0a" * 40 + "\n" + "0a" * 24) == REDACTED
    assert redact_value("output", prefix + "0a" * 8) == REDACTED
