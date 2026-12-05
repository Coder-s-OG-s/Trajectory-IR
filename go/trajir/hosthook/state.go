package hosthook

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// state is the per-trajectory hook ledger: the next step number, calls
// sealed but not yet recorded, and calls already finished.
type state struct {
	NextStep  int               `json:"next_step"`
	Recording *bool             `json:"recording,omitempty"`
	Pending   map[string]Record `json:"pending"`
	Done      map[string]Record `json:"done"`
}

// fileKey names the state and lock files. The trajectory id comes from
// the host (a session id), so it is hashed and never used as a path.
func fileKey(tenantID, trajectoryID string) string {
	sum := sha256.Sum256([]byte(tenantID + "\x00" + trajectoryID))
	return hex.EncodeToString(sum[:])[:16]
}

func (s Session) statePath() string {
	return filepath.Join(s.WorkDir, "hook_state."+fileKey(s.TenantID, s.TrajectoryID)+".json")
}

func (s Session) lockPath() string {
	return filepath.Join(s.WorkDir, "hook."+fileKey(s.TenantID, s.TrajectoryID)+".lock")
}

func (s Session) loadState() (*state, error) {
	st := &state{NextStep: 1, Pending: map[string]Record{}, Done: map[string]Record{}}
	raw, err := os.ReadFile(s.statePath())
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	// UseNumber keeps stored args exact. As float64, an integer above 2^53
	// would change between the seal and the TOOL_CALL.
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(st); err != nil {
		return nil, fmt.Errorf("hosthook: %s: %w", s.statePath(), err)
	}
	if st.NextStep < 1 {
		st.NextStep = 1
	}
	if st.Pending == nil {
		st.Pending = map[string]Record{}
	}
	if st.Done == nil {
		st.Done = map[string]Record{}
	}
	return st, nil
}

func (s Session) saveState(st *state) error {
	return writeJSONAtomic(s.statePath(), st)
}

func writeJSONAtomic(path string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := renameWithRetry(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// renameWithRetry retries os.Rename briefly on fs.ErrPermission: on Windows,
// replacing a file while a concurrent reader has it open returns Access Denied
// until the reader closes its handle.
func isMissingPath(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func renameWithRetry(src, dst string) error {
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		err := os.Rename(src, dst)
		if err == nil || !errors.Is(err, fs.ErrPermission) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(5 * time.Millisecond)
	}
}
