package hosthook

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// RecordingConfig stores the idle-time recording toggle for a user or project.
type RecordingConfig struct {
	Enabled   bool   `json:"enabled"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// RecordingStatus reports the effective recording state and where it came from.
type RecordingStatus struct {
	Enabled bool
	Scope   string // "project", "user", or "default"
	Path    string
}

// RecordOptions configures SetRecording.
type RecordOptions struct {
	ProjectDir string
	WorkDir    string // optional TRAJIR_WORK_DIR to inspect for pending calls
	Cwd        string // optional working dir to inspect when stopping user-wide
	Getenv     func(string) string
	Force      bool
}

// UserRecordingConfigPath returns ~/.trajir/recording.json.
func UserRecordingConfigPath(getenv func(string) string) string {
	home := userHomeDir(getenv)
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".trajir", "recording.json")
}

// ProjectRecordingConfigPath returns <projectDir>/.trajir/recording.json.
func ProjectRecordingConfigPath(projectDir string) string {
	if projectDir == "" {
		return ""
	}
	return filepath.Join(projectDir, ".trajir", "recording.json")
}

func readRecordingConfig(path string) (RecordingConfig, bool, error) {
	if path == "" {
		return RecordingConfig{}, false, nil
	}
	raw, err := readFileWithRetry(path)
	if errors.Is(err, fs.ErrNotExist) {
		return RecordingConfig{}, false, nil
	}
	if err != nil {
		return RecordingConfig{}, false, err
	}
	var cfg RecordingConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return RecordingConfig{}, false, fmt.Errorf("hosthook: %s: %w", path, err)
	}
	return cfg, true, nil
}

func readFileWithRetry(path string) ([]byte, error) {
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		raw, err := os.ReadFile(path)
		if err == nil || !errors.Is(err, fs.ErrPermission) || time.Now().After(deadline) {
			return raw, err
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// IsRecordingEnabled resolves the effective recording toggle without locking:
// project config overrides user config, and unset defaults to enabled.
func IsRecordingEnabled(projectDir string, getenv func(string) string) (RecordingStatus, error) {
	if projPath := ProjectRecordingConfigPath(projectDir); projPath != "" {
		cfg, ok, err := readRecordingConfig(projPath)
		if err != nil {
			return RecordingStatus{}, err
		}
		if ok {
			return RecordingStatus{Enabled: cfg.Enabled, Scope: "project", Path: projPath}, nil
		}
	}
	userPath := UserRecordingConfigPath(getenv)
	if userPath != "" {
		cfg, ok, err := readRecordingConfig(userPath)
		if err != nil {
			return RecordingStatus{}, err
		}
		if ok {
			return RecordingStatus{Enabled: cfg.Enabled, Scope: "user", Path: userPath}, nil
		}
	}
	return RecordingStatus{Enabled: true, Scope: "default", Path: userPath}, nil
}

// SetRecording enables or disables recording for future sessions in
// opts.ProjectDir (when non-empty) or user-wide (~/.trajir/recording.json).
// When disabling without opts.Force, it refuses if any inspected session
// has pending tool calls.
func SetRecording(enabled bool, opts RecordOptions) (RecordingStatus, error) {
	if !enabled && !opts.Force {
		var patterns []string
		if opts.WorkDir != "" {
			patterns = append(patterns, filepath.Join(opts.WorkDir, "hook_state.*.json"))
		}
		if opts.ProjectDir != "" {
			patterns = append(patterns, filepath.Join(opts.ProjectDir, ".trajir", "runs", "*", "hook_state.*.json"))
		} else if opts.Cwd != "" {
			patterns = append(patterns, filepath.Join(opts.Cwd, ".trajir", "runs", "*", "hook_state.*.json"))
		}
		if pendingFile, err := findPendingSession(patterns...); err != nil {
			return RecordingStatus{}, err
		} else if pendingFile != "" {
			return RecordingStatus{}, fmt.Errorf("cannot stop recording while a tool call is pending in %s (re-run with --force to override)", pendingFile)
		}
	}

	var cfgPath, lockPath, scope string
	if opts.ProjectDir != "" {
		if err := ensureDotTrajir(opts.ProjectDir); err != nil {
			return RecordingStatus{}, err
		}
		cfgPath = ProjectRecordingConfigPath(opts.ProjectDir)
		lockPath = filepath.Join(opts.ProjectDir, ".trajir", "recording.lock")
		scope = "project"
	} else {
		userPath := UserRecordingConfigPath(opts.Getenv)
		if userPath == "" {
			return RecordingStatus{}, fmt.Errorf("hosthook: cannot determine user home directory")
		}
		dot := filepath.Dir(userPath)
		if err := os.MkdirAll(dot, 0o700); err != nil {
			return RecordingStatus{}, err
		}
		cfgPath = userPath
		lockPath = filepath.Join(dot, "recording.lock")
		scope = "user"
	}

	release, err := acquireLock(lockPath, lockWait)
	if err != nil {
		return RecordingStatus{}, err
	}
	defer release()

	cfg := RecordingConfig{
		Enabled:   enabled,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if err := writeJSONAtomic(cfgPath, cfg); err != nil {
		return RecordingStatus{}, err
	}
	return RecordingStatus{Enabled: enabled, Scope: scope, Path: cfgPath}, nil
}

func findPendingSession(patterns ...string) (string, error) {
	for _, pat := range patterns {
		matches, err := filepath.Glob(pat)
		if err != nil {
			return "", err
		}
		for _, p := range matches {
			raw, err := readFileWithRetry(p)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return "", err
			}
			var st state
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.UseNumber()
			if err := dec.Decode(&st); err != nil {
				continue
			}
			if len(st.Pending) > 0 {
				return p, nil
			}
		}
	}
	return "", nil
}
