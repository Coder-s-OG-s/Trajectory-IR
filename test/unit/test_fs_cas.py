"""Unit tests for local filesystem CAS and thin rehydrate."""

from __future__ import annotations

import os
import threading
import time
from pathlib import Path

import pytest

from trajectory_ir.storage import (
    CASIntegrityError,
    CASNotFoundError,
    FileSystemCAS,
    content_hash,
    rehydrate_artifacts,
    shard_key,
)
from trajectory_ir.storage.cas import CASError, normalize_content_hash


@pytest.fixture
def cas_root(tmp_path):
    return tmp_path / "cas_root"


@pytest.fixture
def store(cas_root):
    return FileSystemCAS(cas_root)


def test_content_hash_known_empty():
    # SHA-256 of empty string (public test vector).
    assert content_hash(b"") == ("e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855")


def test_shard_key_layout():
    h = content_hash(b"hello")
    assert shard_key(h) == f"cas/{h[:2]}/{h}"


def test_put_get_roundtrip(store):
    data = b"trajectory artifact payload"
    h = store.put(data)
    assert h == content_hash(data)
    assert store.has(h)
    assert store.get(h) == data
    assert store.path_for(h).is_file()
    assert store.path_for(h) == store.root / f"cas/{h[:2]}/{h}"


def test_put_is_idempotent(store):
    data = b"same bytes twice"
    h1 = store.put(data)
    h2 = store.put(data)
    assert h1 == h2
    assert store.get(h1) == data


def test_get_missing_raises(store):
    h = content_hash(b"absent")
    with pytest.raises(CASNotFoundError):
        store.get(h)
    assert not store.has(h)


def test_get_detects_tamper(store):
    data = b"honest bytes"
    h = store.put(data)
    path = store.path_for(h)
    path.write_bytes(b"tampered")
    with pytest.raises(CASIntegrityError):
        store.get(h)


def test_normalize_content_hash_rejects_bad():
    with pytest.raises(CASError):
        normalize_content_hash("not-a-hash")
    with pytest.raises(CASError):
        normalize_content_hash("ab")


def test_uri_for_is_portable_hash_only(store):
    h = store.put(b"x")
    assert store.uri_for(h) == f"cas://{h}"


def test_rehydrate_artifacts_require_all(store):
    h1 = store.put(b"one")
    h2 = content_hash(b"two-missing")
    manifest = [
        {"logical_path": "a.bin", "content_hash": h1},
        {"logical_path": "b.bin", "content_hash": h2},
    ]
    with pytest.raises(CASNotFoundError):
        rehydrate_artifacts(store, manifest, require_all=True)

    partial = rehydrate_artifacts(store, manifest, require_all=False)
    assert list(partial.keys()) == [h1]
    assert partial[h1] == b"one"


def test_rehydrate_full(store):
    h1 = store.put(b"alpha")
    h2 = store.put(b"beta")
    got = rehydrate_artifacts(
        store,
        [
            {"content_hash": h1, "logical_path": "a"},
            {"content_hash": h2, "logical_path": "b"},
        ],
    )
    assert got[h1] == b"alpha"
    assert got[h2] == b"beta"


def test_cas_protocol_runtime_check(store):
    from trajectory_ir.storage.cas import CAS

    assert isinstance(store, CAS)


def test_put_creates_sharded_dirs(store):
    h = store.put(os.urandom(32))
    assert (store.root / "cas" / h[:2]).is_dir()


def test_sweep_stale_temp_files_only(cas_root):
    h = content_hash(b"sweep-me")
    shard = cas_root / "cas" / h[:2]
    shard.mkdir(parents=True)

    stale = shard / f".{h}.orphaned"
    stale.write_bytes(b"partial")
    old = time.time() - 90000
    os.utime(stale, (old, old))

    fresh_h = content_hash(b"keep-me-fresh")
    fresh_dir = cas_root / "cas" / fresh_h[:2]
    fresh_dir.mkdir(parents=True, exist_ok=True)
    fresh = fresh_dir / f".{fresh_h}.inflight"
    fresh.write_bytes(b"still writing")

    # Unrelated multi-dot hidden file at root must not be touched.
    decoy = cas_root / ".env.local"
    decoy.write_text("SECRET=1", encoding="utf-8")
    os.utime(decoy, (old, old))

    # Default construct must not sweep (shared-root safe).
    store = FileSystemCAS(cas_root)
    assert stale.exists()

    store.sweep_stale_temp_files()
    kept = store.put(b"real-object")

    assert not stale.exists()
    assert fresh.exists()
    assert decoy.exists()
    assert store.path_for(kept).is_file()


def test_constructor_opt_in_sweep(cas_root):
    h = content_hash(b"opt-in-sweep")
    shard = cas_root / "cas" / h[:2]
    shard.mkdir(parents=True)
    stale = shard / f".{h}.orphaned"
    stale.write_bytes(b"partial")
    old = time.time() - 90000
    os.utime(stale, (old, old))

    FileSystemCAS(cas_root, sweep_stale_temps=True)
    assert not stale.exists()


def test_sweep_noop_when_cas_tree_missing(tmp_path):
    root = tmp_path / "empty-root"
    store = FileSystemCAS(root)
    store.sweep_stale_temp_files()
    assert store.root.is_dir()
    assert not (store.root / "cas").exists()


def test_put_concurrent_same_bytes_is_idempotent(store):
    def run_round() -> None:
        data = os.urandom(200_000)
        expected = content_hash(data)
        barrier = threading.Barrier(8)
        results: list[str] = []
        errors: list[BaseException] = []
        lock = threading.Lock()

        def worker() -> None:
            barrier.wait()
            try:
                got = store.put(data)
                with lock:
                    results.append(got)
            except BaseException as exc:
                with lock:
                    errors.append(exc)

        threads = [threading.Thread(target=worker) for _ in range(8)]
        for t in threads:
            t.start()
        for t in threads:
            t.join()

        assert errors == []
        assert results == [expected] * 8
        assert store.get(expected) == data
        shard = store.path_for(expected).parent
        assert list(shard.glob(f".{expected}.*")) == []

    for _ in range(3):
        run_round()


def test_put_replace_race_retries_read_and_cleans_temp(store, monkeypatch):
    data = b"concurrent cas payload"
    expected = content_hash(data)
    dest = store.path_for(expected)

    def racing_replace(_src: str, dst: os.PathLike[str] | str) -> None:
        Path(dst).write_bytes(data)
        raise PermissionError(13, "Access is denied")

    orig_read_bytes = Path.read_bytes
    calls = 0

    def flaky_read_bytes(self: Path) -> bytes:
        nonlocal calls
        if self == dest and calls == 0:
            calls += 1
            raise PermissionError(13, "Sharing violation")
        return orig_read_bytes(self)

    monkeypatch.setattr(os, "replace", racing_replace)
    monkeypatch.setattr(Path, "read_bytes", flaky_read_bytes)

    assert store.put(data) == expected
    assert calls == 1
    assert list(dest.parent.glob(f".{expected}.*")) == []


def test_put_replace_race_rejects_corrupt_destination(store, monkeypatch):
    data = b"expected cas payload"
    expected = content_hash(data)
    dest = store.path_for(expected)

    def racing_replace(_src: str, dst: os.PathLike[str] | str) -> None:
        Path(dst).write_bytes(b"corrupted bytes")
        raise PermissionError(13, "Access is denied")

    monkeypatch.setattr(os, "replace", racing_replace)

    with pytest.raises(CASIntegrityError):
        store.put(data)
    assert list(dest.parent.glob(f".{expected}.*")) == []


def test_put_replace_non_race_error_reraises_without_retry_and_cleans_temp(store, monkeypatch):
    data = b"unwritable target payload"
    expected = content_hash(data)
    dest = store.path_for(expected)
    sleeps: list[float] = []

    def failing_replace(_src: str, _dst: os.PathLike[str] | str) -> None:
        raise PermissionError(13, "Read-only directory")

    monkeypatch.setattr(os, "replace", failing_replace)
    monkeypatch.setattr(time, "sleep", sleeps.append)

    with pytest.raises(PermissionError, match="Read-only directory"):
        store.put(data)
    assert sleeps == []
    assert list(dest.parent.glob(f".{expected}.*")) == []


def test_put_fast_path_retries_transient_read_error(store, monkeypatch):
    data = b"already stored payload"
    expected = store.put(data)
    dest = store.path_for(expected)
    orig_read_bytes = Path.read_bytes
    calls = 0

    def flaky_read_bytes(self: Path) -> bytes:
        nonlocal calls
        if self == dest and calls == 0:
            calls += 1
            raise PermissionError(13, "Sharing violation")
        return orig_read_bytes(self)

    monkeypatch.setattr(Path, "read_bytes", flaky_read_bytes)

    assert store.put(data) == expected
    assert calls == 1
