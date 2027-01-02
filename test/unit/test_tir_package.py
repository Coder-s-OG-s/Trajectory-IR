"""R05-style tests for .tir export / import."""

from __future__ import annotations

import json
import lzma
import zipfile
import zlib
from pathlib import Path

import pytest

from trajectory_ir.package import (
    ArtifactRef,
    TirError,
    TirSignatureError,
    TirVerificationError,
    export_tir,
    import_tir,
    load_tir,
    load_tir_unverified,
    verify_package,
)
from trajectory_ir.runtime.log import NodeLog, SlotConflictError
from trajectory_ir.runtime.nodes import payload_hash


@pytest.fixture
def sample_log(tmp_path: Path) -> NodeLog:
    log = NodeLog(str(tmp_path / "src.sqlite"))
    log.append(
        "PROJECT_CONTEXT",
        1,
        {"goal": "demo"},
        trajectory_id="t-export",
        tenant_id="demo",
        seq=0,
    )
    log.append(
        "DECISION",
        1,
        {"plan": {"tool_calls": [{"name": "echo", "args": {"msg": "hi"}}]}},
        trajectory_id="t-export",
        tenant_id="demo",
        seq=1,
    )
    log.append(
        "TOOL_CALL",
        1,
        {"tool": "echo", "args": {"msg": "hi"}},
        trajectory_id="t-export",
        tenant_id="demo",
        seq=2,
    )
    log.append(
        "TOOL_RESULT",
        1,
        {"result": "hi"},
        trajectory_id="t-export",
        tenant_id="demo",
        seq=3,
    )
    log.append(
        "COMMIT_STEP",
        1,
        {},
        trajectory_id="t-export",
        tenant_id="demo",
        seq=4,
    )
    yield log
    log.close()


def _replace_member(sample_log: NodeLog, tmp_path: Path, member: str, data: bytes) -> Path:
    good = export_tir(sample_log, "t-export", tmp_path / "good.tir")
    bad = tmp_path / "bad.tir"
    with zipfile.ZipFile(good) as src, zipfile.ZipFile(bad, "w") as dst:
        for name in src.namelist():
            dst.writestr(name, data if name == member else src.read(name))
    return bad


def test_load_tir_invalid_archive(tmp_path: Path) -> None:
    path = tmp_path / "broken.tir"
    path.write_bytes(b"not a zip")
    with pytest.raises(TirError, match=r"broken\.tir") as error:
        load_tir(path)
    assert isinstance(error.value.__cause__, zipfile.BadZipFile)


@pytest.mark.parametrize(
    ("offset", "replacement", "cause"),
    [
        (8, 1, RuntimeError),  # encrypted member
        (10, 255, NotImplementedError),  # unsupported compression
        (6, 255, NotImplementedError),  # unsupported ZIP version
        (46, 255, UnicodeDecodeError),  # invalid UTF-8 filename
    ],
)
def test_load_tir_bad_zip_header(
    sample_log: NodeLog, tmp_path: Path, offset: int, replacement: int, cause: type[Exception]
) -> None:
    path = export_tir(sample_log, "t-export", tmp_path / "header.tir")
    data = bytearray(path.read_bytes())
    header = data.index(b"PK\x01\x02")  # first central directory entry
    if cause is UnicodeDecodeError:
        data[header + 9] |= 0x08  # UTF-8 filename flag
    data[header + offset] = replacement
    path.write_bytes(data)
    with pytest.raises(TirError) as error:
        load_tir(path)
    assert isinstance(error.value.__cause__, cause)


_COMPRESSION_CASES = [
    (zipfile.ZIP_DEFLATED, zlib.error),
    (zipfile.ZIP_BZIP2, OSError),
    (zipfile.ZIP_LZMA, lzma.LZMAError),
]


def _damage_compressed_member(path: Path, name: str) -> None:
    with zipfile.ZipFile(path) as archive:
        member = archive.getinfo(name)
    with path.open("r+b") as stream:
        # Skip the local header, filename and extra fields.
        stream.seek(member.header_offset + 26)
        name_len = int.from_bytes(stream.read(2), "little")
        extra_len = int.from_bytes(stream.read(2), "little")
        stream.seek(name_len + extra_len, 1)
        if member.compress_type == zipfile.ZIP_LZMA:
            stream.seek(4, 1)  # Skip ZIP's LZMA version and properties length.
            stream.write(b"\xff")  # Invalid LZMA properties.
        else:
            stream.write(b"\x07")  # Reserved DEFLATE block type or invalid BZIP2 magic.


@pytest.mark.parametrize(("compression", "cause"), _COMPRESSION_CASES)
def test_load_tir_corrupt_compressed_member(
    sample_log: NodeLog, tmp_path: Path, compression: int, cause: type[Exception]
) -> None:
    good = export_tir(sample_log, "t-export", tmp_path / "good.tir")
    path = tmp_path / "compressed.tir"
    with zipfile.ZipFile(good) as src, zipfile.ZipFile(path, "w", compression=compression) as dst:
        for name in src.namelist():
            dst.writestr(name, src.read(name))
    _damage_compressed_member(path, "manifest.json")
    with pytest.raises(TirVerificationError, match=r"manifest\.json") as error:
        load_tir(path)
    assert isinstance(error.value.__cause__, cause)


@pytest.mark.parametrize(("compression", "cause"), _COMPRESSION_CASES)
def test_corrupt_signature_member(
    sample_log: NodeLog, tmp_path: Path, compression: int, cause: type[Exception]
) -> None:
    path = export_tir(sample_log, "t-export", tmp_path / "signed.tir")
    with zipfile.ZipFile(path, "a", compression=compression) as archive:
        archive.writestr("SIGNATURE", b"{}")
    _damage_compressed_member(path, "SIGNATURE")
    with pytest.raises(TirSignatureError, match="SIGNATURE") as error:
        verify_package(path)
    assert isinstance(error.value.__cause__, cause)
    with pytest.raises(TirVerificationError, match="SIGNATURE"):
        load_tir(path)


def test_load_tir_missing_path(tmp_path: Path) -> None:
    with pytest.raises(FileNotFoundError):
        load_tir(tmp_path / "missing.tir")


@pytest.mark.parametrize(
    ("member", "data", "context"),
    [
        ("nodes.ndjson", b"{bad\n", "line 1"),
        ("nodes.ndjson", b"5\n", "line 1"),
        ("nodes.ndjson", b'{"id":"x"}\n', "line 1.*payload"),
        ("nodes.ndjson", b"\n\n{bad\n", "line 3"),
        ("nodes.ndjson", b"\n\xff\n", "line 2"),
        ("nodes.ndjson", b'{"payload":{}}\n', "line 1.*id"),
        ("nodes.ndjson", b'{"payload":{},"id":"x"}\n', "line 1.*tenant_id"),
        ("manifest.json", b"\xff\xfe", "UTF-8"),
        pytest.param("manifest.json", b"[" * 2000, "JSON", id="deep-incomplete-json"),
        ("seals.json", b"[5]", "object"),
        ("seals.json", b"[{}]", "node_id"),
        ("seals.json", b'[{"node_id":[],"content_hash":"x"}]', "node_id"),
        ("seals.json", b'[{"node_id":"x"}]', "content_hash"),
        ("seals.json", b"null", "array"),
        ("COMPAT.json", b"{", "JSON"),
        ("artifacts-manifest.json", b"{", "JSON"),
        ("artifacts-manifest.json", b"[{}]", "content_hash"),
    ],
)
def test_load_tir_malformed_member(
    sample_log: NodeLog, tmp_path: Path, member: str, data: bytes, context: str
) -> None:
    bad = _replace_member(sample_log, tmp_path, member, data)
    with pytest.raises(TirVerificationError, match=context) as error:
        load_tir(bad)
    assert member in str(error.value)


def test_load_tir_overflowing_seq(sample_log: NodeLog, tmp_path: Path) -> None:
    # A valid JSON number can decode to infinity and overflow int(seq).
    data = (
        b'{"id":"x","kind":"INPUT","tenant_id":"demo","trajectory_id":"t-export",'
        b'"payload":{},"seq":1e999}\n'
    )
    bad = _replace_member(sample_log, tmp_path, "nodes.ndjson", data)
    with pytest.raises(TirVerificationError, match=r"nodes\.ndjson line 1") as error:
        load_tir(bad)
    cause: BaseException = error.value
    while cause.__cause__ is not None:
        cause = cause.__cause__
    assert isinstance(cause, OverflowError)


def test_unverified_load_allows_incomplete_node(
    sample_log: NodeLog, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    bad = _replace_member(sample_log, tmp_path, "nodes.ndjson", b'{"id":"x"}\n')
    monkeypatch.setenv("TRAJIR_ALLOW_UNVERIFIED", "1")
    with pytest.warns(UserWarning):
        assert load_tir_unverified(bad).nodes == [{"id": "x"}]


def test_export_import_round_trip_thin(sample_log: NodeLog, tmp_path: Path) -> None:
    out = tmp_path / "run.tir"
    export_tir(sample_log, "t-export", out, mode="thin")
    assert out.is_file()
    with zipfile.ZipFile(out) as zf:
        info = zf.getinfo("nodes.ndjson")
        assert info.extract_version >= zipfile.ZIP64_VERSION
        assert zf.read("nodes.ndjson")

    dest = NodeLog(str(tmp_path / "dest.sqlite"))
    try:
        pkg = import_tir(out, dest)
        assert pkg.manifest["mode"] == "thin"
        assert pkg.manifest["trajectory_id"] == "t-export"
        assert len(pkg.nodes) == 5
        assert dest.count(pkg.nodes[0]["id"]) == 1
        # Round-trip preserves hashes
        for n in pkg.nodes:
            assert payload_hash(n["payload"]) == payload_hash(
                sample_log.list_nodes("t-export", tenant_id="demo")[
                    next(
                        i
                        for i, x in enumerate(sample_log.list_nodes("t-export", tenant_id="demo"))
                        if x["id"] == n["id"]
                    )
                ]["payload"]
            )
        reloaded = dest.list_nodes("t-export", tenant_id="demo")
        assert len(reloaded) == 5
        assert [n["id"] for n in reloaded] == [
            n["id"] for n in sample_log.list_nodes("t-export", tenant_id="demo")
        ]
    finally:
        dest.close()


def test_export_import_round_trip_fat(sample_log: NodeLog, tmp_path: Path) -> None:
    blob = b"print('hello')\n"
    h = __import__("hashlib").sha256(blob).hexdigest()
    out = tmp_path / "fat.tir"
    export_tir(
        sample_log,
        "t-export",
        out,
        mode="fat",
        artifacts=[ArtifactRef(logical_path="src/main.py", content_hash=h)],
        artifact_bytes={h: blob},
    )
    pkg = load_tir(out)
    assert pkg.manifest["mode"] == "fat"
    assert h in pkg.artifact_bytes
    assert pkg.artifact_bytes[h] == blob


def test_import_detects_tampered_node(sample_log: NodeLog, tmp_path: Path) -> None:
    out = tmp_path / "good.tir"
    export_tir(sample_log, "t-export", out, mode="thin")

    bad = tmp_path / "bad.tir"
    with zipfile.ZipFile(out, "r") as zin, zipfile.ZipFile(bad, "w") as zout:
        for item in zin.infolist():
            data = zin.read(item.filename)
            if item.filename == "nodes.ndjson":
                lines = data.decode().splitlines()
                rec = json.loads(lines[1])
                rec["payload"] = {"plan": {"tool_calls": [{"name": "evil"}]}}
                # leave id as original so verification must fail
                lines[1] = json.dumps(rec, sort_keys=True)
                data = ("\n".join(lines) + "\n").encode()
            zout.writestr(item, data)

    with pytest.raises(TirVerificationError):
        load_tir(bad)


@pytest.mark.parametrize("dup", ["nodes.ndjson", "manifest.json"])
def test_unsigned_load_rejects_duplicate_member(
    sample_log: NodeLog, tmp_path: Path, dup: str, monkeypatch: pytest.MonkeyPatch
) -> None:
    out = tmp_path / "good.tir"
    export_tir(sample_log, "t-export", out, mode="thin")

    bad = tmp_path / "dup.tir"
    with zipfile.ZipFile(out, "r") as zin, zipfile.ZipFile(bad, "w") as zout:
        for item in zin.infolist():
            zout.writestr(item, zin.read(item.filename))
        with pytest.warns(UserWarning, match="Duplicate name"):
            zout.writestr(dup, zin.read(dup))

    with pytest.raises(TirError, match="duplicate zip member"):
        load_tir(bad)
    monkeypatch.setenv("TRAJIR_ALLOW_UNVERIFIED", "1")
    with (
        pytest.warns(UserWarning, match="skips integrity"),
        pytest.raises(TirError, match="duplicate zip member"),
    ):
        load_tir_unverified(bad)


def test_idempotent_reimport(sample_log: NodeLog, tmp_path: Path) -> None:
    out = tmp_path / "run.tir"
    export_tir(sample_log, "t-export", out, mode="thin")
    dest = NodeLog(str(tmp_path / "dest.sqlite"))
    try:
        import_tir(out, dest)
        import_tir(out, dest)
        assert len(dest.list_nodes("t-export", tenant_id="demo")) == 5
    finally:
        dest.close()


def test_import_conflict_leaves_no_partial_trajectory(sample_log: NodeLog, tmp_path: Path) -> None:
    out = tmp_path / "run.tir"
    export_tir(sample_log, "t-export", out, mode="thin")
    dest = NodeLog(str(tmp_path / "dest.sqlite"))
    try:
        dest.append(
            "DECISION",
            1,
            {"plan": "other"},
            trajectory_id="t-export",
            tenant_id="demo",
            seq=1,
        )
        dest.append(
            "THOUGHT",
            1,
            {"text": "keep"},
            trajectory_id="t-export",
            tenant_id="demo",
            seq=9,
        )
        with pytest.raises(SlotConflictError):
            import_tir(out, dest)
        kinds = [n["kind"] for n in dest.list_nodes("t-export", tenant_id="demo")]
        assert kinds == ["DECISION", "THOUGHT"]
    finally:
        dest.close()


def test_thin_rejects_embedded_bytes(sample_log: NodeLog, tmp_path: Path) -> None:
    out = tmp_path / "weird.tir"
    export_tir(sample_log, "t-export", out, mode="thin")
    # Manually inject an artifact path into a thin package
    bad = tmp_path / "thin_with_bytes.tir"
    with zipfile.ZipFile(out, "r") as zin, zipfile.ZipFile(bad, "w") as zout:
        for item in zin.infolist():
            zout.writestr(item, zin.read(item.filename))
        h = "ab" + "0" * 62
        zout.writestr(f"artifacts/cas/ab/{h}", b"nope")
    # content hash of b"nope" won't match filename either — either error is fine
    with pytest.raises(TirVerificationError):
        load_tir(bad)


def test_load_tir_rejects_verify_false(sample_log: NodeLog, tmp_path: Path) -> None:
    out = tmp_path / "run.tir"
    export_tir(sample_log, "t-export", out, mode="thin")
    with pytest.raises(TirError, match=r"load_tir_unverified.*TRAJIR_ALLOW_UNVERIFIED"):
        load_tir(out, verify=False)


def test_import_tir_rejects_verify_false(sample_log: NodeLog, tmp_path: Path) -> None:
    out = tmp_path / "run.tir"
    export_tir(sample_log, "t-export", out, mode="thin")
    dest = NodeLog(str(tmp_path / "dest.sqlite"))
    try:
        with pytest.raises(TirError, match="import_tir refuses"):
            import_tir(out, dest, verify=False)
    finally:
        dest.close()


def test_rejects_path_traversal_member(sample_log: NodeLog, tmp_path: Path) -> None:
    out = tmp_path / "good.tir"
    export_tir(sample_log, "t-export", out, mode="thin")
    bad = tmp_path / "traversal.tir"
    with zipfile.ZipFile(out, "r") as zin, zipfile.ZipFile(bad, "w") as zout:
        for item in zin.infolist():
            zout.writestr(item, zin.read(item.filename))
        zout.writestr("../evil.txt", b"x")
    with pytest.raises(TirVerificationError, match="unsafe"):
        load_tir(bad)


def test_redacted_export_strips_secrets(sample_log: NodeLog, tmp_path: Path) -> None:
    sample_log.append(
        "TOOL_CALL",
        2,
        {"tool": "login", "args": {"api_key": "super-secret", "user": "a"}},
        trajectory_id="t-export",
        tenant_id="demo",
        seq=10,
    )
    out = tmp_path / "redacted.tir"
    export_tir(sample_log, "t-export", out, mode="thin", redacted=True)
    pkg = load_tir(out)
    assert pkg.manifest.get("redacted") is True
    tool_calls = [n for n in pkg.nodes if n["kind"] == "TOOL_CALL" and n["seq"] == 10]
    assert len(tool_calls) == 1
    assert tool_calls[0]["payload"]["args"]["api_key"] == "[REDACTED]"
    assert tool_calls[0]["payload"]["args"]["user"] == "a"


def test_redacted_export_strips_missed_key_patterns(sample_log: NodeLog, tmp_path: Path) -> None:
    sample_log.append(
        "TOOL_CALL",
        2,
        {
            "tool": "login",
            "args": {
                "pass_phrase": "correct horse battery staple",
                "client_aws_access_key": "irrelevant-by-key",
                "user": "a",
            },
        },
        trajectory_id="t-export",
        tenant_id="demo",
        seq=11,
    )
    out = tmp_path / "redacted-keys.tir"
    export_tir(sample_log, "t-export", out, mode="thin", redacted=True)
    pkg = load_tir(out)
    tool_calls = [n for n in pkg.nodes if n["kind"] == "TOOL_CALL" and n["seq"] == 11]
    assert tool_calls[0]["payload"]["args"]["pass_phrase"] == "[REDACTED]"
    assert tool_calls[0]["payload"]["args"]["client_aws_access_key"] == "[REDACTED]"
    assert tool_calls[0]["payload"]["args"]["user"] == "a"


def test_redacted_export_strips_secret_shaped_values(sample_log: NodeLog, tmp_path: Path) -> None:
    sample_log.append(
        "TOOL_CALL",
        2,
        {
            "tool": "note",
            "args": {
                "note": "found it: AKIAABCDEFGHIJKLMNOP",
                "header": "Authorization: Bearer abcdefghijklmnopqrstuvwxyz",
                "message": "just a normal string",
            },
        },
        trajectory_id="t-export",
        tenant_id="demo",
        seq=12,
    )
    out = tmp_path / "redacted-values.tir"
    export_tir(sample_log, "t-export", out, mode="thin", redacted=True)
    pkg = load_tir(out)
    tool_calls = [n for n in pkg.nodes if n["kind"] == "TOOL_CALL" and n["seq"] == 12]
    args = tool_calls[0]["payload"]["args"]
    # Neither "note" nor "header" match _SECRET_KEY_RE; both are caught by
    # the value-shape pass (AWS access key id, bearer token).
    assert args["note"] == "[REDACTED]"
    assert args["header"] == "[REDACTED]"
    assert args["message"] == "just a normal string"


def test_redacted_export_strips_nested_thoughts_in_project_context(
    sample_log: NodeLog, tmp_path: Path
) -> None:
    sample_log.append(
        "PROJECT_CONTEXT",
        1,
        {
            "items": [
                {"id": "t1", "kind": "THOUGHT", "payload": {"text": "classified reasoning"}},
                {
                    "id": "c1",
                    "kind": "CONSTRAINT",
                    "payload": {"rule": "must-not-leak", "token": "secret-123"},
                },
            ],
            "budget": 500,
        },
        trajectory_id="t-export",
        tenant_id="demo",
        seq=20,
    )
    out = tmp_path / "redacted-nested.tir"
    export_tir(sample_log, "t-export", out, mode="thin", redacted=True)
    pkg = load_tir(out)
    pc_nodes = [n for n in pkg.nodes if n["kind"] == "PROJECT_CONTEXT" and n["seq"] == 20]
    assert len(pc_nodes) == 1
    items = {it["id"]: it for it in pc_nodes[0]["payload"]["items"]}
    assert items["t1"]["payload"] == {"redacted": True}
    assert items["c1"]["payload"]["token"] == "[REDACTED]"
    assert "classified reasoning" not in str(pc_nodes[0]["payload"])


def test_export_tenant_scope(sample_log: NodeLog, tmp_path: Path) -> None:
    other = NodeLog(str(tmp_path / "mixed.sqlite"))
    try:
        other.append("DECISION", 1, {"plan": "a"}, "shared", "tenant-a", 1)
        other.append("DECISION", 1, {"plan": "b"}, "shared", "tenant-b", 1)
        out = tmp_path / "scoped.tir"
        export_tir(other, "shared", out, mode="thin", tenant_id="tenant-a")
        pkg = load_tir(out)
        assert len(pkg.nodes) == 1
        assert pkg.nodes[0]["tenant_id"] == "tenant-a"
    finally:
        other.close()


def test_import_rejects_mixed_tenants(tmp_path: Path) -> None:
    acme_log = NodeLog(str(tmp_path / "acme.sqlite"))
    beta_log = NodeLog(str(tmp_path / "beta.sqlite"))
    try:
        acme_log.append("PROJECT_CONTEXT", 1, {"goal": "a"}, "t-mix", "acme", 0)
        beta_log.append("PROJECT_CONTEXT", 1, {"goal": "b"}, "t-mix", "beta", 1)
        acme_path = tmp_path / "acme.tir"
        beta_path = tmp_path / "beta.tir"
        export_tir(acme_log, "t-mix", acme_path, mode="thin")
        export_tir(beta_log, "t-mix", beta_path, mode="thin")
    finally:
        acme_log.close()
        beta_log.close()

    mixed = tmp_path / "mixed.tir"
    with (
        zipfile.ZipFile(acme_path, "r") as za,
        zipfile.ZipFile(beta_path, "r") as zb,
        zipfile.ZipFile(mixed, "w") as zout,
    ):
        beta_nodes = zb.read("nodes.ndjson")
        for item in za.infolist():
            data = za.read(item.filename)
            if item.filename == "nodes.ndjson":
                data = data + beta_nodes
            zout.writestr(item, data)

    dest = NodeLog(str(tmp_path / "dest.sqlite"))
    try:
        with pytest.raises(TirVerificationError):
            import_tir(mixed, dest)
        assert dest.list_nodes("t-mix", tenant_id="acme") == []
        assert dest.list_nodes("t-mix", tenant_id="beta") == []
    finally:
        dest.close()


def test_load_rejects_manifest_tenant_mismatch(tmp_path: Path) -> None:
    acme_log = NodeLog(str(tmp_path / "acme.sqlite"))
    beta_log = NodeLog(str(tmp_path / "beta.sqlite"))
    try:
        acme_log.append("PROJECT_CONTEXT", 1, {"goal": "a"}, "t-mismatch", "acme", 0)
        beta_log.append("PROJECT_CONTEXT", 1, {"goal": "b"}, "t-mismatch", "beta", 1)
        acme_path = tmp_path / "acme.tir"
        beta_path = tmp_path / "beta.tir"
        export_tir(acme_log, "t-mismatch", acme_path, mode="thin")
        export_tir(beta_log, "t-mismatch", beta_path, mode="thin")
    finally:
        acme_log.close()
        beta_log.close()

    # acme manifest + beta nodes.ndjson
    tampered = tmp_path / "tampered.tir"
    with (
        zipfile.ZipFile(acme_path, "r") as za,
        zipfile.ZipFile(beta_path, "r") as zb,
        zipfile.ZipFile(tampered, "w") as zout,
    ):
        beta_nodes = zb.read("nodes.ndjson")
        for item in za.infolist():
            data = za.read(item.filename)
            if item.filename == "nodes.ndjson":
                data = beta_nodes
            zout.writestr(item, data)

    with pytest.raises(TirVerificationError):
        load_tir(tampered)


def test_verify_single_tenant_empty_then_acme() -> None:
    from trajectory_ir.package.tir import _verify_single_tenant

    with pytest.raises(TirVerificationError, match="mixed tenant_id"):
        _verify_single_tenant({}, [{"tenant_id": ""}, {"tenant_id": "acme"}])


def test_verify_single_tenant_missing_key_and_empty_accepted() -> None:
    """Missing tenant_id and empty string both normalize to "" (Go asString parity)."""
    from trajectory_ir.package.tir import _verify_single_tenant

    _verify_single_tenant({}, [{}, {"tenant_id": ""}])
    _verify_single_tenant({}, [{"tenant_id": None}, {"tenant_id": ""}])


def test_verify_single_tenant_missing_key_then_acme() -> None:
    from trajectory_ir.package.tir import _verify_single_tenant

    with pytest.raises(TirVerificationError, match="mixed tenant_id"):
        _verify_single_tenant({}, [{}, {"tenant_id": "acme"}])


def test_verify_single_tenant_empty_manifest_no_opinion() -> None:
    from trajectory_ir.package.tir import _verify_single_tenant

    _verify_single_tenant({"tenant_id": ""}, [{"tenant_id": "acme"}])


def test_load_tir_unverified_blocked_without_env(
    sample_log: NodeLog, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.delenv("TRAJIR_ALLOW_UNVERIFIED", raising=False)
    out = tmp_path / "run.tir"
    export_tir(sample_log, "t-export", out, mode="thin")
    with pytest.raises(TirError, match="TRAJIR_ALLOW_UNVERIFIED"):
        from trajectory_ir.package import load_tir_unverified

        load_tir_unverified(out)


def test_load_tir_unverified_allowed_with_env(
    sample_log: NodeLog, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("TRAJIR_ALLOW_UNVERIFIED", "1")
    out = tmp_path / "run.tir"
    export_tir(sample_log, "t-export", out, mode="thin")
    import warnings as _w

    from trajectory_ir.package import load_tir_unverified

    with _w.catch_warnings(record=True) as caught:
        _w.simplefilter("always")
        pkg = load_tir_unverified(out)
    assert len(pkg.nodes) == 5
    assert any("load_tir_unverified" in str(w.message) for w in caught)


def test_export_appends_tir_suffix(sample_log: NodeLog, tmp_path: Path) -> None:
    plain = export_tir(sample_log, "t-export", tmp_path / "run", mode="thin")
    assert plain == tmp_path / "run.tir"
    assert plain.is_file()

    already = export_tir(sample_log, "t-export", tmp_path / "kept.tir", mode="thin")
    assert already == tmp_path / "kept.tir"

    sibling = tmp_path / "run.v1.tir"
    sibling.write_bytes(b"keep-me")
    versioned = export_tir(sample_log, "t-export", tmp_path / "run.v1.2", mode="thin")
    assert versioned == tmp_path / "run.v1.2.tir"
    assert versioned.is_file()
    assert sibling.read_bytes() == b"keep-me"
    assert load_tir(versioned).manifest["trajectory_id"] == "t-export"

    archive = export_tir(sample_log, "t-export", tmp_path / "archive.tar.gz", mode="thin")
    assert archive == tmp_path / "archive.tar.gz.tir"
    assert not (tmp_path / "archive.tar.tir").exists()

    kept = tmp_path / "out.tir"
    kept.write_bytes(b"keep-json")
    from_json = export_tir(sample_log, "t-export", tmp_path / "out.json", mode="thin")
    assert from_json == tmp_path / "out.json.tir"
    assert kept.read_bytes() == b"keep-json"

    upper = export_tir(sample_log, "t-export", tmp_path / "foo.TIR", mode="thin")
    assert upper == tmp_path / "foo.TIR.tir"
    assert not (tmp_path / "foo.tir").exists()

    hidden = export_tir(sample_log, "t-export", tmp_path / ".tir", mode="thin")
    assert hidden == tmp_path / ".tir"
    assert hidden.is_file()


@pytest.mark.parametrize(
    "trailing_newline",
    [True, False],
    ids=["with-trailing-newline", "without-trailing-newline"],
)
def test_load_tir_preserves_raw_nel(
    sample_log: NodeLog, tmp_path: Path, trailing_newline: bool
) -> None:
    value = "a\u0085b"
    sample_log.append(
        "THOUGHT",
        2,
        {"text": value},
        trajectory_id="t-export",
        tenant_id="demo",
        seq=5,
    )
    out = tmp_path / "run.tir"
    export_tir(sample_log, "t-export", out, mode="thin")
    raw = tmp_path / "raw_nel.tir"

    with zipfile.ZipFile(out) as zin, zipfile.ZipFile(raw, "w") as zout:
        for item in zin.infolist():
            data = zin.read(item.filename)
            if item.filename == "nodes.ndjson":
                # Preserve the payload, but encode NEL as raw UTF-8.
                data = data.replace(b"\\u0085", b"\xc2\x85").rstrip(b"\n")
                if trailing_newline:
                    data += b"\n"
                assert b"\xc2\x85" in data
            zout.writestr(item, data)

    pkg = load_tir(raw)
    assert len(pkg.nodes) == 6
    thought = next(n for n in pkg.nodes if n["kind"] == "THOUGHT")
    assert thought["payload"]["text"] == value


def test_python_loads_go_generated_tir_with_raw_nel() -> None:
    path = Path(__file__).resolve().parents[2] / "testdata" / "go_nel.tir"
    with zipfile.ZipFile(path) as zf:
        assert b"\xc2\x85" in zf.read("nodes.ndjson")

    pkg = load_tir(path)
    assert len(pkg.nodes) == 5
    call = next(n for n in pkg.nodes if n["kind"] == "TOOL_CALL")
    assert call["payload"]["args"]["file_path"] == "a\u0085b"


def test_export_tir_rejects_nodes_over_member_limit_and_leaves_no_file(
    sample_log: NodeLog, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    from trajectory_ir.package import tir as tir_mod

    baseline = export_tir(sample_log, "t-export", tmp_path / "baseline.tir", mode="thin")
    with zipfile.ZipFile(baseline) as zf:
        limit = max(info.file_size for info in zf.infolist() if info.filename != "nodes.ndjson")

    out = tmp_path / "too-big.tir"
    monkeypatch.setattr(tir_mod, "MAX_UNCOMPRESSED_ENTRY_BYTES", limit)
    with pytest.raises(
        tir_mod.TirLimitError,
        match=(
            rf"nodes\.ndjson would be over {limit} bytes, "
            r"the most a reader accepts per member; "
            r"the trajectory is too large for one package"
        ),
    ):
        export_tir(sample_log, "t-export", out, mode="thin")
    assert not out.exists()
    assert not list(tmp_path.glob(f".{out.name}.*"))


def test_export_tir_just_under_member_limit_exports_and_loads(
    sample_log: NodeLog, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    from trajectory_ir.package import tir as tir_mod

    baseline = export_tir(sample_log, "t-export", tmp_path / "baseline.tir", mode="thin")
    with zipfile.ZipFile(baseline) as zf:
        max_member = max(info.file_size for info in zf.infolist())

    monkeypatch.setattr(tir_mod, "MAX_UNCOMPRESSED_ENTRY_BYTES", max_member)
    out = tmp_path / "exact-limit.tir"
    export_tir(sample_log, "t-export", out, mode="thin")
    pkg = load_tir(out)
    assert len(pkg.nodes) == 5

    monkeypatch.setattr(tir_mod, "MAX_UNCOMPRESSED_ENTRY_BYTES", max_member - 1)
    rejected = tmp_path / "one-byte-over.tir"
    with pytest.raises(tir_mod.TirLimitError, match="would be over"):
        export_tir(sample_log, "t-export", rejected, mode="thin")
    assert not rejected.exists()
    assert not list(tmp_path.glob(f".{rejected.name}.*"))


def test_export_tir_rejects_total_size_over_limit(
    sample_log: NodeLog, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    from trajectory_ir.package import tir as tir_mod

    baseline = export_tir(sample_log, "t-export", tmp_path / "baseline.tir", mode="thin")
    with zipfile.ZipFile(baseline) as zf:
        total_size = sum(info.file_size for info in zf.infolist())

    monkeypatch.setattr(tir_mod, "MAX_TOTAL_UNCOMPRESSED_BYTES", total_size - 1)
    out = tmp_path / "total-over.tir"
    with pytest.raises(
        tir_mod.TirLimitError,
        match=rf"package would be over {total_size - 1} bytes uncompressed",
    ):
        export_tir(sample_log, "t-export", out, mode="thin")
    assert not out.exists()
    assert not list(tmp_path.glob(f".{out.name}.*"))


def test_export_tir_rejects_count_limits(
    sample_log: NodeLog, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    from trajectory_ir.package import tir as tir_mod

    out = tmp_path / "count-over.tir"

    monkeypatch.setattr(tir_mod, "MAX_NODES", 4)
    with pytest.raises(tir_mod.TirLimitError, match=r"too many nodes to export: 5 > 4"):
        export_tir(sample_log, "t-export", out, mode="thin")
    assert not out.exists()
    monkeypatch.undo()

    monkeypatch.setattr(tir_mod, "MAX_SEALS", 0)
    with pytest.raises(tir_mod.TirLimitError, match=r"too many seals to export: 1 > 0"):
        export_tir(sample_log, "t-export", out, mode="thin")
    assert not out.exists()
    monkeypatch.undo()

    monkeypatch.setattr(tir_mod, "MAX_ARTIFACTS", 1)
    refs = [
        ArtifactRef(logical_path="a", content_hash="a" * 64),
        ArtifactRef(logical_path="b", content_hash="b" * 64),
    ]
    with pytest.raises(tir_mod.TirLimitError, match=r"too many artifacts: 2 > 1"):
        export_tir(sample_log, "t-export", out, mode="thin", artifacts=refs)
    assert not out.exists()
    monkeypatch.undo()

    monkeypatch.setattr(tir_mod, "MAX_ZIP_ENTRIES", 5)
    with pytest.raises(tir_mod.TirLimitError, match=r"too many zip entries to export: 6 > 5"):
        export_tir(sample_log, "t-export", out, mode="thin", sign_key=b"\x00" * 64)
    assert not out.exists()


def test_export_tir_counts_signature_bytes_in_total_limit(
    sample_log: NodeLog, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    from nacl.signing import SigningKey

    from trajectory_ir.package import tir as tir_mod

    sk = SigningKey.generate()
    sign_key = sk.encode() + sk.verify_key.encode()

    baseline = export_tir(sample_log, "t-export", tmp_path / "unsigned.tir", mode="thin")
    with zipfile.ZipFile(baseline) as zf:
        unsigned_total = sum(info.file_size for info in zf.infolist())

    monkeypatch.setattr(tir_mod, "MAX_TOTAL_UNCOMPRESSED_BYTES", unsigned_total)
    out = tmp_path / "signed-over.tir"
    notices: list[dict] = []
    with pytest.raises(
        tir_mod.TirLimitError,
        match=rf"package would be over {unsigned_total} bytes uncompressed",
    ):
        export_tir(
            sample_log,
            "t-export",
            out,
            mode="thin",
            sign_key=sign_key,
            on_exported=notices.append,
        )
    assert not out.exists()
    assert not list(tmp_path.glob(f".{out.name}.*"))
    assert len(notices) == 1
    assert notices[0]["ok"] is False
    assert notices[0]["error"] == "TirLimitError"
