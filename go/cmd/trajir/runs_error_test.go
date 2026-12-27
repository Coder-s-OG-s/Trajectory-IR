package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeRunLog(t *testing.T, project, host string, content []byte) string {
	t.Helper()
	dir := filepath.Join(project, ".trajir", "runs", host)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "nodes.sqlite")
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func recordClaudeStep(h *harness) {
	h.t.Helper()
	in := map[string]any{"command": "x"}
	h.mustRun(claudeEvent(h, "t1", "Bash", in, nil), "hook", "pre", "--host", "claude")
	h.mustRun(claudeEvent(h, "t1", "Bash", in, map[string]any{"tool_response": "ok"}), "hook", "post", "--host", "claude")
}

func TestRunsCorruptLogFails(t *testing.T) {
	h := newHarness(t)
	path := writeRunLog(t, h.project, "claude", []byte("this is not a sqlite database"))
	code, out, errOut := h.run("", "runs", "--project", h.project)
	if code == 0 {
		t.Fatalf("corrupt log exited 0, stdout %q stderr %q", out, errOut)
	}
	if strings.Contains(out, "no runs recorded yet") {
		t.Fatalf("corrupt log reported as empty: stdout %q", out)
	}
	if !strings.Contains(errOut, "trajir runs:") || !strings.Contains(errOut, path) {
		t.Fatalf("stderr %q does not name the unreadable log %s", errOut, path)
	}
}

func TestRunsCorruptLogFailsForExplicitHost(t *testing.T) {
	h := newHarness(t)
	writeRunLog(t, h.project, "claude", []byte("this is not a sqlite database"))
	for _, args := range [][]string{
		{"runs", "--project", h.project, "--host", "claude"},
		{"runs", "--work-dir", filepath.Join(h.project, ".trajir", "runs", "claude")},
	} {
		code, out, errOut := h.run("", args...)
		if code == 0 || strings.Contains(out, "no runs recorded yet") || !strings.Contains(errOut, "trajir runs:") {
			t.Fatalf("%v: exit %d stdout %q stderr %q", args, code, out, errOut)
		}
	}
}

func TestRunsUnreadableLogFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file mode bits do not make a file unreadable on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root can read files with mode 000")
	}
	h := newHarness(t)
	recordClaudeStep(h)
	path := filepath.Join(h.project, ".trajir", "runs", "claude", "nodes.sqlite")
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	code, out, errOut := h.run("", "runs", "--project", h.project)
	if code == 0 || strings.Contains(out, "no runs recorded yet") || !strings.Contains(errOut, "trajir runs:") {
		t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
	}
}

func TestRunsCorruptLogDoesNotHideOtherHosts(t *testing.T) {
	h := newHarness(t)
	recordClaudeStep(h)
	writeRunLog(t, h.project, "codex", []byte("this is not a sqlite database"))
	code, out, errOut := h.run("", "runs", "--project", h.project)
	if code == 0 {
		t.Fatalf("exit 0 with a corrupt log, stdout %q", out)
	}
	if !strings.Contains(out, "claude-abc123") {
		t.Fatalf("healthy host not listed: stdout %q", out)
	}
	if !strings.Contains(errOut, "codex") {
		t.Fatalf("stderr %q does not name the corrupt codex log", errOut)
	}
}

func TestRunsMissingLogIsEmpty(t *testing.T) {
	h := newHarness(t)
	if err := os.MkdirAll(filepath.Join(h.project, ".trajir", "runs", "claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"runs", "--project", h.project},
		{"runs", "--project", h.project, "--host", "claude"},
		{"runs", "--project", h.project, "--host", "codex"},
		{"runs", "--work-dir", filepath.Join(h.project, "does-not-exist")},
	} {
		code, out, errOut := h.run("", args...)
		if code != 0 || !strings.Contains(out, "no runs recorded yet") {
			t.Fatalf("%v: exit %d stdout %q stderr %q", args, code, out, errOut)
		}
	}
}

func TestRunsValidLogStillLists(t *testing.T) {
	h := newHarness(t)
	recordClaudeStep(h)
	code, out, errOut := h.run("", "runs", "--project", h.project)
	if code != 0 || !strings.Contains(out, "claude-abc123") || errOut != "" {
		t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
	}
}

// A stray regular file in .trajir/runs/, such as .DS_Store, makes the stat of
// <file>/nodes.sqlite fail with ENOTDIR. That is "no log here", not an error.
func TestRunsStrayFileInRunsDirIsSkipped(t *testing.T) {
	h := newHarness(t)
	runs := filepath.Join(h.project, ".trajir", "runs")
	if err := os.MkdirAll(runs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runs, ".DS_Store"), []byte("stray"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"runs", "--project", h.project},
		{"runs", "--project", h.project, "--host", ".DS_Store"},
		{"runs", "--work-dir", filepath.Join(runs, ".DS_Store")},
	} {
		code, out, errOut := h.run("", args...)
		if code != 0 || !strings.Contains(out, "no runs recorded yet") || errOut != "" {
			t.Fatalf("%v: exit %d stdout %q stderr %q", args, code, out, errOut)
		}
	}

	recordClaudeStep(h)
	code, out, errOut := h.run("", "runs", "--project", h.project)
	if code != 0 || !strings.Contains(out, "claude-abc123") || strings.Contains(out, "no runs recorded yet") || errOut != "" {
		t.Fatalf("with valid run: exit %d stdout %q stderr %q", code, out, errOut)
	}
}
