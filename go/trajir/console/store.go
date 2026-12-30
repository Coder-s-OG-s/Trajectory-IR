package console

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

const (
	envDataDir        = "TRAJIR_CONSOLE_DATA"
	trajectoriesDir   = "trajectories"
	defaultFilePerm   = 0o644
	defaultDirPerm    = 0o755
	maxEventLineBytes = 4 << 20
)

// Store is an append-only NDJSON event store keyed by trajectory id.
type Store struct {
	root string
	mu   sync.RWMutex
}

// OpenStore uses TRAJIR_CONSOLE_DATA when root is empty.
func OpenStore(root string) (*Store, error) {
	if strings.TrimSpace(root) == "" {
		root = strings.TrimSpace(os.Getenv(envDataDir))
	}
	if root == "" {
		return nil, fmt.Errorf("console: data dir required (set %s or pass root)", envDataDir)
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("console: resolve data dir: %w", err)
	}
	trajDir := filepath.Join(abs, trajectoriesDir)
	if err := os.MkdirAll(trajDir, defaultDirPerm); err != nil {
		return nil, fmt.Errorf("console: create data dir: %w", err)
	}
	return &Store{root: abs}, nil
}

func (s *Store) Root() string { return s.root }

func trajectoryFileName(trajectoryID string) (string, error) {
	if err := validateTrajectoryID(trajectoryID); err != nil {
		return "", err
	}
	name := trajectoryID + ".ndjson"
	if !filepath.IsLocal(name) {
		return "", fmt.Errorf("%w: trajectory_id must name a local file", ErrInvalidEvent)
	}
	return name, nil
}

// Open the configured data root, then confine event-file operations to its
// trajectories directory. Root methods reject symlinks that escape that root
// even if a path is replaced during resolution.
func (s *Store) openTrajectoryDir() (*os.Root, error) {
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.OpenRoot(trajectoriesDir)
}

// Append validates and appends one event. Creates the trajectory file if needed.
func (s *Store) Append(e Event) error {
	if err := e.Validate(); err != nil {
		return err
	}
	e = s.maybeStageExport(e)
	line, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("console: marshal event: %w", err)
	}
	name, err := trajectoryFileName(e.TrajectoryID)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	dir, err := s.openTrajectoryDir()
	if err != nil {
		return fmt.Errorf("console: open trajectories directory: %w", err)
	}
	defer dir.Close()
	f, err := dir.OpenFile(name, os.O_APPEND|os.O_CREATE|os.O_RDWR, defaultFilePerm)
	if err != nil {
		return fmt.Errorf("console: open %s: %w", name, err)
	}
	defer f.Close()
	// A prior interrupted write may not have left a newline. Keep the original
	// bytes and separate the next event under the same append lock.
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("console: stat %s: %w", name, err)
	}
	if info.Size() > 0 {
		var last [1]byte
		if _, err := f.ReadAt(last[:], info.Size()-1); err != nil {
			return fmt.Errorf("console: read last byte of %s: %w", name, err)
		}
		if last[0] != '\n' {
			line = append([]byte{'\n'}, line...)
		}
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("console: write: %w", err)
	}
	return nil
}

// ListTrajectories returns trajectory ids that have at least one event, sorted.
func (s *Store) ListTrajectories() ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	dir, err := s.openTrajectoryDir()
	if err != nil {
		return nil, fmt.Errorf("console: list: %w", err)
	}
	defer dir.Close()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("console: list: %w", err)
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".ndjson") {
			continue
		}
		id := strings.TrimSuffix(name, ".ndjson")
		if err := validateTrajectoryID(id); err != nil {
			continue
		}
		out = append(out, id)
	}
	sort.Strings(out)
	return out, nil
}

// ReadEvents returns events for a trajectory in file order (append order).
func (s *Store) ReadEvents(trajectoryID string) ([]Event, error) {
	raw, err := s.readEventFile(trajectoryID)
	if err != nil {
		return nil, err
	}
	events, err := parseNDJSON(raw)
	if err != nil {
		return nil, fmt.Errorf("console: %s.ndjson: %w", trajectoryID, err)
	}
	return events, nil
}

func (s *Store) readEventFile(trajectoryID string) ([]byte, error) {
	name, err := trajectoryFileName(trajectoryID)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	dir, err := s.openTrajectoryDir()
	if err != nil {
		return nil, fmt.Errorf("console: open trajectories directory: %w", err)
	}
	defer dir.Close()
	raw, err := dir.ReadFile(name)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, trajectoryID)
		}
		return nil, fmt.Errorf("console: read %s: %w", name, err)
	}
	return raw, nil
}

func parseNDJSON(raw []byte) ([]Event, error) {
	sc := bufio.NewScanner(bytes.NewReader(raw))
	// Events can be large; allow up to 4 MiB per line.
	buf := make([]byte, 0, 64*1024)
	sc.Buffer(buf, maxEventLineBytes)

	var out []Event
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		e, err := ParseEvent(line)
		if err != nil {
			return nil, fmt.Errorf("console: line %d: %w", lineNo, err)
		}
		out = append(out, e)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("console: scan: %w", err)
	}
	return out, nil
}

// recoverNDJSON is only for cross-run observational rollups. Splitting the
// existing file bytes at newline boundaries lets us skip one oversized line
// without a Scanner stopping at its token limit. Strict reads still use
// parseNDJSON. No file contents are rewritten, and empty lines are ignored.
func recoverNDJSON(raw []byte) (events []Event, skipped int) {
	for len(raw) > 0 {
		var line []byte
		line, raw, _ = bytes.Cut(raw, []byte{'\n'})
		// Match Scanner's limit, including the room needed for the delimiter.
		if len(line) >= maxEventLineBytes {
			skipped++
			continue
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		e, err := ParseEvent(line)
		if err != nil {
			skipped++
			continue
		}
		events = append(events, e)
	}
	return events, skipped
}
