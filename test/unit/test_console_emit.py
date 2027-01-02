"""Console emit envelope and non-blocking failure."""

import http.client
import json
import socket
import time
import urllib.error
from pathlib import Path
from threading import Event, Thread
from unittest.mock import MagicMock

import pytest

from trajectory_ir.client.python.trajectory_client import (
    exec_tool,
    open_trajectory,
    project,
    seal_decision,
)
from trajectory_ir.console_emit import (
    FileSink,
    HTTPSink,
    _staged_tir_name,
    emit,
    note_audit,
    note_node,
    note_package,
    note_seal,
    stage_package,
)
from trajectory_ir.effects import EffectClass
from trajectory_ir.package import export_tir
from trajectory_ir.runtime.log import NodeLog
from trajectory_ir.runtime.nodes import Node
from trajectory_ir.runtime.tool import Tool

KINDS = (
    "node.appended",
    "seal.created",
    "context.projected",
    "export.completed",
    "import.completed",
    "audit.completed",
)


class _Capture:
    def __init__(self):
        self.events = []

    def emit(self, event):
        self.events.append(event)


class _Boom:
    def emit(self, event):
        raise RuntimeError("disk full")


def test_kinds_and_required_fields():
    sink = _Capture()
    node = Node(
        kind="DECISION",
        trajectory_id="t-emit",
        tenant_id="demo",
        step_n=1,
        seq=1,
        payload={"plan": {"tool_calls": [{"name": "echo", "args": {}}]}},
    )
    note_seal(
        sink,
        trajectory_id="t-emit",
        tenant_id="demo",
        node=node,
        step_n=1,
        plan={"tool_calls": [{"name": "echo", "args": {}}]},
    )
    seal = sink.events[0]
    assert seal["kind"] == "seal.created"
    assert seal["kind"] in KINDS
    assert seal["schema_version"] == "console-events-v1"
    for key in ("node_id", "step_n", "content_hash"):
        assert key in seal["payload"]
    assert seal["payload"]["tool_names"] == ["echo"]

    note_package(
        sink,
        kind="export.completed",
        trajectory_id="t-emit",
        tenant_id="demo",
        path="out.tir",
        mode="thin",
        redacted=True,
        nbytes=12,
        member_count=5,
        node_count=1,
        ok=True,
    )
    exported = sink.events[1]
    assert exported["kind"] == "export.completed"
    for key in ("path", "mode", "redacted", "bytes", "member_count", "node_count", "ok"):
        assert key in exported["payload"]

    note_package(
        sink,
        kind="import.completed",
        trajectory_id="t-emit",
        tenant_id="demo",
        path="out.tir",
        mode="thin",
        redacted=True,
        nbytes=12,
        member_count=5,
        node_count=1,
        ok=False,
        error="HashMismatch",
    )
    imported = sink.events[2]
    assert imported["kind"] == "import.completed"
    assert imported["payload"]["verify_ok"] is False
    assert imported["payload"]["error"] == "HashMismatch"
    assert "ok" not in imported["payload"]


def test_note_node_tool_call_fields():
    sink = _Capture()
    node = Node(
        kind="TOOL_CALL",
        trajectory_id="t-emit",
        tenant_id="demo",
        step_n=1,
        seq=2,
        payload={
            "tool": "echo",
            "args": {"msg": "hi"},
            "idempotency_key": "ik-1",
        },
    )
    note_node(
        sink,
        trajectory_id="t-emit",
        tenant_id="demo",
        node=node,
        effect_class="PURE",
    )
    ev = sink.events[0]
    assert ev["kind"] == "node.appended"
    assert ev["payload"]["tool"] == "echo"
    assert ev["payload"]["idempotency_key"] == "ik-1"
    assert ev["payload"]["effect_class"] == "PURE"


def test_note_audit():
    sink = _Capture()
    note_audit(
        sink,
        trajectory_id="t-emit",
        tenant_id="demo",
        path="out.tir",
        ok=False,
        findings=[{"code": "SEAL_BEFORE_EXECUTE", "message": "gap"}],
    )
    ev = sink.events[0]
    assert ev["kind"] == "audit.completed"
    assert ev["kind"] in KINDS
    assert ev["payload"]["ok"] is False
    assert ev["payload"]["path"] == "out.tir"
    assert ev["payload"]["findings"][0]["code"] == "SEAL_BEFORE_EXECUTE"


_ZIP = bytes.fromhex("504b0304")


def test_stage_package_rejects_non_tir(tmp_path: Path):
    secret = tmp_path / "id_rsa"
    secret.write_bytes(_ZIP + b"secret")
    with pytest.raises(ValueError):
        stage_package(str(tmp_path), "t1", str(secret), "evt1")
    fake = tmp_path / "fake.tir"
    fake.write_bytes(b"not a zip")
    with pytest.raises(ValueError):
        stage_package(str(tmp_path), "t1", str(fake), "evt1")
    assert not (tmp_path / "packages").exists()


def test_file_sink_stages_tir(tmp_path: Path):
    src = tmp_path / "out.tir"
    src.write_bytes(_ZIP + b"tir-bytes")
    sink = FileSink(str(tmp_path))
    emit(
        sink,
        {
            "kind": "export.completed",
            "trajectory_id": "pack",
            "payload": {
                "path": str(src),
                "mode": "thin",
                "redacted": True,
                "bytes": 9,
                "member_count": 5,
                "node_count": 1,
                "ok": True,
            },
        },
    )
    copied = tmp_path / "packages" / "pack" / "out.tir"
    assert copied.read_bytes() == _ZIP + b"tir-bytes"
    raw = (tmp_path / "trajectories" / "pack.ndjson").read_text(encoding="utf-8")
    event = json.loads(raw)
    assert event["payload"]["console_path"] == "packages/pack/out.tir"


def test_file_sink_line(tmp_path: Path):
    sink = FileSink(str(tmp_path))
    emit(
        sink,
        {
            "kind": "node.appended",
            "trajectory_id": "file-t",
            "payload": {"node_id": "n", "kind": "COMMIT_STEP"},
        },
    )
    raw = (tmp_path / "trajectories" / "file-t.ndjson").read_text(encoding="utf-8")
    event = json.loads(raw)
    assert event["kind"] == "node.appended"
    assert event["schema_version"] == "console-events-v1"
    assert event["payload"]["node_id"] == "n"


def test_project_emits_context_projected(tmp_path: Path):
    sink = _Capture()
    traj = open_trajectory(
        "demo",
        "t-proj",
        db_path=str(tmp_path / "n.sqlite"),
        console_sink=sink,
    )
    try:
        project(traj, 1, {"goal": "x"})
    finally:
        traj.close()
    kinds = [event["kind"] for event in sink.events]
    assert "node.appended" in kinds
    assert "context.projected" in kinds


def test_sink_failure_does_not_fail_seal(tmp_path: Path):
    traj = open_trajectory(
        "demo",
        "t-sink",
        db_path=str(tmp_path / "n.sqlite"),
        console_sink=_Boom(),
    )
    try:
        seal_decision(traj, 1, {"tool_calls": [{"name": "echo", "args": {}}]})
    finally:
        traj.close()


def test_export_observer_failure(tmp_path: Path):
    log = NodeLog(str(tmp_path / "n.sqlite"))
    try:
        log.append("PROJECT_CONTEXT", 1, {"goal": "x"}, "t1", "demo", 0)

        def boom(_info):
            raise RuntimeError("nope")

        path = export_tir(log, "t1", tmp_path / "out.tir", mode="thin", on_exported=boom)
        assert Path(path).is_file()
    finally:
        log.close()


def test_exec_tool_emits_tool_call_console_fields(tmp_path: Path):
    sink = _Capture()
    traj = open_trajectory(
        "demo",
        "t-tool-emit",
        db_path=str(tmp_path / "n.sqlite"),
        console_sink=sink,
    )
    try:
        seal_decision(traj, 1, {"tool_calls": [{"name": "echo", "args": {"msg": "hi"}}]})
        exec_tool(
            traj,
            1,
            {"args": {"msg": "hi"}},
            Tool(name="echo", fn=lambda msg: msg, effect_class=EffectClass.PURE),
            seq=2,
        )
    finally:
        traj.close()

    tool_events = [
        e
        for e in sink.events
        if e["kind"] == "node.appended" and e["payload"].get("kind") == "TOOL_CALL"
    ]
    assert len(tool_events) == 1
    payload = tool_events[0]["payload"]
    assert payload["tool"] == "echo"
    assert payload["effect_class"] == "PURE"
    assert payload.get("idempotency_key")
    assert payload["seq"] == 2
    assert payload["step_n"] == 1


@pytest.mark.parametrize(
    "error",
    [
        TimeoutError("no response"),
        urllib.error.URLError("offline"),
        http.client.BadStatusLine("bad"),
    ],
)
def test_http_sink_cooldown(monkeypatch, caplog, error):
    now = 100.0
    monkeypatch.setattr("trajectory_ir.console_emit.monotonic", lambda: now, raising=False)
    response = MagicMock()
    response.__enter__.return_value.status = 201
    send = MagicMock(side_effect=[error, error, response, response])
    monkeypatch.setattr("trajectory_ir.console_emit.urllib.request.urlopen", send)
    sink = HTTPSink("http://console.invalid", "token")

    for _ in range(10):
        emit(sink, {"kind": "node.appended", "payload": {"marker": "event-body-secret"}})
    assert send.call_count == 1
    now += 29.9
    emit(sink, {"kind": "node.appended"})
    assert send.call_count == 1

    # One failed probe starts a fresh cooldown without logging another outage.
    now = 130.0
    emit(sink, {"kind": "node.appended"})
    emit(sink, {"kind": "node.appended"})
    assert send.call_count == 2
    paused_records = [rec for rec in caplog.records if "paused" in rec.message]
    assert len(paused_records) == 1
    assert str(error) in paused_records[0].message
    assert paused_records[0].exc_info is None
    assert "token" not in caplog.text
    assert "event-body-secret" not in caplog.text

    now = 160.0
    emit(sink, {"kind": "node.appended"})
    emit(sink, {"kind": "node.appended"})
    assert send.call_count == 4
    assert sum("resumed" in rec.message for rec in caplog.records) == 1
    req = send.call_args.args[0]
    assert req.full_url == "http://console.invalid/v1/events"
    assert req.get_header("Authorization") == "Bearer token"
    assert send.call_args.kwargs["timeout"] == 2


def test_http_error_does_not_pause(monkeypatch):
    response = MagicMock()
    response.__enter__.return_value.status = 201
    bad_request = urllib.error.HTTPError("http://console.invalid", 400, "bad request", None, None)
    send = MagicMock(side_effect=[bad_request, response])
    monkeypatch.setattr("trajectory_ir.console_emit.urllib.request.urlopen", send)
    sink = HTTPSink("http://console.invalid")

    with pytest.raises(RuntimeError, match="status 400"):
        sink.emit({})
    sink.emit({})
    assert send.call_count == 2


def test_http_sink_cooldown_is_per_instance(monkeypatch):
    response = MagicMock()
    response.__enter__.return_value.status = 201
    send = MagicMock(side_effect=[TimeoutError("offline"), response])
    monkeypatch.setattr("trajectory_ir.console_emit.urllib.request.urlopen", send)
    offline = HTTPSink("http://offline.invalid")
    healthy = HTTPSink("http://healthy.invalid")

    emit(offline, {})
    emit(offline, {})
    emit(healthy, {})
    assert send.call_count == 2
    assert send.call_args.args[0].full_url == "http://healthy.invalid/v1/events"


def test_http_error_during_probe_resumes_sending(monkeypatch):
    now = 100.0
    monkeypatch.setattr("trajectory_ir.console_emit.monotonic", lambda: now)
    response = MagicMock()
    response.__enter__.return_value.status = 201
    bad_request = urllib.error.HTTPError("http://console.invalid", 400, "bad request", None, None)
    send = MagicMock(side_effect=[TimeoutError("offline"), bad_request, response])
    monkeypatch.setattr("trajectory_ir.console_emit.urllib.request.urlopen", send)
    sink = HTTPSink("http://console.invalid")
    emit(sink, {})
    now += 30
    with pytest.raises(RuntimeError, match="status 400"):
        sink.emit({})
    sink.emit({})
    assert send.call_count == 3


def test_http_sink_only_one_recovery_probe(monkeypatch):
    now = 100.0
    monkeypatch.setattr("trajectory_ir.console_emit.monotonic", lambda: now)
    started = Event()
    release = Event()
    response = MagicMock()
    response.__enter__.return_value.status = 201

    def probe(*args, **kwargs):
        started.set()
        assert release.wait(5)
        return response

    def transport(*args, **kwargs):
        if send.call_count == 1:
            raise TimeoutError("offline")
        if send.call_count == 2:
            return probe(*args, **kwargs)
        return response

    send = MagicMock(side_effect=transport)
    monkeypatch.setattr("trajectory_ir.console_emit.urllib.request.urlopen", send)
    sink = HTTPSink("http://console.invalid")
    emit(sink, {})
    now += 30
    first = Thread(target=emit, args=(sink, {}))
    second = Thread(target=emit, args=(sink, {}))
    first.start()
    try:
        assert started.wait(2)
        second.start()
        second.join(2)
        assert not second.is_alive()
        assert send.call_count == 2
    finally:
        release.set()
        first.join(5)
        if second.ident is not None:
            second.join(5)
    emit(sink, {})
    assert send.call_count == 3


def test_http_sink_bad_url_logs_cause_once(caplog):
    sink = HTTPSink("localhost:8787")
    emit(sink, {})
    emit(sink, {})
    paused = [rec for rec in caplog.records if "paused" in rec.message]
    assert len(paused) == 1
    assert "unknown url type: localhost" in paused[0].message


def _sized_body(nbytes: int) -> dict[str, str]:
    overhead = len(json.dumps({"x": ""}, sort_keys=True).encode("utf-8"))
    return {"x": "a" * (nbytes - overhead)}


def test_http_sink_rejects_oversized_body(monkeypatch):
    limit = 1 << 20
    response = MagicMock()
    response.__enter__.return_value.status = 201
    send = MagicMock(return_value=response)
    monkeypatch.setattr("trajectory_ir.console_emit.urllib.request.urlopen", send)
    sink = HTTPSink("http://console.invalid")

    with pytest.raises(ValueError, match=str(limit)):
        sink.emit(_sized_body(limit + 1))
    emit(sink, _sized_body(limit + 1))
    assert send.call_count == 0

    sink.emit(_sized_body(limit))
    assert send.call_count == 1
    assert len(send.call_args.args[0].data) == limit

    sink.emit({})
    assert send.call_count == 2


def test_http_sink_oversized_probe_does_not_block_recovery(monkeypatch, caplog):
    now = 100.0
    monkeypatch.setattr("trajectory_ir.console_emit.monotonic", lambda: now)
    response = MagicMock()
    response.__enter__.return_value.status = 201
    send = MagicMock(side_effect=[TimeoutError("offline"), response])
    monkeypatch.setattr("trajectory_ir.console_emit.urllib.request.urlopen", send)
    sink = HTTPSink("http://console.invalid")

    emit(sink, {})
    now += 30.0
    with pytest.raises(ValueError):
        sink.emit(_sized_body((1 << 20) + 1))
    assert send.call_count == 1
    assert "resumed" not in caplog.text

    sink.emit({})
    assert send.call_count == 2
    assert sum("resumed" in rec.message for rec in caplog.records) == 1


def test_http_sink_unresponsive_server_fast():
    with socket.socket() as server:
        server.bind(("127.0.0.1", 0))
        server.listen(20)
        sink = HTTPSink(f"http://127.0.0.1:{server.getsockname()[1]}")
        start = time.perf_counter()
        for _ in range(10):
            emit(sink, {"kind": "node.appended"})
        elapsed = time.perf_counter() - start
    assert elapsed < 6.0


def test_stage_package_sanitizes_names(tmp_path: Path):
    names = json.loads(
        (Path(__file__).parents[2] / "testdata/staged_package_names.json").read_text(
            encoding="utf-8"
        )
    )
    seen = set()
    for name in names:
        src = tmp_path / name
        data = b"PK\x03\x04" + name.encode()
        src.write_bytes(data)
        rel = stage_package(str(tmp_path), "t1", str(src))
        assert rel == f"packages/t1/{names[name]}"
        assert rel not in seen
        seen.add(rel)
        assert (tmp_path / rel).read_bytes() == data
        assert stage_package(str(tmp_path), "t1", str(src)) == rel
        assert src.read_bytes() == data
        assert all(c.isascii() and (c.isalnum() or c in "._-") for c in Path(rel).name)


@pytest.mark.parametrize(
    "name", ["../x.tir", "a/b.tir", "a\\b.tir", "a..b.tir", "x.zip", "a" * 177 + ".tir"]
)
def test_staged_name_rejects_unsafe_names(name):
    with pytest.raises(ValueError):
        _staged_tir_name(name)


def test_staged_name_length_limit():
    name = "a" * 175 + " " + ".tir"
    assert len(_staged_tir_name(name)) == 180
