import contextlib
import json
import sqlite3
import threading
from typing import Any

from trajectory_ir.runtime.nodes import Node


class SlotConflictError(ValueError):
    """Raised when a different payload is written to an occupied (trajectory, step,
    seq, kind) slot."""


class NodeNotStoredError(RuntimeError):
    """Raised when an append does not leave this node in the slot."""


def reject_same_batch_slot(seen: dict[tuple[Any, ...], str], node: Node) -> None:
    """Raise when this batch already holds a different payload for the slot.

    The check runs before the insert. Postgres aborts the transaction on a
    unique violation, and a lookup after that rollback cannot see the first
    row of this batch.
    """
    slot = (node.tenant_id, node.trajectory_id, node.step_n, node.seq, node.kind)
    prior = seen.get(slot)
    if prior is not None and prior != node.id:
        raise SlotConflictError(
            f"slot conflict trajectory={node.trajectory_id!r} step={node.step_n} "
            f"seq={node.seq} kind={node.kind!r}: different payload already stored"
        )
    seen[slot] = node.id


def _page_bounds(limit: int | None, offset: int) -> tuple[int | None, int]:
    if isinstance(limit, bool) or (limit is not None and not isinstance(limit, int)):
        raise ValueError("limit must be a non-negative integer")
    if isinstance(offset, bool) or not isinstance(offset, int):
        raise ValueError("offset must be a non-negative integer")
    if limit is not None and limit < 0:
        raise ValueError("limit must be a non-negative integer")
    if offset < 0:
        raise ValueError("offset must be a non-negative integer")
    return limit, offset


class NodeLog:
    """Append-only, content-addressed node log backed by SQLite.

    Appends are idempotent: replaying an append for a node whose id already
    exists is a no-op (`INSERT OR IGNORE`). This is what makes DBOS's
    workflow replay safe to layer on top of -- re-running an already-appended
    step produces the same node id and is silently absorbed instead of
    duplicating history, so there is no separate "seal" operation needed.

    Concurrent writers are serialized with a lock and ``BEGIN IMMEDIATE`` so
    the block-and-gate claim path cannot double-run a non-idempotent tool.
    """

    def __init__(self, db_path: str):
        # check_same_thread=False: the durable backend replays a crashed
        # workflow on its own recovery thread, so the log must be writable from a
        # thread other than the one that opened it. Access is serialized via
        # self._lock; only one thread mutates the connection at a time.
        self._lock = threading.RLock()
        self._conn = sqlite3.connect(db_path, check_same_thread=False)
        mode = self._conn.execute("PRAGMA journal_mode").fetchone()[0]
        if mode not in ("wal", "memory"):
            self._conn.execute("PRAGMA journal_mode=WAL")
        self._conn.execute(
            """
            CREATE TABLE IF NOT EXISTS nodes (
                id TEXT PRIMARY KEY,
                trajectory_id TEXT NOT NULL,
                tenant_id TEXT NOT NULL,
                step_n INTEGER,
                seq INTEGER NOT NULL,
                kind TEXT NOT NULL,
                payload_json TEXT NOT NULL,
                ts REAL NOT NULL
            )
            """,
        )
        # Logical slot uniqueness per tenant: same content id is still
        # INSERT OR IGNORE; a different payload at the same slot is rejected.
        self._conn.execute(
            """
            CREATE UNIQUE INDEX IF NOT EXISTS idx_nodes_slot
            ON nodes (tenant_id, trajectory_id, IFNULL(step_n, -1), seq, kind)
            """,
        )
        self._conn.execute(
            """
            CREATE INDEX IF NOT EXISTS idx_nodes_traj_tenant
            ON nodes (trajectory_id, tenant_id)
            """,
        )
        self._conn.commit()

    def append(
        self,
        kind: str,
        step_n: int | None,
        payload: dict,
        trajectory_id: str,
        tenant_id: str,
        seq: int,
    ) -> Node:
        node = Node(
            kind=kind,
            trajectory_id=trajectory_id,
            tenant_id=tenant_id,
            step_n=step_n,
            seq=seq,
            payload=payload,
        )
        with self._lock:
            try:
                self._insert_open(node)
                self._conn.commit()
            except Exception:
                self._conn.rollback()
                raise
        return node

    def append_many(
        self,
        rows: list[tuple[str, int | None, dict, str, str, int]],
    ) -> None:
        """Store every row in one transaction. A failure rolls the batch back.

        Two different payloads for one slot in this batch raise
        SlotConflictError before the insert, and nothing from the batch
        is kept.
        """
        seen: dict[tuple[Any, ...], str] = {}
        with self._lock:
            try:
                for kind, step_n, payload, trajectory_id, tenant_id, seq in rows:
                    node = Node(
                        kind=kind,
                        trajectory_id=trajectory_id,
                        tenant_id=tenant_id,
                        step_n=step_n,
                        seq=seq,
                        payload=payload,
                    )
                    reject_same_batch_slot(seen, node)
                    self._insert_open(node)
                self._conn.commit()
            except Exception:
                self._conn.rollback()
                raise

    def _insert_open(self, node: Node) -> None:
        self._conn.execute(
            "INSERT OR IGNORE INTO nodes "
            "(id, trajectory_id, tenant_id, step_n, seq, kind, payload_json, ts) "
            "VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
            (
                node.id,
                node.trajectory_id,
                node.tenant_id,
                node.step_n,
                node.seq,
                node.kind,
                json.dumps(node.payload),
                node.ts,
            ),
        )
        # INSERT OR IGNORE also swallows unique-slot conflicts. Detect a
        # different payload occupying this logical slot and fail closed.
        cur = self._conn.execute(
            "SELECT id FROM nodes WHERE tenant_id = ? AND trajectory_id = ? "
            "AND IFNULL(step_n, -1) = IFNULL(?, -1) AND seq = ? AND kind = ?",
            (node.tenant_id, node.trajectory_id, node.step_n, node.seq, node.kind),
        )
        row = cur.fetchone()
        if row is None or row[0] != node.id:
            if row is not None:
                raise SlotConflictError(
                    f"slot conflict trajectory={node.trajectory_id!r} step={node.step_n} "
                    f"seq={node.seq} kind={node.kind!r}: different payload already stored"
                )
            raise NodeNotStoredError(
                f"node not stored trajectory={node.trajectory_id!r} step={node.step_n} "
                f"seq={node.seq} kind={node.kind!r}"
            )

    def claim_tool_call(
        self,
        step_n: int,
        payload: dict,
        trajectory_id: str,
        tenant_id: str,
        seq: int,
    ) -> bool:
        """Atomically claim a TOOL_CALL slot.

        Returns True if this caller inserted the TOOL_CALL (may run the tool).
        Returns False if a TOOL_CALL already occupied this (trajectory, step, seq).
        """
        node = Node(
            kind="TOOL_CALL",
            trajectory_id=trajectory_id,
            tenant_id=tenant_id,
            step_n=step_n,
            seq=seq,
            payload=payload,
        )
        with self._lock:
            try:
                self._conn.execute("BEGIN IMMEDIATE")
                cur = self._conn.execute(
                    "SELECT 1 FROM nodes WHERE tenant_id = ? AND trajectory_id = ? "
                    "AND step_n = ? AND kind = ? AND seq = ? LIMIT 1",
                    (tenant_id, trajectory_id, step_n, "TOOL_CALL", seq),
                )
                if cur.fetchone() is not None:
                    self._conn.execute("COMMIT")
                    return False
                self._conn.execute(
                    "INSERT INTO nodes "
                    "(id, trajectory_id, tenant_id, step_n, seq, kind, payload_json, ts) "
                    "VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
                    (
                        node.id,
                        node.trajectory_id,
                        node.tenant_id,
                        node.step_n,
                        node.seq,
                        node.kind,
                        json.dumps(node.payload),
                        node.ts,
                    ),
                )
                self._conn.execute("COMMIT")
                return True
            except sqlite3.IntegrityError:
                self._conn.execute("ROLLBACK")
                return False
            except Exception:
                with contextlib.suppress(sqlite3.Error):
                    self._conn.execute("ROLLBACK")
                raise

    def has(
        self,
        trajectory_id: str,
        tenant_id: str,
        step_n: int,
        kind: str,
        seq: int | None = None,
    ) -> bool:
        """Does a node of `kind` exist for this trajectory/step scoped to `tenant_id`?

        `tenant_id` is required to enforce multi-tenant isolation. Callers that
        genuinely need cross-tenant existence checks (e.g., administrative or
        diagnostic tools) must use `has_all_tenants` explicitly instead.

        `seq` narrows the question to one exact node slot. Without it, a step
        containing several tool calls cannot distinguish them: one completed
        call's TOOL_RESULT would answer for a different, interrupted call. Left
        as None the query is unscoped, which is the right question for
        step-level kinds (DECISION, COMMIT_STEP) that occur at most once.
        """
        if not tenant_id:
            raise ValueError("tenant_id must be a non-empty string")
        return self._has(trajectory_id, tenant_id=tenant_id, step_n=step_n, kind=kind, seq=seq)

    def has_all_tenants(
        self,
        trajectory_id: str,
        step_n: int,
        kind: str,
        seq: int | None = None,
    ) -> bool:
        """Does a node of `kind` exist for this trajectory/step across any tenant?

        This bypasses tenant isolation and should only be used for administrative
        diagnostics or debugging tools, not standard execution paths.
        """
        return self._has(trajectory_id, tenant_id=None, step_n=step_n, kind=kind, seq=seq)

    def _has(
        self,
        trajectory_id: str,
        *,
        tenant_id: str | None,
        step_n: int,
        kind: str,
        seq: int | None,
    ) -> bool:
        sql = "SELECT 1 FROM nodes WHERE trajectory_id = ? AND step_n = ? AND kind = ?"
        params: list[object] = [trajectory_id, step_n, kind]
        if tenant_id is not None:
            sql += " AND tenant_id = ?"
            params.append(tenant_id)
        if seq is not None:
            sql += " AND seq = ?"
            params.append(seq)
        with self._lock:
            cur = self._conn.execute(sql + " LIMIT 1", params)
            return cur.fetchone() is not None

    def count(self, node_id: str) -> int:
        with self._lock:
            cur = self._conn.execute("SELECT COUNT(*) FROM nodes WHERE id = ?", (node_id,))
            return int(cur.fetchone()[0])

    def has_trajectory(self, trajectory_id: str, *, tenant_id: str) -> bool:
        """True when this tenant has any node on the trajectory."""
        if not tenant_id:
            raise ValueError("tenant_id must be a non-empty string")
        with self._lock:
            cur = self._conn.execute(
                "SELECT 1 FROM nodes WHERE trajectory_id = ? AND tenant_id = ? LIMIT 1",
                (trajectory_id, tenant_id),
            )
            return cur.fetchone() is not None

    def get_kind_payload(
        self,
        trajectory_id: str,
        tenant_id: str,
        step_n: int,
        kind: str,
    ) -> dict | None:
        """Payload of the lowest-seq node of ``kind`` at ``step_n``, or None."""
        if not tenant_id:
            raise ValueError("tenant_id must be a non-empty string")
        if not kind:
            raise ValueError("kind must be a non-empty string")
        with self._lock:
            cur = self._conn.execute(
                "SELECT payload_json FROM nodes WHERE trajectory_id = ? AND tenant_id = ? "
                "AND step_n = ? AND kind = ? ORDER BY seq LIMIT 1",
                (trajectory_id, tenant_id, step_n, kind),
            )
            row = cur.fetchone()
        return json.loads(row[0]) if row is not None else None

    def get_node_payload(
        self,
        trajectory_id: str,
        tenant_id: str,
        step_n: int | None,
        seq: int,
        kind: str,
    ) -> dict | None:
        """Payload of the node at one logical slot, or None when the slot is empty.

        A point lookup on ``idx_nodes_slot``. The resume gate uses it instead
        of ``list_nodes``, which reads and decodes the whole trajectory.
        """
        if not tenant_id:
            raise ValueError("tenant_id must be a non-empty string")
        with self._lock:
            cur = self._conn.execute(
                "SELECT payload_json FROM nodes WHERE tenant_id = ? AND trajectory_id = ? "
                "AND IFNULL(step_n, -1) = IFNULL(?, -1) AND seq = ? AND kind = ? LIMIT 1",
                (tenant_id, trajectory_id, step_n, seq, kind),
            )
            row = cur.fetchone()
        return json.loads(row[0]) if row is not None else None

    def list_nodes(
        self,
        trajectory_id: str,
        *,
        tenant_id: str,
        limit: int | None = None,
        offset: int = 0,
    ) -> list[dict[str, Any]]:
        """Return stored nodes for a trajectory ordered by step then seq.

        ``tenant_id`` is required so this method always enforces tenant
        isolation at the read path. Callers that genuinely need rows across
        tenants (e.g. ``export_tir``'s own mixed-tenant check) must use
        ``list_nodes_all_tenants`` explicitly instead.

        ``limit`` and ``offset`` page that order. Omit ``limit`` to read the
        whole trajectory.
        """
        if not tenant_id:
            raise ValueError("tenant_id must be a non-empty string")
        limit, offset = _page_bounds(limit, offset)
        return self._list_nodes(trajectory_id, tenant_id=tenant_id, limit=limit, offset=offset)

    def list_step_nodes(
        self, trajectory_id: str, step_n: int, *, tenant_id: str
    ) -> list[dict[str, Any]]:
        """Return one step for one tenant in sequence order."""
        if not tenant_id:
            raise ValueError("tenant_id must be a non-empty string")
        return self._list_nodes(trajectory_id, tenant_id=tenant_id, step_n=step_n)

    def list_nodes_all_tenants(self, trajectory_id: str) -> list[dict[str, Any]]:
        """Return stored nodes for a trajectory across all tenants.

        This bypasses tenant isolation and should only be used by code that
        performs its own tenant-scoping check on the result, such as
        ``export_tir`` detecting a trajectory with mixed ``tenant_id`` values.
        """
        return self._list_nodes(trajectory_id, tenant_id=None)

    def _list_nodes(
        self,
        trajectory_id: str,
        *,
        tenant_id: str | None,
        limit: int | None = None,
        offset: int = 0,
        step_n: int | None = None,
    ) -> list[dict[str, Any]]:
        sql = """
            SELECT id, trajectory_id, tenant_id, step_n, seq, kind, payload_json, ts
            FROM nodes
            WHERE trajectory_id = ?
            """
        params: list[object] = [trajectory_id]
        if tenant_id is not None:
            sql += " AND tenant_id = ?"
            params.append(tenant_id)
        if step_n is not None:
            sql += " AND step_n = ?"
            params.append(step_n)
        sql += " ORDER BY COALESCE(step_n, -1), seq"
        if limit is not None:
            sql += " LIMIT ? OFFSET ?"
            params.extend([limit, offset])
        elif offset:
            sql += " LIMIT -1 OFFSET ?"
            params.append(offset)
        with self._lock:
            cur = self._conn.execute(sql, params)
            rows: list[dict[str, Any]] = []
            for row in cur.fetchall():
                rows.append(
                    {
                        "id": row[0],
                        "trajectory_id": row[1],
                        "tenant_id": row[2],
                        "step_n": row[3],
                        "seq": row[4],
                        "kind": row[5],
                        "payload": json.loads(row[6]),
                        "ts": row[7],
                    }
                )
            return rows

    def close(self):
        with self._lock:
            self._conn.close()

    def __del__(self):
        # Client SDK call sites construct a fresh NodeLog per function call
        # and never close it explicitly. Without this, connections only get
        # released whenever the garbage collector happens to get to them,
        # which over a long running agent session means an unbounded number
        # of open SQLite connections. This is a best-effort backstop, not a
        # substitute for callers using close()/a context manager when they
        # can.
        with contextlib.suppress(Exception):
            self._conn.close()
