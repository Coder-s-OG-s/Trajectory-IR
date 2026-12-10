package hosthook_test

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/hosthook"
)

func TestRecordingConfigPrecedence(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	proj := filepath.Join(root, "proj")
	getenv := envMap(map[string]string{"HOME": home, "USERPROFILE": home})

	st, err := hosthook.IsRecordingEnabled(proj, getenv)
	if err != nil || !st.Enabled || st.Scope != "default" {
		t.Fatalf("default = %+v, err=%v", st, err)
	}

	if _, err := hosthook.SetRecording(false, hosthook.RecordOptions{Getenv: getenv}); err != nil {
		t.Fatal(err)
	}
	st, err = hosthook.IsRecordingEnabled(proj, getenv)
	if err != nil || st.Enabled || st.Scope != "user" {
		t.Fatalf("after user stop = %+v, err=%v", st, err)
	}

	if _, err := hosthook.SetRecording(true, hosthook.RecordOptions{ProjectDir: proj, Getenv: getenv}); err != nil {
		t.Fatal(err)
	}
	st, err = hosthook.IsRecordingEnabled(proj, getenv)
	if err != nil || !st.Enabled || st.Scope != "project" {
		t.Fatalf("after project start = %+v, err=%v", st, err)
	}
}

func TestSetRecordingConcurrentNoRace(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	getenv := envMap(map[string]string{"HOME": home, "USERPROFILE": home})

	const workers = 12
	errs := make(chan error, workers*20)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				if _, err := hosthook.SetRecording((w+i)%2 == 0, hosthook.RecordOptions{
					ProjectDir: root,
					Getenv:     getenv,
					Force:      true,
				}); err != nil {
					errs <- err
				}
				if _, err := hosthook.IsRecordingEnabled(root, getenv); err != nil {
					errs <- err
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestSetRecordingBlocksWhilePendingActive(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	getenv := envMap(map[string]string{"HOME": home, "USERPROFILE": home})

	s := hosthook.Session{
		WorkDir:                filepath.Join(root, ".trajir", "runs", "claude"),
		ProjectDir:             root,
		Getenv:                 getenv,
		RespectRecordingConfig: true,
		TenantID:               "local",
		TrajectoryID:           "claude-s1",
		Owner:                  "project",
	}
	if _, err := s.SealBeforeTool("Bash", map[string]any{"command": "echo hi"}, "t1", nil); err != nil {
		t.Fatal(err)
	}

	if _, err := hosthook.SetRecording(false, hosthook.RecordOptions{ProjectDir: root, Getenv: getenv}); err == nil {
		t.Fatal("expected project stop to refuse while a tool call is pending")
	}
	// WorkDir override (TRAJIR_WORK_DIR) must also block stop even on user-wide stop.
	if _, err := hosthook.SetRecording(false, hosthook.RecordOptions{WorkDir: s.WorkDir, Getenv: getenv}); err == nil {
		t.Fatal("expected user stop with WorkDir to refuse while a tool call is pending")
	}
	if _, err := hosthook.SetRecording(false, hosthook.RecordOptions{ProjectDir: root, Getenv: getenv, Force: true}); err != nil {
		t.Fatalf("expected --force stop to succeed, got %v", err)
	}
}

func TestSessionLatchesRecordingState(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	getenv := envMap(map[string]string{"HOME": home, "USERPROFILE": home})

	// Session 1 starts ON -> toggling OFF mid-session must not stop it.
	s1 := hosthook.Session{
		WorkDir:                filepath.Join(root, ".trajir", "runs", "claude"),
		ProjectDir:             root,
		Getenv:                 getenv,
		RespectRecordingConfig: true,
		TenantID:               "local",
		TrajectoryID:           "claude-on",
		Owner:                  "project",
	}
	if on, err := s1.StartSession(); err != nil || !on {
		t.Fatalf("s1 StartSession = %v, %v", on, err)
	}
	if _, err := hosthook.SetRecording(false, hosthook.RecordOptions{Getenv: getenv}); err != nil {
		t.Fatal(err)
	}
	rec, err := s1.SealBeforeTool("Bash", map[string]any{"command": "ls"}, "t1", nil)
	if err != nil || rec.Disabled || !rec.Sealed {
		t.Fatalf("s1 SealBeforeTool = %+v, %v", rec, err)
	}
	if _, err := s1.RecordToolResult("t1", "ok"); err != nil {
		t.Fatalf("s1 RecordToolResult = %v", err)
	}

	// Session 2 starts OFF -> toggling ON mid-session must not turn it on.
	s2 := hosthook.Session{
		WorkDir:                filepath.Join(root, ".trajir", "runs", "codex"),
		ProjectDir:             root,
		Getenv:                 getenv,
		RespectRecordingConfig: true,
		TenantID:               "local",
		TrajectoryID:           "codex-off",
		Owner:                  "project",
	}
	if on, err := s2.StartSession(); err != nil || on {
		t.Fatalf("s2 StartSession = %v, %v", on, err)
	}
	if _, err := hosthook.SetRecording(true, hosthook.RecordOptions{Getenv: getenv}); err != nil {
		t.Fatal(err)
	}
	rec2, err := s2.SealBeforeTool("Bash", map[string]any{"command": "ls"}, "t2", nil)
	if err != nil || !rec2.Disabled || rec2.Sealed {
		t.Fatalf("s2 SealBeforeTool = %+v, %v", rec2, err)
	}
	if _, err := s2.RecordToolResult("t2", "ok"); err != nil {
		t.Fatalf("s2 RecordToolResult should not return ErrNoSeal: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s2.WorkDir, "nodes.sqlite")); !os.IsNotExist(err) {
		t.Fatalf("disabled session wrote nodes.sqlite: %v", err)
	}
}

func TestSessionWithoutOptInIgnoresAmbientConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if _, err := hosthook.SetRecording(false, hosthook.RecordOptions{Getenv: os.Getenv}); err != nil {
		t.Fatal(err)
	}

	// Default library Session (RespectRecordingConfig=false) must ignore ambient ~/.trajir/recording.json.
	s := hosthook.Session{
		WorkDir:      filepath.Join(t.TempDir(), "wd"),
		TenantID:     "local",
		TrajectoryID: "lib-s1",
	}
	rec, err := s.SealBeforeTool("Bash", map[string]any{"command": "ls"}, "t1", nil)
	if err != nil || rec.Disabled || !rec.Sealed {
		t.Fatalf("library session affected by ambient toggle: %+v, err=%v", rec, err)
	}
}

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}
