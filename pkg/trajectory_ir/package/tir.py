"""Portable `.tir` package export and import (thin and fat modes).

Layout (master README §9):

    manifest.json
    nodes.ndjson
    seals.json
    artifacts-manifest.json
    artifacts/          # fat only
    COMPAT.json
    SIGNATURE             # optional; trajir-pkg-sig-v1 (README 9.1)

Import verifies every node id against runtime.nodes hashing (R05 spirit).
When SIGNATURE is present, load also verifies the package signature.

Security: load enforces zip path safety and size/count limits so untrusted
packages cannot zip-bomb or path-traverse the reader.
"""

from __future__ import annotations

import contextlib
import hashlib
import json
import logging
import lzma
import os
import stat
import tempfile
import warnings
import zipfile
import zlib
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Literal

from trajectory_ir.package.errors import TirError
from trajectory_ir.package.signature import (
    SIGNATURE_MEMBER,
    SignerMeta,
    TirSignatureError,
    sign_package,
    verify_package_from_zip,
)
from trajectory_ir.runtime.log import NodeLog
from trajectory_ir.runtime.nodes import Node, NodeValidationError, node_id, payload_hash
from trajectory_ir.runtime.redact import redact_payload, redact_projection_context

_logger = logging.getLogger("trajectory_ir.package.tir")

PackageMode = Literal["thin", "fat"]

PACKAGE_FORMAT_VERSION = "0.1"
# This reader. Keep it equal to the version in pyproject.toml.
RUNTIME_VERSION = "0.4.1"
COMPAT = {
    "package_format": PACKAGE_FORMAT_VERSION,
    "min_runtime": "0.1.0",
    "node_id_scheme": "sha256(tenant|trajectory|step|seq|kind|payload_hash)",
    "payload_hash_scheme": "sha256(rfc8785(payload))",
}

# Hard limits for untrusted package load (DoS / zip-bomb resistance).
MAX_ZIP_ENTRIES = 10_000
MAX_UNCOMPRESSED_ENTRY_BYTES = 32 * 1024 * 1024  # 32 MiB per member
MAX_TOTAL_UNCOMPRESSED_BYTES = 128 * 1024 * 1024  # 128 MiB total
MAX_NODES = 100_000
MAX_SEALS = 100_000
MAX_ARTIFACTS = 10_000

_ZIP_MEMBER_ERRORS = (
    zipfile.BadZipFile,
    zlib.error,
    lzma.LZMAError,
    EOFError,
    RuntimeError,  # encrypted entries and unsupported compression (NotImplementedError)
    ValueError,
    OSError,
)

_REQUIRED_MEMBERS = frozenset(
    {
        "manifest.json",
        "nodes.ndjson",
        "seals.json",
        "artifacts-manifest.json",
        "COMPAT.json",
    }
)

# Redaction patterns live in runtime.redact (shared with R08 projection).


class TirVerificationError(TirError):
    """Raised when import finds a hash or structural mismatch."""


class TirLimitError(TirError):
    """Raised when a package exceeds safe size or count limits."""


class TirFormatError(TirError):
    """Raised when a package names a package_format this reader does not implement."""


class TirRuntimeError(TirError):
    """Raised when COMPAT.json min_runtime is newer than this reader."""


def _format_major(value: str) -> int | None:
    """Return MAJOR from a ``"MAJOR.MINOR"`` string of ASCII digits, else None."""
    major, sep, minor = value.partition(".")
    for part in (major, minor):
        if not part or len(part) > 9 or not all("0" <= c <= "9" for c in part):
            return None
    if not sep:
        return None
    return int(major)


def _decode_member(data: bytes, member: str) -> str:
    try:
        return data.decode("utf-8")
    except UnicodeDecodeError as exc:
        line = data.count(b"\n", 0, exc.start) + 1
        raise TirVerificationError(f"{member} line {line}: invalid UTF-8") from exc


def _parse_json_member(data: str, location: str) -> Any:
    try:
        return json.loads(data)
    except json.JSONDecodeError as exc:
        raise TirVerificationError(
            f"{location}: invalid JSON at column {exc.colno}: {exc.msg}"
        ) from exc
    except (ValueError, RecursionError) as exc:
        # The decoder can reject very large integers or deeply nested containers.
        raise TirVerificationError(f"{location}: invalid JSON: {exc}") from exc


def _check_package_format(manifest: Any, compat: Any) -> None:
    """Reject a package_format this reader does not implement (spec section 9).

    manifest.json and COMPAT.json must both name it, agree, and use the
    MAJOR.MINOR form. A newer minor of the same major is accepted.
    """
    from_compat = compat.get("package_format") if isinstance(compat, dict) else None
    if not isinstance(from_compat, str):
        raise TirFormatError("COMPAT.json has no package_format string")
    from_manifest = manifest.get("package_format") if isinstance(manifest, dict) else None
    if not isinstance(from_manifest, str):
        raise TirFormatError("manifest.json has no package_format string")
    if from_compat != from_manifest:
        raise TirFormatError(
            f"manifest.json package_format {from_manifest!r} != COMPAT.json {from_compat!r}"
        )
    got = _format_major(from_compat)
    if got is None:
        raise TirFormatError(f"package_format {from_compat!r} is not MAJOR.MINOR")
    if got != _format_major(PACKAGE_FORMAT_VERSION):
        raise TirFormatError(
            f"package_format {from_compat}, this reader implements {PACKAGE_FORMAT_VERSION}"
        )
    _check_min_runtime(compat)


def _runtime_parts(value: str) -> tuple[int, int, int] | None:
    """Return MAJOR, MINOR, PATCH from ASCII digits, else None."""
    parts = value.split(".")
    if len(parts) != 3:
        return None
    nums: list[int] = []
    for part in parts:
        if not part or len(part) > 9 or not all("0" <= c <= "9" for c in part):
            return None
        nums.append(int(part))
    return nums[0], nums[1], nums[2]


def _check_min_runtime(compat: dict[str, Any]) -> None:
    """Reject a min_runtime newer than this reader.

    A missing field still loads. A present value must be MAJOR.MINOR.PATCH.
    The error names both versions.
    """
    if "min_runtime" not in compat or compat["min_runtime"] is None:
        return
    raw = compat["min_runtime"]
    got = _runtime_parts(raw) if isinstance(raw, str) else None
    reader = _runtime_parts(RUNTIME_VERSION)
    if reader is None:
        raise TirRuntimeError(f"reader version {RUNTIME_VERSION!r} is not MAJOR.MINOR.PATCH")
    if got is None:
        raise TirRuntimeError(
            f"min_runtime {raw!r} is not MAJOR.MINOR.PATCH, this reader is {RUNTIME_VERSION}"
        )
    if got > reader:
        raise TirRuntimeError(f"min_runtime {raw}, this reader is {RUNTIME_VERSION}")


@dataclass(frozen=True)
class ArtifactRef:
    """One artifact entry for thin or fat packages."""

    logical_path: str
    content_hash: str
    uri: str | None = None  # thin: where to rehydrate from
    size: int | None = None


@dataclass
class TirPackage:
    """In-memory representation of a verified package."""

    manifest: dict[str, Any]
    nodes: list[dict[str, Any]]
    seals: list[dict[str, Any]]
    artifacts_manifest: list[dict[str, Any]]
    artifact_bytes: dict[str, bytes]  # content_hash -> bytes (fat only)
    signature: Any | None = None  # SignatureInfo when SIGNATURE verified


def _content_hash(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def _safe_zip_name(name: str) -> None:
    """Reject path traversal and absolute paths inside the zip."""
    if not name or name.startswith(("/", "\\")):
        raise TirVerificationError(f"unsafe zip member path: {name!r}")
    # Normalize separators and reject .. segments
    parts = name.replace("\\", "/").split("/")
    if ".." in parts or parts[0] == "":
        raise TirVerificationError(f"unsafe zip member path: {name!r}")
    if name.startswith("artifacts/") and not (
        name == "artifacts/" or name.startswith("artifacts/cas/")
    ):
        raise TirVerificationError(f"unexpected artifact path: {name!r}")


def _read_zip_member(zf: zipfile.ZipFile, name: str, *, budget: list[int]) -> bytes:
    """Read one member with per-entry and total uncompressed budgets.

    ``budget`` is a single-element list holding remaining total bytes.
    """
    _safe_zip_name(name)
    info = zf.getinfo(name)
    # Zip bombs often report huge file_size; reject before allocating.
    if info.file_size > MAX_UNCOMPRESSED_ENTRY_BYTES:
        raise TirLimitError(
            f"zip member {name!r} uncompressed size {info.file_size} "
            f"exceeds limit {MAX_UNCOMPRESSED_ENTRY_BYTES}"
        )
    limit = min(MAX_UNCOMPRESSED_ENTRY_BYTES, budget[0])
    try:
        with zf.open(name) as fp:
            # Read exactly the active limit + 1 byte to detect overrun
            data = fp.read(limit + 1)
    except _ZIP_MEMBER_ERRORS as exc:
        raise TirVerificationError(f"{name}: corrupt ZIP member: {exc}") from exc
    if len(data) > MAX_UNCOMPRESSED_ENTRY_BYTES:
        raise TirLimitError(f"zip member {name!r} expanded beyond per-entry limit")
    if len(data) > budget[0]:
        raise TirLimitError(
            f"zip total uncompressed size would exceed limit {MAX_TOTAL_UNCOMPRESSED_BYTES}"
        )
    budget[0] -= len(data)
    return data


def _verify_node_record(rec: dict[str, Any]) -> None:
    """Recompute id from fields; raise if it does not match the stored id."""
    payload = rec["payload"]
    if not isinstance(payload, dict):
        raise TirVerificationError(f"node {rec.get('id')}: payload must be an object")
    try:
        ph = payload_hash(payload)
        expected = node_id(
            rec["tenant_id"],
            rec["trajectory_id"],
            rec.get("step_n"),
            int(rec["seq"]),
            rec["kind"],
            ph,
        )
    except (NodeValidationError, KeyError, TypeError, ValueError, OverflowError, RuntimeError) as e:
        raise TirVerificationError(f"node {rec.get('id')}: {e}") from e
    if rec.get("id") != expected:
        raise TirVerificationError(
            f"node id mismatch for kind={rec.get('kind')} seq={rec.get('seq')}: "
            f"recorded={rec.get('id')} expected={expected}"
        )
    if "payload_hash" in rec and rec["payload_hash"] != ph:
        raise TirVerificationError(
            f"payload_hash mismatch for node {rec.get('id')}: "
            f"recorded={rec['payload_hash']} expected={ph}"
        )


def _verify_single_tenant(manifest: dict[str, Any], nodes: list[dict[str, Any]]) -> None:
    tenant_ids = {n.get("tenant_id") or "" for n in nodes}
    if len(tenant_ids) > 1:
        raise TirVerificationError("package contains mixed tenant_id values")
    manifest_tenant = manifest.get("tenant_id")
    if manifest_tenant:  # missing or "" => no opinion; align with Go
        if not tenant_ids:
            return
        node_tenant = next(iter(tenant_ids))
        if manifest_tenant != node_tenant:
            raise TirVerificationError(
                f"manifest tenant_id {manifest_tenant!r} does not match "
                f"node tenant_id {node_tenant!r}"
            )


def _seals_from_nodes(nodes: list[dict[str, Any]]) -> list[dict[str, Any]]:
    """DECISION rows act as decision seals in the current runtime (content-addressed append)."""
    seals: list[dict[str, Any]] = []
    for n in nodes:
        if n["kind"] == "DECISION":
            seals.append(
                {
                    "type": "DECISION_SEAL",
                    "node_id": n["id"],
                    "step_n": n.get("step_n"),
                    "seq": n["seq"],
                    "content_hash": payload_hash(n["payload"]),
                }
            )
    return seals


def _redact_node(rec: dict[str, Any]) -> dict[str, Any]:
    """Return a copy of a node record with thoughts/secrets stripped for sharing."""
    kind = rec["kind"]
    payload = rec.get("payload")
    if kind == "PROJECT_CONTEXT":
        if isinstance(payload, dict):
            new_payload = redact_projection_context(payload)
        else:
            new_payload = {"redacted": True}
    else:
        new_payload = redact_payload(kind, payload)

    # Rebuild via Node so id matches redacted payload (export is a new package).
    node = Node(
        kind=kind,
        trajectory_id=rec["trajectory_id"],
        tenant_id=rec["tenant_id"],
        step_n=rec.get("step_n"),
        seq=int(rec["seq"]),
        payload=new_payload,
        ts=float(rec.get("ts") or 0.0),
    )
    return {
        "id": node.id,
        "trajectory_id": node.trajectory_id,
        "tenant_id": node.tenant_id,
        "step_n": node.step_n,
        "seq": node.seq,
        "kind": node.kind,
        "payload": node.payload,
        "ts": node.ts,
        "payload_hash": node.phash,
    }


def export_tir(
    node_log: NodeLog,
    trajectory_id: str,
    dest: str | Path,
    *,
    mode: PackageMode = "thin",
    artifacts: list[ArtifactRef] | None = None,
    artifact_bytes: dict[str, bytes] | None = None,
    tenant_id: str | None = None,
    redacted: bool = False,
    cas: Any | None = None,
    sign_key: bytes | None = None,
    signer_meta: SignerMeta | None = None,
    on_exported: Any | None = None,
) -> Path:
    """Export a trajectory from ``node_log`` to a ``.tir`` zip at ``dest``.

    If the final extension is not ``.tir``, ``.tir`` is appended and the rest
    of the name is kept.

    Args:
        tenant_id: When set, only that tenant's nodes are exported (isolation).
        redacted: When True, strip thoughts and fields that match a secret-like
            key name or value shape before export. This is a keyword/pattern
            heuristic, not a general secret scanner: it will not catch every
            secret, so ``redacted=True`` output still needs a human review
            pass before being shared outside the tenant.
        cas: Optional content addressed store. When set and ``mode`` is thin,
            every artifact content hash must already exist in the store
            (fail closed). Fat mode ignores this check (bytes are embedded).
        sign_key: Optional full 64 byte Ed25519 private key. When set, writes
            SIGNATURE after export (README 9.1). Wrong length fails closed.
        signer_meta: Optional signer id / timestamp for SIGNATURE.
        on_exported: Optional callback after the package file is written.
            Exceptions are logged and do not fail the export.
    """
    if mode not in ("thin", "fat"):
        raise TirError(f"unsupported mode {mode!r}; use thin or fat")
    if sign_key is not None and len(sign_key) != 64:
        raise TirSignatureError("invalid ed25519 private key size")

    if tenant_id is not None:
        nodes = node_log.list_nodes(trajectory_id, tenant_id=tenant_id)
    else:
        nodes = node_log.list_nodes_all_tenants(trajectory_id)
    if not nodes:
        raise TirError(f"no nodes for trajectory_id={trajectory_id!r}")

    export_tenant = nodes[0]["tenant_id"]
    for n in nodes:
        if n["tenant_id"] != export_tenant:
            raise TirError(
                "trajectory contains mixed tenant_id values; pass tenant_id= to scope export"
            )
        _verify_node_record(n)

    if redacted:
        nodes = [_redact_node(n) for n in nodes]
        # Fat artifacts may hold secrets; omit bytes in redacted mode.
        if mode == "fat":
            mode = "thin"
            artifacts = []
            artifact_bytes = {}

    artifacts = list(artifacts or [])
    artifact_bytes = dict(artifact_bytes or {})
    if len(artifacts) > MAX_ARTIFACTS:
        raise TirLimitError(f"too many artifacts: {len(artifacts)} > {MAX_ARTIFACTS}")
    if mode == "fat":
        for ref in artifacts:
            data = artifact_bytes.get(ref.content_hash)
            if data is None:
                raise TirError(f"fat export missing bytes for content_hash={ref.content_hash}")
            if _content_hash(data) != ref.content_hash:
                raise TirError(f"artifact bytes do not match content_hash={ref.content_hash}")
            if len(data) > MAX_UNCOMPRESSED_ENTRY_BYTES:
                raise TirLimitError(f"artifact {ref.content_hash} exceeds size limit")
    else:
        artifact_bytes = {}

    if cas is not None and mode == "thin" and artifacts:
        from trajectory_ir.storage.artifacts import ensure_artifacts_in_cas

        ensure_artifacts_in_cas(
            cas,
            [
                {
                    "content_hash": a.content_hash,
                    "logical_path": a.logical_path,
                }
                for a in artifacts
            ],
        )

    seals = _seals_from_nodes(nodes)
    # load_tir rejects packages over these limits, so refuse here instead of
    # writing one that cannot be read back.
    if len(nodes) > MAX_NODES:
        raise TirLimitError(f"too many nodes to export: {len(nodes)} > {MAX_NODES}")
    if len(seals) > MAX_SEALS:
        raise TirLimitError(f"too many seals to export: {len(seals)} > {MAX_SEALS}")
    manifest = {
        "package_format": PACKAGE_FORMAT_VERSION,
        "trajectory_id": trajectory_id,
        "tenant_id": export_tenant,
        "mode": mode,
        "node_count": len(nodes),
        "seal_count": len(seals),
        "signature": None,
        "redacted": redacted,
    }
    artifacts_manifest = [
        {
            "logical_path": a.logical_path,
            "content_hash": a.content_hash,
            "uri": a.uri,
            "size": a.size
            if a.size is not None
            else (
                len(artifact_bytes[a.content_hash]) if a.content_hash in artifact_bytes else None
            ),
        }
        for a in artifacts
    ]

    dest_path = Path(dest)
    if not dest_path.name.endswith(".tir"):
        dest_path = dest_path.with_name(dest_path.name + ".tir")

    member_count = 5 + (len(artifact_bytes) if mode == "fat" else 0)
    entry_count = member_count + (1 if sign_key is not None else 0)
    if entry_count > MAX_ZIP_ENTRIES:
        raise TirLimitError(f"too many zip entries to export: {entry_count} > {MAX_ZIP_ENTRIES}")

    dest_path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=f".{dest_path.name}.", dir=str(dest_path.parent))
    published = False
    total = 0

    def _account(name: str, size: int) -> None:
        nonlocal total
        if size > MAX_UNCOMPRESSED_ENTRY_BYTES:
            raise TirLimitError(
                f"{name} would be over {MAX_UNCOMPRESSED_ENTRY_BYTES} bytes, "
                "the most a reader accepts per member; "
                "the trajectory is too large for one package"
            )
        if total + size > MAX_TOTAL_UNCOMPRESSED_BYTES:
            raise TirLimitError(
                f"package would be over {MAX_TOTAL_UNCOMPRESSED_BYTES} bytes "
                "uncompressed, the most a reader accepts"
            )
        total += size

    def _write_member(zf: zipfile.ZipFile, name: str, body: bytes) -> None:
        _account(name, len(body))
        zf.writestr(name, body)

    try:
        with os.fdopen(fd, "wb") as raw:
            with zipfile.ZipFile(raw, "w", compression=zipfile.ZIP_DEFLATED) as zf:
                _write_member(
                    zf,
                    "manifest.json",
                    (json.dumps(manifest, indent=2, sort_keys=True) + "\n").encode("utf-8"),
                )
                _write_member(
                    zf,
                    "COMPAT.json",
                    (json.dumps(COMPAT, indent=2, sort_keys=True) + "\n").encode("utf-8"),
                )
                _write_member(
                    zf,
                    "seals.json",
                    (json.dumps(seals, indent=2, sort_keys=True) + "\n").encode("utf-8"),
                )
                _write_member(
                    zf,
                    "artifacts-manifest.json",
                    (json.dumps(artifacts_manifest, indent=2, sort_keys=True) + "\n").encode(
                        "utf-8"
                    ),
                )
                nodes_size = 0
                with zf.open("nodes.ndjson", "w", force_zip64=True) as member:
                    for n in nodes:
                        line = json.dumps(n, sort_keys=True).encode("utf-8") + b"\n"
                        nodes_size += len(line)
                        if nodes_size > MAX_UNCOMPRESSED_ENTRY_BYTES:
                            _account("nodes.ndjson", nodes_size)
                        member.write(line)
                _account("nodes.ndjson", nodes_size)
                if mode == "fat":
                    for h, data in artifact_bytes.items():
                        shard = h[:2]
                        _write_member(zf, f"artifacts/cas/{shard}/{h}", data)
            raw.flush()
            os.fsync(raw.fileno())
        # mkstemp is 0600; match Go export mode 0644 before install.
        os.chmod(tmp_name, 0o644)
        # Sign the temp before it replaces dest so a failed sign never
        # touches an existing package and never publishes an unsigned zip.
        if sign_key is not None:
            try:
                sign_package(tmp_name, sign_key, signer_meta)
                with zipfile.ZipFile(tmp_name) as signed:
                    _account(SIGNATURE_MEMBER, signed.getinfo(SIGNATURE_MEMBER).file_size)
            except Exception as exc:
                _notify_observer(
                    on_exported,
                    {
                        "path": str(dest_path),
                        "mode": mode,
                        "redacted": bool(redacted),
                        "bytes": Path(tmp_name).stat().st_size if Path(tmp_name).exists() else 0,
                        "member_count": member_count,
                        "node_count": len(nodes),
                        "ok": False,
                        "error": type(exc).__name__,
                    },
                )
                raise
        os.replace(tmp_name, dest_path)
        published = True
    except Exception:
        if not published:
            with contextlib.suppress(OSError):
                os.unlink(tmp_name)
        raise

    _notify_observer(
        on_exported,
        {
            "path": str(dest_path),
            "mode": mode,
            "redacted": bool(redacted),
            "bytes": dest_path.stat().st_size,
            "member_count": member_count,
            "node_count": len(nodes),
            "ok": True,
        },
    )
    return dest_path


def _notify_observer(cb, info: dict) -> None:
    if cb is None:
        return
    try:
        cb(info)
    except Exception:
        logging.getLogger("trajectory_ir.package.tir").warning(
            "package observer failed", exc_info=True
        )


def load_tir(
    path: str | Path,
    *,
    verify: bool = True,
    require_signature: bool = False,
    trusted_keys: list[bytes] | None = None,
    trusted_key_ids: list[str] | None = None,
) -> TirPackage:
    """Load and verify a ``.tir`` zip without writing to a NodeLog.

    Verification is required for untrusted packages. To intentionally skip
    verification (tests / recovery tools only), call
    :func:`load_tir_unverified` (requires ``TRAJIR_ALLOW_UNVERIFIED=1``).
    """
    if not verify:
        raise TirError(
            "load_tir(verify=False) is disabled for safety; "
            "use load_tir_unverified() (requires TRAJIR_ALLOW_UNVERIFIED=1) "
            "if you explicitly accept an unverified package"
        )
    return _load_tir_impl(
        path,
        verify=True,
        require_signature=require_signature,
        trusted_keys=trusted_keys,
        trusted_key_ids=trusted_key_ids,
    )


def load_tir_unverified(path: str | Path) -> TirPackage:
    """Load a package without hash verification. UNSAFE for untrusted input.

    Requires ``TRAJIR_ALLOW_UNVERIFIED=1`` in the environment. Without this,
    the call raises :class:`TirError` to prevent accidental use in locked-down
    deployments. When allowed, a runtime warning is emitted and the call is
    logged at WARNING level for audit.
    """
    if os.environ.get("TRAJIR_ALLOW_UNVERIFIED") != "1":
        raise TirError(
            "load_tir_unverified() is blocked by default; "
            "set TRAJIR_ALLOW_UNVERIFIED=1 to allow unverified package loading"
        )
    warnings.warn(
        "load_tir_unverified() skips integrity verification; do not use on untrusted packages",
        UserWarning,
        stacklevel=2,
    )
    _logger.warning("load_tir_unverified called: path=%s", path)
    return _load_tir_impl(path, verify=False)


def _open_tir_archive(path: Path) -> zipfile.ZipFile:
    # Let stat propagate missing paths, but never try to open a pipe as an archive.
    if not stat.S_ISREG(path.stat().st_mode):
        raise TirError(f"not a regular file: {path}")
    try:
        return zipfile.ZipFile(path, "r")
    except (zipfile.BadZipFile, NotImplementedError, UnicodeDecodeError) as exc:
        raise TirError(f"{path}: invalid ZIP archive: {exc}") from exc


def _check_records(records: Any, member: str, *fields: str) -> None:
    if not isinstance(records, list):
        raise TirVerificationError(f"{member}: expected an array")
    for index, record in enumerate(records):
        if not isinstance(record, dict):
            raise TirVerificationError(f"{member}[{index}]: expected an object")
        for field in fields:
            if not isinstance(record.get(field), str):
                raise TirVerificationError(f"{member}[{index}]: expected string field {field}")


def _load_tir_impl(
    path: str | Path,
    *,
    verify: bool,
    require_signature: bool = False,
    trusted_keys: list[bytes] | None = None,
    trusted_key_ids: list[str] | None = None,
) -> TirPackage:
    path = Path(path)
    with _open_tir_archive(path) as zf:
        names = zf.namelist()
        if len(names) > MAX_ZIP_ENTRIES:
            raise TirLimitError(f"too many zip entries: {len(names)} > {MAX_ZIP_ENTRIES}")
        name_set = set(names)
        missing = _REQUIRED_MEMBERS - name_set
        if missing:
            raise TirError(f"package missing files: {sorted(missing)}")

        # Reject duplicate member names up front (CWE-436). zipfile reads the
        # last copy while other tools may show the first, so what gets reviewed
        # would not be what gets imported. The signed path checks this in
        # _collect_zip_members, but unsigned loads never reach it.
        seen: set[str] = set()
        for name in names:
            _safe_zip_name(name)
            if name.endswith("/"):
                continue
            if name in seen:
                raise TirError(f"duplicate zip member {name!r}")
            seen.add(name)

        budget = [MAX_TOTAL_UNCOMPRESSED_BYTES]

        def read_text(name: str) -> str:
            return _decode_member(_read_zip_member(zf, name, budget=budget), name)

        def read_json(name: str) -> Any:
            return _parse_json_member(read_text(name), name)

        manifest = read_json("manifest.json")
        seals = read_json("seals.json")
        if isinstance(seals, list) and len(seals) > MAX_SEALS:
            raise TirLimitError(f"too many seals: > {MAX_SEALS}")
        artifacts_manifest = read_json("artifacts-manifest.json")
        _check_package_format(manifest, read_json("COMPAT.json"))

        nodes_raw = read_text("nodes.ndjson")
        number = 0
        nodes: list[dict[str, Any]] = []
        for line in nodes_raw.split("\n"):
            line = line.strip()
            number += 1
            if not line:
                continue
            if len(nodes) >= MAX_NODES:
                raise TirLimitError(f"too many nodes: > {MAX_NODES}")
            location = f"nodes.ndjson line {number}"
            node = _parse_json_member(line, location)
            if verify:
                if not isinstance(node, dict):
                    raise TirVerificationError(f"{location}: expected an object")
                for field in ("payload", "id", "tenant_id", "trajectory_id", "seq", "kind"):
                    if field not in node:
                        raise TirVerificationError(f"{location}: missing field {field}")
                try:
                    _verify_node_record(node)
                except TirVerificationError as exc:
                    raise TirVerificationError(f"{location}: {exc}") from exc
            nodes.append(node)

        if isinstance(artifacts_manifest, list) and len(artifacts_manifest) > MAX_ARTIFACTS:
            raise TirLimitError(f"too many artifact manifest entries: > {MAX_ARTIFACTS}")

        artifact_bytes: dict[str, bytes] = {}
        for name in names:
            if name.startswith("artifacts/cas/") and not name.endswith("/"):
                data = _read_zip_member(zf, name, budget=budget)
                h = Path(name).name
                if len(h) != 64 or any(c not in "0123456789abcdef" for c in h.lower()):
                    raise TirVerificationError(f"invalid artifact content hash name: {h!r}")
                if _content_hash(data) != h:
                    raise TirVerificationError(
                        f"embedded artifact name {h} does not match content hash"
                    )
                artifact_bytes[h] = data
                if len(artifact_bytes) > MAX_ARTIFACTS:
                    raise TirLimitError(f"too many embedded artifacts: > {MAX_ARTIFACTS}")

        if verify:
            if not nodes:
                raise TirVerificationError("package has no nodes")
            _verify_single_tenant(manifest, nodes)
            expected_seals = _seals_from_nodes(nodes)
            _check_records(seals, "seals.json", "node_id", "content_hash")
            _check_records(artifacts_manifest, "artifacts-manifest.json", "content_hash")
            by_id = {s["node_id"]: s for s in seals}
            for exp in expected_seals:
                got = by_id.get(exp["node_id"])
                if got is None:
                    raise TirVerificationError(f"missing seal for decision node {exp['node_id']}")
                if got.get("content_hash") != exp["content_hash"]:
                    raise TirVerificationError(f"seal content_hash mismatch for {exp['node_id']}")
            mode = manifest.get("mode", "thin")
            if mode == "fat":
                for entry in artifacts_manifest:
                    h = entry["content_hash"]
                    if h not in artifact_bytes:
                        raise TirVerificationError(f"fat package missing artifact bytes {h}")
            if mode == "thin" and artifact_bytes:
                raise TirVerificationError("thin package must not embed artifact bytes")

        # Signature check after hash/seal integrity (README 9.1 order).
        # Use the already open archive only — never re open path (TOCTOU / CWE-367).
        # Present but invalid SIGNATURE fails even for load_tir_unverified (tamper).
        # Unsigned packages skip the second decompress pass (match Go loadFromZipWithOptions).
        sig_info = None
        requires_sig = (
            require_signature or (trusted_keys is not None) or (trusted_key_ids is not None)
        )
        has_sig = SIGNATURE_MEMBER in name_set
        if requires_sig and not has_sig:
            raise TirVerificationError("package is unsigned (SIGNATURE missing)")

        if has_sig:
            try:
                sig_info = verify_package_from_zip(
                    zf,
                    require_signature=require_signature,
                    trusted_keys=trusted_keys,
                    trusted_key_ids=trusted_key_ids,
                )
            except TirSignatureError as e:
                raise TirVerificationError(str(e)) from e

    return TirPackage(
        manifest=manifest,
        nodes=nodes,
        seals=seals,
        artifacts_manifest=artifacts_manifest,
        artifact_bytes=artifact_bytes,
        signature=sig_info,
    )


def import_tir(
    path: str | Path,
    node_log: NodeLog,
    *,
    verify: bool = True,
    require_signature: bool = False,
    trusted_keys: list[bytes] | None = None,
    trusted_key_ids: list[str] | None = None,
    cas: Any | None = None,
    rehydrate: bool = False,
    on_imported: Any | None = None,
) -> TirPackage:
    """Verify a package and append its nodes into ``node_log`` (idempotent by id).

    Does not acquire a writer lease (README section 9). Verification cannot be
    disabled on import; forged packages must not enter a durable log.

    Args:
        cas: Optional CAS. When set, thin package artifact hashes must exist in
            the store. When ``rehydrate`` is True, resolved bytes are placed on
            ``pkg.artifact_bytes`` (useful for hosts that want fat in memory
            after thin transport).
        rehydrate: Load artifact bytes from ``cas`` into the returned package.
            Requires ``cas``.
        on_imported: Optional callback after a successful import. Exceptions
            are logged and do not roll back the node log.
    """
    if not verify:
        raise TirError(
            "import_tir refuses verify=False; forged packages must not enter a NodeLog. "
            "Use load_tir_unverified() only for inspection, never for durable import."
        )
    if rehydrate and cas is None:
        raise TirError("import_tir(rehydrate=True) requires cas=")
    pkg = load_tir(
        path,
        verify=True,
        require_signature=require_signature,
        trusted_keys=trusted_keys,
        trusted_key_ids=trusted_key_ids,
    )
    if cas is not None and pkg.manifest.get("mode", "thin") == "thin" and pkg.artifacts_manifest:
        from trajectory_ir.storage.artifacts import ensure_artifacts_in_cas
        from trajectory_ir.storage.rehydrate import rehydrate_artifacts

        ensure_artifacts_in_cas(cas, list(pkg.artifacts_manifest))
        if rehydrate:
            pkg.artifact_bytes = rehydrate_artifacts(cas, list(pkg.artifacts_manifest))
    pending: list[tuple[Any, ...]] = []
    for n in pkg.nodes:
        node = Node(
            kind=n["kind"],
            trajectory_id=n["trajectory_id"],
            tenant_id=n["tenant_id"],
            step_n=n.get("step_n"),
            seq=int(n["seq"]),
            payload=n["payload"],
            ts=float(n.get("ts") or 0.0),
        )
        if node.id != n["id"]:
            raise TirVerificationError(f"rebuilt node id {node.id} != package id {n['id']}")
        pending.append(
            (
                node.kind,
                node.step_n,
                node.payload,
                node.trajectory_id,
                node.tenant_id,
                node.seq,
            )
        )
    write_many = getattr(node_log, "append_many", None)
    if write_many is not None:
        write_many(pending)
    else:
        for kind, step_n, payload, trajectory_id, tenant_id, seq in pending:
            node_log.append(kind, step_n, payload, trajectory_id, tenant_id, seq)
    if on_imported is not None:
        member_count = 0
        size = 0
        try:
            with zipfile.ZipFile(path) as zf:
                member_count = len(zf.namelist())
            size = Path(path).stat().st_size
        except OSError:
            pass
        _notify_observer(
            on_imported,
            {
                "path": str(path),
                "mode": pkg.manifest.get("mode") or "",
                "redacted": bool(pkg.manifest.get("redacted")),
                "bytes": size,
                "member_count": member_count,
                "node_count": len(pkg.nodes),
                "verify_ok": True,
            },
        )
    return pkg
