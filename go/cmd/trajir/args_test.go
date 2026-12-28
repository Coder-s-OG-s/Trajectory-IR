package main

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// recordedSession records one Claude tool call in the harness project and
// returns the trajectory id.
func recordedSession(t *testing.T, h *harness) string {
	t.Helper()
	in := map[string]any{"command": "x"}
	h.mustRun(claudeEvent(h, "t1", "Bash", in, nil), "hook", "pre", "--host", "claude")
	h.mustRun(claudeEvent(h, "t1", "Bash", in, map[string]any{"tool_response": "ok"}), "hook", "post", "--host", "claude")
	return "claude-abc123"
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestExportRejectsPositionalOutput(t *testing.T) {
	h := newHarness(t)
	traj := recordedSession(t, h)
	cwd := t.TempDir()
	t.Chdir(cwd)

	cases := [][]string{
		{"export", "--project", h.project, "--host", "claude", "--trajectory", traj, "out2.tir"},
		{"export", "out2.tir", "--project", h.project, "--host", "claude", "--trajectory", traj},
		{"export", "--project", h.project, "--host", "claude", "--trajectory", traj, "--", "out2.tir"},
		{"export", "--project", h.project, "--host", "claude", "--trajectory", traj, "out2.tir", "out3.tir"},
		{"export", "out2.tir"},
	}
	for _, args := range cases {
		code, out, errOut := h.run("", args...)
		if code != 2 || !strings.Contains(errOut, "unexpected argument") || !strings.Contains(errOut, "-o") {
			t.Errorf("%v: exit %d stdout %q stderr %q", args, code, out, errOut)
		}
	}
	for _, name := range []string{traj + ".tir", "out2.tir", "out3.tir"} {
		if exists(filepath.Join(cwd, name)) {
			t.Errorf("%s was written even though the command was rejected", name)
		}
	}
}

func TestExportOutputFlagStillWorks(t *testing.T) {
	h := newHarness(t)
	traj := recordedSession(t, h)
	cwd := t.TempDir()
	t.Chdir(cwd)

	pack := filepath.Join(cwd, "named.tir")
	h.mustRun("", "export", "--project", h.project, "--host", "claude", "--trajectory", traj, "-o", pack)
	if !exists(pack) {
		t.Fatalf("-o did not write %s", pack)
	}
	h.mustRun("", "export", "-o", filepath.Join(cwd, "named2.tir"), "--project", h.project, "--host", "claude", "--trajectory", traj)
	if !exists(filepath.Join(cwd, "named2.tir")) {
		t.Fatal("-o before the other flags did not write named2.tir")
	}
	h.mustRun("", "export", "--project", h.project, "--host", "claude", "--trajectory", traj)
	if !exists(filepath.Join(cwd, traj+".tir")) {
		t.Fatal("default output was not written")
	}
	if out := h.mustRun("", "verify", pack); !strings.HasPrefix(out, "OK") {
		t.Fatalf("verify %q", out)
	}
}

func TestVerifyFlagsAfterPath(t *testing.T) {
	h := newHarness(t)
	traj := recordedSession(t, h)
	pack := filepath.Join(h.project, "session.tir")
	h.mustRun("", "export", "--project", h.project, "--host", "claude", "--trajectory", traj, "-o", pack)

	wantCode, wantOut, _ := h.run("", "verify", "--json", pack)
	if wantCode != 0 {
		t.Fatalf("verify --json exit %d", wantCode)
	}
	for _, args := range [][]string{
		{"verify", pack, "--json"},
		{"verify", pack, "-json"},
		{"verify", "--json", pack},
		{"verify", "--json=true", pack},
		{"verify", pack, "--json=true"},
	} {
		code, out, errOut := h.run("", args...)
		if code != wantCode || out != wantOut {
			t.Errorf("%v: exit %d stdout %q stderr %q, want exit %d stdout %q", args, code, out, errOut, wantCode, wantOut)
		}
	}

	// A value-taking flag after the path keeps its value.
	// Naming a trusted signer makes an unsigned pack fail, so compare with
	// the same flag placed before the path.
	wantCode, wantOut, _ = h.run("", "verify", "--trust-key-id", "signer-1", "--json", pack)
	code, out, errOut := h.run("", "verify", pack, "--trust-key-id", "signer-1", "--json")
	if code != wantCode || out != wantOut {
		t.Errorf("trust-key-id after path: exit %d stdout %q stderr %q", code, out, errOut)
	}
	code, _, errOut = h.run("", "verify", pack, "--require-signature")
	if code != 1 || !strings.HasPrefix(errOut, "FAIL") {
		t.Errorf("--require-signature after path: exit %d stderr %q", code, errOut)
	}
}

func TestVerifyJSONFindingsEmptyList(t *testing.T) {
	h := newHarness(t)
	traj := recordedSession(t, h)
	pack := filepath.Join(h.project, "session.tir")
	h.mustRun("", "export", "--project", h.project, "--host", "claude", "--trajectory", traj, "-o", pack)

	_, out, _ := h.run("", "verify", pack, "--json")
	var res struct {
		OK       bool              `json:"ok"`
		Findings []json.RawMessage `json:"findings"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("json %v: %q", err, out)
	}
	if !res.OK || res.Findings == nil || len(res.Findings) != 0 {
		t.Fatalf("ok=%v findings=%v output %q", res.OK, res.Findings, out)
	}
	if !strings.Contains(out, `"findings": []`) {
		t.Fatalf(`want "findings": [], got %q`, out)
	}
}

func TestVerifyDoubleDashAndErrors(t *testing.T) {
	h := newHarness(t)
	traj := recordedSession(t, h)
	pack := filepath.Join(h.project, "session.tir")
	h.mustRun("", "export", "--project", h.project, "--host", "claude", "--trajectory", traj, "-o", pack)

	if code, out, errOut := h.run("", "verify", "--", pack); code != 0 || !strings.HasPrefix(out, "OK") {
		t.Errorf("verify -- pack: exit %d stdout %q stderr %q", code, out, errOut)
	}
	if code, out, errOut := h.run("", "verify", "--json", "--", pack); code != 0 || !strings.Contains(out, `"ok": true`) {
		t.Errorf("verify --json -- pack: exit %d stdout %q stderr %q", code, out, errOut)
	}
	// After "--", --json is a path, not a flag, so there are two paths.
	if code, _, errOut := h.run("", "verify", pack, "--", "--json"); code != 2 || !strings.Contains(errOut, "usage: trajir verify") {
		t.Errorf("verify pack -- --json: exit %d stderr %q", code, errOut)
	}
	if code, _, errOut := h.run("", "verify", "--", "--json"); code == 0 || strings.Contains(errOut, `"ok"`) {
		t.Errorf("verify -- --json: exit %d stderr %q", code, errOut)
	}
	// Unknown flags fail wherever they appear.
	for _, args := range [][]string{
		{"verify", pack, "--nope"},
		{"verify", "--nope", pack},
		{"verify", pack, "--json", "--nope"},
	} {
		code, _, errOut := h.run("", args...)
		if code != 2 || !strings.Contains(errOut, "not defined") {
			t.Errorf("%v: exit %d stderr %q", args, code, errOut)
		}
	}
	if code, _, errOut := h.run("", "verify", pack, "other.tir"); code != 2 || !strings.Contains(errOut, "usage: trajir verify") {
		t.Errorf("two paths: exit %d stderr %q", code, errOut)
	}
	if code, _, _ := h.run("", "verify", "--json"); code != 2 {
		t.Errorf("missing path: exit %d", code)
	}
	if code, _, errOut := h.run("", "verify", pack, "--json=maybe"); code != 2 || !strings.Contains(errOut, "invalid boolean") {
		t.Errorf("bad bool: exit %d stderr %q", code, errOut)
	}
	if code, _, errOut := h.run("", "verify", pack, "--trust-key"); code != 2 || !strings.Contains(errOut, "needs an argument") {
		t.Errorf("missing flag value: exit %d stderr %q", code, errOut)
	}
}

func TestParseFlagsAnywhere(t *testing.T) {
	newFS := func() (*flag.FlagSet, *bool, *string) {
		fs := flag.NewFlagSet("t", flag.ContinueOnError)
		fs.SetOutput(os.Stderr)
		return fs, fs.Bool("json", false, ""), fs.String("o", "", "")
	}
	cases := []struct {
		name string
		args []string
		json bool
		out  string
		pos  []string
	}{
		{"flag after positional", []string{"pack", "--json"}, true, "", []string{"pack"}},
		{"flag before positional", []string{"--json", "pack"}, true, "", []string{"pack"}},
		{"value after positional", []string{"pack", "-o", "x.tir"}, false, "x.tir", []string{"pack"}},
		{"value that looks like a flag", []string{"pack", "-o", "--json"}, false, "--json", []string{"pack"}},
		{"value that is a dash", []string{"-o", "-", "pack"}, false, "-", []string{"pack"}},
		{"inline value", []string{"pack", "-o=y.tir", "--json"}, true, "y.tir", []string{"pack"}},
		{"terminator keeps flag-like path", []string{"--", "--json"}, false, "", []string{"--json"}},
		{"terminator after positional", []string{"pack", "--", "-o", "x"}, false, "", []string{"pack", "-o", "x"}},
		{"lone dash is positional", []string{"-", "--json"}, true, "", []string{"-"}},
		{"bool with inline false", []string{"pack", "--json=false"}, false, "", []string{"pack"}},
	}
	for _, tc := range cases {
		fs, asJSON, out := newFS()
		if err := parseFlagsAnywhere(fs, tc.args); err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if *asJSON != tc.json || *out != tc.out || !reflect.DeepEqual(fs.Args(), tc.pos) {
			t.Errorf("%s: json=%v o=%q args=%q, want json=%v o=%q args=%q", tc.name, *asJSON, *out, fs.Args(), tc.json, tc.out, tc.pos)
		}
	}

	fs, _, _ := newFS()
	if err := parseFlagsAnywhere(fs, []string{"pack", "--nope"}); err == nil {
		t.Error("unknown flag after positional was accepted")
	}
	fs, _, _ = newFS()
	if err := parseFlagsAnywhere(fs, []string{"pack", "---x"}); err == nil {
		t.Error("bad flag syntax was accepted")
	}
}

func TestRunsInstallConsoleRejectExtraArguments(t *testing.T) {
	h := newHarness(t)
	cwd := t.TempDir()
	t.Chdir(cwd)

	cases := [][]string{
		{"runs", "claude", "--project", h.project},
		{"install", "claude", "myproj", "--dry-run"},
		{"console", "junk", "--addr", "127.0.0.1:0"},
	}
	for _, args := range cases {
		code, out, errOut := h.run("", args...)
		if code != 2 || !strings.Contains(errOut, "unexpected argument") {
			t.Errorf("%v: exit %d stdout %q stderr %q", args, code, out, errOut)
		}
	}

	written, err := os.ReadDir(cwd)
	if err != nil {
		t.Fatal(err)
	}
	if len(written) != 0 {
		t.Errorf("rejected commands wrote %d entries in the working directory", len(written))
	}
}
