"""Local filesystem CAS for the ``local`` deployment profile.

Root directory layout (README section 11.2)::

    <root>/
      cas/
        e3/
          e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855
        ab/
          abcd...

Writes use a temp file in the same directory plus ``os.replace`` so readers
never observe a partial object. Hash is always recomputed on ``get``.
"""

from __future__ import annotations

import contextlib
import os
import re
import tempfile
import time
from pathlib import Path

from trajectory_ir.storage.cas import (
    CASIntegrityError,
    CASNotFoundError,
    content_hash,
    normalize_content_hash,
    shard_key,
)

# put()/CreateTemp use content_hash / ContentHash, which are always lowercase
# hex. Match that writer prefix only so we never touch final objects or other
# hidden files.
_TEMP_NAME_RE = re.compile(r"^\.[0-9a-f]{64}\.")
_DEFAULT_TEMP_MAX_AGE_SECONDS = 86400.0
_REPLACE_READ_ATTEMPTS = 5
_REPLACE_READ_BACKOFF_SECONDS = 0.01


class FileSystemCAS:
    """Filesystem backed content addressed store.

    Args:
        root: Directory that will contain the ``cas/`` tree. Created if missing.
        sweep_stale_temps: When True, run :meth:`sweep_stale_temp_files` once
            after mkdir. Default False so constructing a store against a shared
            root cannot delete another process's in-flight put() temp.
    """

    def __init__(self, root: str | Path, *, sweep_stale_temps: bool = False) -> None:
        self._root = Path(root).resolve()
        self._root.mkdir(parents=True, exist_ok=True)
        if sweep_stale_temps:
            self.sweep_stale_temp_files()

    def sweep_stale_temp_files(
        self, max_age_seconds: float = _DEFAULT_TEMP_MAX_AGE_SECONDS
    ) -> None:
        """Remove orphaned put() temp files under cas/ older than max_age_seconds.

        put() writes with prefix ``.{hash}.`` then os.replace. A hard kill can leave
        those temps behind. Only the cas/ tree is scanned, and only names that match
        the writer prefix, so unrelated hidden files under root are left alone.

        Call explicitly (or pass ``sweep_stale_temps=True`` to the constructor)
        when no concurrent writers are expected against this root.
        """
        cas_root = self._root / "cas"
        if not cas_root.is_dir():
            return
        now = time.time()
        try:
            paths = list(cas_root.rglob("*"))
        except OSError:
            return
        for path in paths:
            try:
                if not path.is_file():
                    continue
                if _TEMP_NAME_RE.match(path.name) is None:
                    continue
                if now - path.stat().st_mtime > max_age_seconds:
                    path.unlink()
            except OSError:
                continue

    @property
    def root(self) -> Path:
        """Absolute root directory for this store."""
        return self._root

    def path_for(self, content_hash_hex: str) -> Path:
        """Absolute path for a content hash under this store's root."""
        return self._root / shard_key(content_hash_hex)

    def uri_for(self, content_hash_hex: str) -> str:
        """Stable ``cas://`` URI for thin package artifact refs.

        Format: ``cas://fs/<absolute-root-as-posix>/<shard>/<hash>`` is avoided;
        we use ``cas://<hash>`` plus store context at rehydrate time so packages
        stay portable across machines. Callers that need a file URL can use
        ``path_for(...).as_uri()`` locally.
        """
        h = normalize_content_hash(content_hash_hex)
        return f"cas://{h}"

    def _verify_existing(self, dest: Path, expected_hash: str) -> bool:
        """Read ``dest`` with transient-error retries and verify its SHA-256.

        Returns True when ``dest`` exists with ``expected_hash``, False when
        ``dest`` disappears before it can be read, and raises
        :class:`CASIntegrityError` if bytes mismatch. Re-raises the last
        ``OSError`` if ``dest`` remains unreadable after all attempts.
        """
        last_err: OSError | None = None
        for attempt in range(_REPLACE_READ_ATTEMPTS):
            try:
                existing = dest.read_bytes()
            except FileNotFoundError:
                return False
            except OSError as exc:
                last_err = exc
                if attempt + 1 < _REPLACE_READ_ATTEMPTS:
                    time.sleep(_REPLACE_READ_BACKOFF_SECONDS)
                continue
            if content_hash(existing) != expected_hash:
                raise CASIntegrityError(
                    f"corrupt object at {dest}: stored bytes do not match name {expected_hash}"
                ) from None
            return True
        if last_err is not None:
            raise last_err
        return False

    def put(self, data: bytes) -> str:
        if not isinstance(data, (bytes, bytearray)):
            raise TypeError("put expects bytes")
        data = bytes(data)
        h = content_hash(data)
        dest = self.path_for(h)
        if dest.is_file() and self._verify_existing(dest, h):
            # Idempotent: same hash already present.
            return h

        dest.parent.mkdir(parents=True, exist_ok=True)
        fd, tmp_name = tempfile.mkstemp(prefix=f".{h}.", dir=str(dest.parent))
        replaced = False
        try:
            with os.fdopen(fd, "wb") as tmp:
                tmp.write(data)
                tmp.flush()
                os.fsync(tmp.fileno())
            try:
                os.replace(tmp_name, dest)
                replaced = True
            except OSError:
                # On Windows, os.replace can fail when another writer wins the
                # race or transiently holds the destination open. Match Go
                # cas.go (#286): retry reading dest and verify its hash so we
                # never silently accept a corrupt object.
                try:
                    if self._verify_existing(dest, h):
                        return h
                except OSError:
                    pass
                raise
        finally:
            if not replaced:
                with contextlib.suppress(OSError):
                    os.unlink(tmp_name)
        return h

    def get(self, content_hash_hex: str) -> bytes:
        h = normalize_content_hash(content_hash_hex)
        path = self.path_for(h)
        if not path.is_file():
            raise CASNotFoundError(f"no object for content_hash={h}")
        data = path.read_bytes()
        actual = content_hash(data)
        if actual != h:
            raise CASIntegrityError(
                f"object at {path} failed hash verify: expected {h}, got {actual}"
            )
        return data

    def has(self, content_hash_hex: str) -> bool:
        h = normalize_content_hash(content_hash_hex)
        return self.path_for(h).is_file()
