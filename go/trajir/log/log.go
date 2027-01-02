// Package nodelog provides an append only, content addressed node log on SQLite.
// Behaviour matches pkg/trajectory_ir/runtime/log.py so Go and Python share one IR story.
//
// The import path is trajir/log; the package name is nodelog to avoid clashing with the
// standard library log package at call sites.
package nodelog

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/logerr"
	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/nodes"

	"modernc.org/sqlite"
)

var (
	ErrSlotConflict = logerr.ErrSlotConflict
	ErrNotStored    = logerr.ErrNotStored
	ErrClosed       = logerr.ErrClosed
)

// NodeLog is an append only SQLite log keyed by content addressed node id.
// INSERT OR IGNORE makes replaying the same node a no op, which is what durable
// step replay relies on.
type NodeLog struct {
	db *sql.DB
	mu sync.Mutex
}

// Open creates or opens a SQLite database at path and ensures the schema exists.
func Open(path string) (*NodeLog, error) {
	// _txlock=immediate makes Begin take the write lock up front, as the
	// Python log does with BEGIN IMMEDIATE. A deferred transaction that reads
	// and then writes cannot wait for another process: SQLite returns
	// SQLITE_BUSY at once and ignores the busy timeout.
	db, err := sql.Open("sqlite", path+"?_busy_timeout=5000&_txlock=immediate")
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// One connection is enough for the local profile and keeps write order simple.
	db.SetMaxOpenConns(1)

	if err := setWAL(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("set wal: %w", err)
	}

	schema := `
CREATE TABLE IF NOT EXISTS nodes (
    id TEXT PRIMARY KEY,
    trajectory_id TEXT NOT NULL,
    tenant_id TEXT NOT NULL,
    step_n INTEGER,
    seq INTEGER NOT NULL,
    kind TEXT NOT NULL,
    payload_json TEXT NOT NULL,
    ts REAL NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_nodes_slot
ON nodes (tenant_id, trajectory_id, IFNULL(step_n, -1), seq, kind);
CREATE INDEX IF NOT EXISTS idx_nodes_traj_tenant
ON nodes (trajectory_id, tenant_id);
`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}

	return &NodeLog{db: db}, nil
}

// walWait bounds how long Open retries switching a new file to WAL.
const walWait = 5 * time.Second

// setWAL switches the database to WAL. When two processes open a new file
// at the same moment, both try to switch it and SQLite answers one of them
// SQLITE_BUSY without waiting, so that is retried. The mode is stored in the
// file, so the retry finds it already set.
func setWAL(db *sql.DB) error {
	deadline := time.Now().Add(walWait)
	for {
		_, err := db.Exec(`PRAGMA journal_mode=WAL;`)
		if err == nil || !isBusy(err) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func isBusy(err error) bool {
	var sqliteErr *sqlite.Error
	// SQLITE_BUSY is 5. Extended codes keep it in the low byte.
	return errors.As(err, &sqliteErr) && sqliteErr.Code()&0xff == 5
}

// AppendItem is one node for AppendMany.
type AppendItem struct {
	Kind         string
	StepN        *int
	Payload      map[string]any
	TrajectoryID string
	TenantID     string
	Seq          int
}

type rowQuery interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
}

// Append builds a node via trajir/nodes and stores it. Same content id is
// ignored (idempotent replay). Different payload at the same logical slot
// returns ErrSlotConflict. A missed insert returns ErrNotStored.
func (l *NodeLog) Append(
	kind string,
	stepN *int,
	payload map[string]any,
	trajectoryID, tenantID string,
	seq int,
) (*nodes.Node, error) {
	n, payloadJSON, step, err := prepareNode(kind, stepN, payload, trajectoryID, tenantID, seq)
	if err != nil {
		return nil, err
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.db == nil {
		return nil, ErrClosed
	}
	if err := insertNode(l.db, n, payloadJSON, step); err != nil {
		return nil, err
	}
	return n, nil
}

// AppendMany stores every item in one transaction. If any item fails, the
// whole batch is rolled back.
func (l *NodeLog) AppendMany(items []AppendItem) error {
	if len(items) == 0 {
		return nil
	}
	type ready struct {
		n           *nodes.Node
		payloadJSON []byte
		step        any
	}
	built := make([]ready, 0, len(items))
	for _, it := range items {
		n, payloadJSON, step, err := prepareNode(it.Kind, it.StepN, it.Payload, it.TrajectoryID, it.TenantID, it.Seq)
		if err != nil {
			return err
		}
		built = append(built, ready{n: n, payloadJSON: payloadJSON, step: step})
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.db == nil {
		return ErrClosed
	}
	tx, err := l.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, item := range built {
		if err := insertNode(tx, item.n, item.payloadJSON, item.step); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func prepareNode(
	kind string,
	stepN *int,
	payload map[string]any,
	trajectoryID, tenantID string,
	seq int,
) (*nodes.Node, []byte, any, error) {
	n, err := nodes.NewNode(kind, trajectoryID, tenantID, stepN, seq, payload)
	if err != nil {
		return nil, nil, nil, err
	}
	payloadJSON, err := nodes.MarshalJSON(n.Payload)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("marshal payload: %w", err)
	}
	var step any
	if n.StepN != nil {
		step = *n.StepN
	}
	return n, payloadJSON, step, nil
}

func insertNode(q rowQuery, n *nodes.Node, payloadJSON []byte, step any) error {
	res, err := q.Exec(
		`INSERT OR IGNORE INTO nodes
		 (id, trajectory_id, tenant_id, step_n, seq, kind, payload_json, ts)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		n.ID,
		n.TrajectoryID,
		n.TenantID,
		step,
		n.Seq,
		n.Kind,
		string(payloadJSON),
		n.TS,
	)
	if err != nil {
		return fmt.Errorf("insert node: %w", err)
	}
	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}
	if rowsAffected == 1 {
		return nil
	}
	owner, err := slotOwner(q, n.TenantID, n.TrajectoryID, step, n.Seq, n.Kind)
	if err != nil {
		return fmt.Errorf("slot owner: %w", err)
	}
	if owner == n.ID {
		return nil
	}
	if owner != "" {
		return fmt.Errorf("%w: trajectory=%s step=%v seq=%d kind=%s",
			ErrSlotConflict, n.TrajectoryID, step, n.Seq, n.Kind)
	}
	return fmt.Errorf("%w: trajectory=%s step=%v seq=%d kind=%s",
		ErrNotStored, n.TrajectoryID, step, n.Seq, n.Kind)
}

func slotOwner(q rowQuery, tenantID, trajectoryID string, step any, seq int, kind string) (string, error) {
	var id string
	err := q.QueryRow(
		`SELECT id FROM nodes
		 WHERE tenant_id = ? AND trajectory_id = ?
		   AND IFNULL(step_n, -1) = IFNULL(?, -1)
		   AND seq = ? AND kind = ?`,
		tenantID, trajectoryID, step, seq, kind,
	).Scan(&id)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return id, err
}

// ClaimToolCall atomically inserts a TOOL_CALL at (trajectory, step, seq).
// Returns claimed=true if this caller owns the slot and may run the tool.
// Returns claimed=false if the slot was already taken (block-and-gate).
func (l *NodeLog) ClaimToolCall(
	stepN int,
	payload map[string]any,
	trajectoryID, tenantID string,
	seq int,
) (claimed bool, err error) {
	n, err := nodes.NewNode("TOOL_CALL", trajectoryID, tenantID, &stepN, seq, payload)
	if err != nil {
		return false, err
	}
	payloadJSON, err := nodes.MarshalJSON(n.Payload)
	if err != nil {
		return false, fmt.Errorf("marshal payload: %w", err)
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.db == nil {
		return false, ErrClosed
	}

	tx, err := l.db.Begin()
	if err != nil {
		return false, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	var one int
	qerr := tx.QueryRow(
		`SELECT 1 FROM nodes WHERE tenant_id = ? AND trajectory_id = ? AND step_n = ? AND kind = ? AND seq = ? LIMIT 1`,
		tenantID, trajectoryID, stepN, "TOOL_CALL", seq,
	).Scan(&one)
	if qerr == nil {
		if err = tx.Commit(); err != nil {
			return false, err
		}
		return false, nil
	}
	if qerr != sql.ErrNoRows {
		err = qerr
		return false, err
	}

	_, err = tx.Exec(
		`INSERT INTO nodes
		 (id, trajectory_id, tenant_id, step_n, seq, kind, payload_json, ts)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		n.ID,
		n.TrajectoryID,
		n.TenantID,
		stepN,
		n.Seq,
		n.Kind,
		string(payloadJSON),
		n.TS,
	)
	if err != nil {
		_ = tx.Rollback()
		if isUniqueConstraintError(err) {
			// Unique slot conflict under race: treat as not claimed.
			return false, nil
		}
		return false, fmt.Errorf("sqlite: insert tool_call: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func isUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) {
		// Extended result codes in SQLite:
		// SQLITE_CONSTRAINT_UNIQUE is 2067 (19 | (8 << 8))
		// SQLITE_CONSTRAINT_PRIMARYKEY is 1555 (19 | (6 << 8))
		code := sqliteErr.Code()
		if code == 2067 || code == 1555 {
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint failed") || strings.Contains(msg, "primary key constraint failed")
}

// Has reports whether a node of kind exists for trajectory and step scoped to tenantID.
// When seq is non nil, the match is limited to that sequence slot.
// tenantID must be non-empty; use HasAllTenants for cross-tenant administrative checks.
func (l *NodeLog) Has(trajectoryID, tenantID string, stepN int, kind string, seq *int) (bool, error) {
	if tenantID == "" {
		return false, fmt.Errorf("tenantID must be a non-empty string")
	}
	return l.has(trajectoryID, &tenantID, stepN, kind, seq)
}

// HasAllTenants reports whether a node of kind exists for trajectory and step across any tenant.
// This bypasses tenant isolation and is intended for administrative or diagnostic tools only.
func (l *NodeLog) HasAllTenants(trajectoryID string, stepN int, kind string, seq *int) (bool, error) {
	return l.has(trajectoryID, nil, stepN, kind, seq)
}

func (l *NodeLog) has(trajectoryID string, tenantID *string, stepN int, kind string, seq *int) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.db == nil {
		return false, ErrClosed
	}

	q := `SELECT 1 FROM nodes WHERE trajectory_id = ? AND step_n = ? AND kind = ?`
	args := []any{trajectoryID, stepN, kind}
	if tenantID != nil {
		q += ` AND tenant_id = ?`
		args = append(args, *tenantID)
	}
	if seq != nil {
		q += ` AND seq = ?`
		args = append(args, *seq)
	}
	q += ` LIMIT 1`

	var one int
	err := l.db.QueryRow(q, args...).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// GetNodePayload returns the payload stored at one logical slot. A nil stepN
// is a trajectory-level slot, as in Append. found is false when the slot is
// empty. This is a point lookup on idx_nodes_slot; the resume gate uses it
// instead of ListNodes, which decodes the whole trajectory.
func (l *NodeLog) GetNodePayload(trajectoryID, tenantID string, stepN *int, seq int, kind string) (map[string]any, bool, error) {
	if tenantID == "" {
		return nil, false, fmt.Errorf("tenantID must be a non-empty string")
	}
	var step any
	if stepN != nil {
		step = *stepN
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.db == nil {
		return nil, false, ErrClosed
	}

	var payloadJSON string
	err := l.db.QueryRow(
		`SELECT payload_json FROM nodes WHERE tenant_id = ? AND trajectory_id = ?
		 AND IFNULL(step_n, -1) = IFNULL(?, -1) AND seq = ? AND kind = ? LIMIT 1`,
		tenantID, trajectoryID, step, seq, kind,
	).Scan(&payloadJSON)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	payload, err := nodes.DecodePayloadJSON(payloadJSON)
	if err != nil {
		return nil, false, err
	}
	return payload, true, nil
}

// Count returns how many rows share nodeID (0 or 1 for a healthy log).
func (l *NodeLog) Count(nodeID string) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.db == nil {
		return 0, ErrClosed
	}

	var n int
	err := l.db.QueryRow(`SELECT COUNT(*) FROM nodes WHERE id = ?`, nodeID).Scan(&n)
	return n, err
}

// HasTrajectory reports whether this tenant has any node on the trajectory.
func (l *NodeLog) HasTrajectory(trajectoryID, tenantID string) (bool, error) {
	if tenantID == "" {
		return false, fmt.Errorf("tenantID must be a non-empty string")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.db == nil {
		return false, ErrClosed
	}

	var one int
	err := l.db.QueryRow(
		`SELECT 1 FROM nodes WHERE trajectory_id = ? AND tenant_id = ? LIMIT 1`,
		trajectoryID, tenantID,
	).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// GetKindPayload returns the payload of the lowest-seq node of kind at stepN.
// found is false when that step has no such node.
func (l *NodeLog) GetKindPayload(trajectoryID, tenantID string, stepN int, kind string) (map[string]any, bool, error) {
	if tenantID == "" {
		return nil, false, fmt.Errorf("tenantID must be a non-empty string")
	}
	if kind == "" {
		return nil, false, fmt.Errorf("kind must be a non-empty string")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.db == nil {
		return nil, false, ErrClosed
	}

	var payloadJSON string
	err := l.db.QueryRow(
		`SELECT payload_json FROM nodes
		 WHERE trajectory_id = ? AND tenant_id = ? AND step_n = ? AND kind = ?
		 ORDER BY seq LIMIT 1`,
		trajectoryID, tenantID, stepN, kind,
	).Scan(&payloadJSON)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	payload, err := nodes.DecodePayloadJSON(payloadJSON)
	if err != nil {
		return nil, false, err
	}
	return payload, true, nil
}

// CountByKind returns how many nodes of each kind this tenant has on the trajectory.
func (l *NodeLog) CountByKind(trajectoryID, tenantID string) (map[string]int, error) {
	if tenantID == "" {
		return nil, fmt.Errorf("tenantID must be a non-empty string")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.db == nil {
		return nil, ErrClosed
	}

	rows, err := l.db.Query(
		`SELECT kind, COUNT(*) FROM nodes WHERE trajectory_id = ? AND tenant_id = ? GROUP BY kind`,
		trajectoryID, tenantID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[string]int{}
	for rows.Next() {
		var kind string
		var n int
		if err := rows.Scan(&kind, &n); err != nil {
			return nil, err
		}
		out[kind] = n
	}
	return out, rows.Err()
}

// ListNodes returns nodes for a trajectory scoped to tenantID. tenantID is
// required so this method always enforces tenant isolation at the read path.
// Callers that genuinely need rows across tenants (e.g. tir.Export's own
// mixed-tenant check) must use ListNodesAllTenants explicitly instead.
func (l *NodeLog) ListNodes(trajectoryID, tenantID string) ([]map[string]any, error) {
	if tenantID == "" {
		return nil, fmt.Errorf("tenantID must be a non-empty string")
	}
	return l.listNodes(trajectoryID, &tenantID, nil, nil, 0)
}

// ListNodesPage returns one page of ListNodes. limit and offset follow the
// same step-then-seq order. limit 0 is an empty page.
func (l *NodeLog) ListNodesPage(trajectoryID, tenantID string, limit, offset int) ([]map[string]any, error) {
	if tenantID == "" {
		return nil, fmt.Errorf("tenantID must be a non-empty string")
	}
	if limit < 0 {
		return nil, fmt.Errorf("limit must be a non-negative integer")
	}
	if offset < 0 {
		return nil, fmt.Errorf("offset must be a non-negative integer")
	}
	return l.listNodes(trajectoryID, &tenantID, nil, &limit, offset)
}

// ListNodesAllTenants returns nodes for a trajectory across all tenants.
// This bypasses tenant isolation and should only be used by code that
// performs its own tenant-scoping check on the result, such as tir.Export
// detecting a trajectory with mixed tenant_id values.
func (l *NodeLog) ListNodesAllTenants(trajectoryID string) ([]map[string]any, error) {
	return l.listNodes(trajectoryID, nil, nil, nil, 0)
}

// ListStepNodes returns one step of a trajectory for one tenant, in seq
// order. Hooks use it to report what a step just wrote without reading the
// whole trajectory.
func (l *NodeLog) ListStepNodes(trajectoryID, tenantID string, stepN int) ([]map[string]any, error) {
	if tenantID == "" {
		return nil, fmt.Errorf("tenantID must be a non-empty string")
	}
	return l.listNodes(trajectoryID, &tenantID, &stepN, nil, 0)
}

func (l *NodeLog) listNodes(trajectoryID string, tenantID *string, stepN *int, limit *int, offset int) ([]map[string]any, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.db == nil {
		return nil, ErrClosed
	}

	q := `SELECT id, trajectory_id, tenant_id, step_n, seq, kind, payload_json, ts
	      FROM nodes WHERE trajectory_id = ?`
	args := []any{trajectoryID}
	if tenantID != nil {
		q += ` AND tenant_id = ?`
		args = append(args, *tenantID)
	}
	if stepN != nil {
		q += ` AND step_n = ?`
		args = append(args, *stepN)
	}
	q += ` ORDER BY COALESCE(step_n, -1), seq`
	if limit != nil {
		q += ` LIMIT ? OFFSET ?`
		args = append(args, *limit, offset)
	} else if offset > 0 {
		q += ` LIMIT -1 OFFSET ?`
		args = append(args, offset)
	}

	rows, err := l.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]map[string]any, 0)
	for rows.Next() {
		var (
			id, traj, tenant, kind, payloadJSON string
			stepN                               sql.NullInt64
			seq                                 int
			ts                                  float64
		)
		if err := rows.Scan(&id, &traj, &tenant, &stepN, &seq, &kind, &payloadJSON, &ts); err != nil {
			return nil, err
		}
		payload, err := nodes.DecodePayloadJSON(payloadJSON)
		if err != nil {
			return nil, err
		}
		rec := map[string]any{
			"id":            id,
			"trajectory_id": traj,
			"tenant_id":     tenant,
			"seq":           seq,
			"kind":          kind,
			"payload":       payload,
			"ts":            ts,
		}
		if stepN.Valid {
			rec["step_n"] = int(stepN.Int64)
		} else {
			rec["step_n"] = nil
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// TrajectorySummary is one trajectory in a log: node and DECISION counts and
// the newest node time (Unix seconds).
type TrajectorySummary struct {
	TrajectoryID string  `json:"trajectory_id"`
	TenantID     string  `json:"tenant_id"`
	NodeCount    int     `json:"node_count"`
	SealCount    int     `json:"seal_count"`
	LastTS       float64 `json:"last_ts"`
}

// ListTrajectories lists every trajectory and tenant pair in the log,
// sorted by trajectory then tenant.
func (l *NodeLog) ListTrajectories() ([]TrajectorySummary, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.db == nil {
		return nil, ErrClosed
	}
	rows, err := l.db.Query(`SELECT trajectory_id, tenant_id, COUNT(*),
	        SUM(CASE WHEN kind = 'DECISION' THEN 1 ELSE 0 END), MAX(ts)
	      FROM nodes GROUP BY trajectory_id, tenant_id ORDER BY trajectory_id, tenant_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TrajectorySummary{}
	for rows.Next() {
		var s TrajectorySummary
		if err := rows.Scan(&s.TrajectoryID, &s.TenantID, &s.NodeCount, &s.SealCount, &s.LastTS); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Close releases the database handle.
func (l *NodeLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.db == nil {
		return nil
	}
	err := l.db.Close()
	l.db = nil
	return err
}
