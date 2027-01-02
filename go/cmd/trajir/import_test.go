package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	nodelog "github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/log"
	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/nodes"
	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/tir"
)

const importedOK = "OK trajectory \"claude-abc123\", 5 nodes\n"

// packageIDs returns the node ids of a package in order.
func packageIDs(t *testing.T, path string) []string {
	t.Helper()
	pkg, err := tir.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, n := range pkg.Nodes {
		ids = append(ids, n["id"].(string))
	}
	return ids
}

// logIDs returns the node ids of the recorded session in dir.
func logIDs(t *testing.T, dir string) []string {
	t.Helper()
	nl, err := nodelog.Open(filepath.Join(dir, "nodes.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer nl.Close()
	list, err := nl.ListNodes("claude-abc123", "local")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, n := range list {
		ids = append(ids, n["id"].(string))
	}
	return ids
}

// assertImportFails runs import into a work dir that does not exist, and
// checks that it exits 1, names the reason and does not create the dir.
func assertImportFails(t *testing.T, h *harness, want string, args ...string) {
	t.Helper()
	dir := filepath.Join(h.project, "refused")
	code, out, errOut := h.run("", append([]string{"import", "--work-dir", dir}, args...)...)
	if code != 1 || out != "" || !strings.Contains(errOut, want) {
		t.Fatalf("%v: exit %d, want 1 and %q\nstdout: %s\nstderr: %s", args, code, want, out, errOut)
	}
	if exists(dir) {
		t.Fatalf("%v: refused import created %s", args, dir)
	}
}

func TestImportRoundTripKeepsNodeIDs(t *testing.T) {
	h, traj := recordedRun(t)
	first := exportUnsigned(t, h, traj, "first.tir")
	dir := filepath.Join(h.project, "received", "run")
	if out := h.mustRun("", "import", first, "--work-dir", dir); out != importedOK {
		t.Fatalf("stdout %q, want %q", out, importedOK)
	}
	if out := h.mustRun("", "runs", "--work-dir", dir); !strings.Contains(out, traj) {
		t.Fatalf("runs does not list %s:\n%s", traj, out)
	}
	second := filepath.Join(h.project, "second.tir")
	h.mustRun("", "export", "--work-dir", dir, "--trajectory", traj, "-o", second)
	if a, b := packageIDs(t, first), packageIDs(t, second); !slices.Equal(a, b) {
		t.Fatalf("node ids changed\nfirst:  %v\nsecond: %v", a, b)
	}
}

func TestImportTwiceAddsNothing(t *testing.T) {
	h, traj := recordedRun(t)
	pack := exportUnsigned(t, h, traj, "run.tir")
	dir := filepath.Join(h.project, "received")
	for range 2 {
		if out := h.mustRun("", "import", "--work-dir", dir, pack); out != importedOK {
			t.Fatalf("stdout %q, want %q", out, importedOK)
		}
		if got, want := logIDs(t, dir), packageIDs(t, pack); !slices.Equal(got, want) {
			t.Fatalf("log has %v, want %v", got, want)
		}
	}
}

func TestImportChangedPackageWritesNothing(t *testing.T) {
	h, traj := recordedRun(t)
	pack := exportUnsigned(t, h, traj, "run.tir")
	members := zipMembers(t, pack)
	changed := strings.Replace(members["nodes.ndjson"], "deploy", "delete", 1)
	if changed == members["nodes.ndjson"] {
		t.Fatal("nothing to change in nodes.ndjson")
	}
	members["nodes.ndjson"] = changed
	bad := filepath.Join(h.project, "bad.tir")
	writeZip(t, bad, members)
	assertImportFails(t, h, "LOAD_FAILED", bad)
	assertImportFails(t, h, "LOAD_FAILED", filepath.Join(h.project, "missing.tir"))

	// A log that is already there keeps its nodes.
	dir := filepath.Join(h.project, "received")
	h.mustRun("", "import", "--work-dir", dir, pack)
	if code, _, _ := h.run("", "import", "--work-dir", dir, bad); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if got, want := logIDs(t, dir), packageIDs(t, pack); !slices.Equal(got, want) {
		t.Fatalf("log has %v, want %v", got, want)
	}
}

// The hashes of this package are right, so tir.Import alone would accept it.
func TestImportRefusesWhatVerifyRefuses(t *testing.T) {
	h := newHarness(t)
	nl, err := nodelog.Open(filepath.Join(h.project, "nodes.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	step := 1
	item := nodelog.AppendItem{
		Kind: "TOOL_CALL", StepN: &step, Payload: map[string]any{"tool": "deploy"},
		TrajectoryID: "unsealed", TenantID: "local", Seq: 1,
	}
	if err := nl.AppendMany([]nodelog.AppendItem{item}); err != nil {
		t.Fatal(err)
	}
	pack, err := tir.Export(nl, "unsealed", filepath.Join(h.project, "unsealed.tir"), tir.ExportOptions{})
	_ = nl.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tir.Load(pack); err != nil {
		t.Fatalf("package should load: %v", err)
	}
	assertImportFails(t, h, "SEAL_BEFORE_EXECUTE", pack)
}

// contextNode returns a package node at step 1 with a correct id.
func contextNode(t *testing.T, kind, traj string, seq int, goal string) map[string]any {
	t.Helper()
	step := 1
	payload := map[string]any{"goal": goal}
	hash, err := nodes.PayloadHash(payload)
	if err != nil {
		t.Fatal(err)
	}
	id, err := nodes.NodeID("local", traj, &step, seq, kind, hash)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{
		"id": id, "kind": kind, "payload": payload, "seq": seq, "step_n": step,
		"tenant_id": "local", "trajectory_id": traj, "ts": 1,
	}
}

// packNodes writes a package with these nodes and checks that verify accepts it.
func packNodes(t *testing.T, name string, list ...map[string]any) (*harness, string) {
	t.Helper()
	h, traj := recordedRun(t)
	members := zipMembers(t, exportUnsigned(t, h, traj, "run.tir"))
	var lines strings.Builder
	for _, n := range list {
		b, err := json.Marshal(n)
		if err != nil {
			t.Fatal(err)
		}
		lines.Write(append(b, '\n'))
	}
	members["nodes.ndjson"] = lines.String()
	members["seals.json"] = "[]"
	pack := filepath.Join(h.project, name)
	writeZip(t, pack, members)
	h.mustRun("", "verify", pack)
	return h, pack
}

// verify accepts these packages, but their nodes cannot be stored.
func TestImportBadNodesCreateNothing(t *testing.T) {
	h, pack := packNodes(t, "kind.tir",
		contextNode(t, "PROJECT_CONTEXT", "a", 1, "first"), contextNode(t, "SOMETHING_NEW", "a", 2, "second"))
	assertImportFails(t, h, "unknown node kind: SOMETHING_NEW", pack)

	h, pack = packNodes(t, "conflict.tir",
		contextNode(t, "PROJECT_CONTEXT", "a", 1, "first"), contextNode(t, "PROJECT_CONTEXT", "a", 1, "second"))
	assertImportFails(t, h, pack+": nothing was imported: package has two different nodes at trajectory=a step=1 seq=1 kind=PROJECT_CONTEXT", pack)
}

func TestImportPrintsEveryTrajectory(t *testing.T) {
	first := contextNode(t, "PROJECT_CONTEXT", "a", 1, "first")
	h, pack := packNodes(t, "two.tir",
		contextNode(t, "PROJECT_CONTEXT", "b", 1, "other"), first, first,
		contextNode(t, "PROJECT_CONTEXT", "a", 2, "second"))
	dir := filepath.Join(h.project, "received")
	// The repeated node is stored once, so it counts once.
	want := "OK trajectory \"a\", 2 nodes\nOK trajectory \"b\", 1 nodes\n"
	if out := h.mustRun("", "import", "--work-dir", dir, pack); out != want {
		t.Fatalf("stdout %q, want %q", out, want)
	}
	nl, err := nodelog.Open(filepath.Join(dir, "nodes.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer nl.Close()
	for traj, n := range map[string]int{"a": 2, "b": 1} {
		list, err := nl.ListNodes(traj, "local")
		if err != nil || len(list) != n {
			t.Fatalf("log has %d nodes of %q, want %d (%v)", len(list), traj, n, err)
		}
	}
}

func TestImportConflictKeepsTheLog(t *testing.T) {
	h, traj := recordedRun(t)
	pack := exportUnsigned(t, h, traj, "run.tir")
	dir := filepath.Join(h.project, "received")
	h.mustRun("", "import", "--work-dir", dir, pack)

	// The same session id, but the tool call is another one.
	other := newHarness(t)
	in := map[string]any{"command": "something else"}
	other.mustRun(claudeEvent(other, "t1", "Bash", in, nil), "hook", "pre", "--host", "claude")
	conflicting := exportUnsigned(t, other, traj, "other.tir")

	code, out, errOut := h.run("", "import", "--work-dir", dir, conflicting)
	if code != 1 || out != "" || !strings.Contains(errOut, "already has a different node") {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	if got, want := logIDs(t, dir), packageIDs(t, pack); !slices.Equal(got, want) {
		t.Fatalf("log has %v, want %v", got, want)
	}
}

func TestImportSignatureFlags(t *testing.T) {
	h, traj := recordedRun(t)
	pack := exportUnsigned(t, h, traj, "run.tir")
	assertImportFails(t, h, "SIGNATURE_REQUIRED", pack, "--require-signature")

	priv, pub, keyID := genKeys(t, h, t.TempDir(), "mine")
	_, otherPub, otherID := genKeys(t, h, t.TempDir(), "other")
	h.mustRun("", "sign", "--sign-key", priv, pack)
	assertImportFails(t, h, "SIGNATURE_REQUIRED", pack, "--trust-key", otherPub)
	assertImportFails(t, h, "SIGNATURE_REQUIRED", pack, "--trust-key-id", otherID)
	for i, trust := range [][]string{{"--require-signature"}, {"--trust-key", pub}, {"--trust-key-id", keyID}} {
		dir := filepath.Join(h.project, "signed", string(rune('a'+i)))
		if out := h.mustRun("", append([]string{"import", "--work-dir", dir, pack}, trust...)...); out != importedOK {
			t.Fatalf("%v: stdout %q", trust, out)
		}
	}
}

// The manifest is not hashed in an unsigned package, so import reports the
// trajectory id of the nodes it stored.
func TestImportPrintsTheStoredTrajectory(t *testing.T) {
	h, traj := recordedRun(t)
	members := zipMembers(t, exportUnsigned(t, h, traj, "run.tir"))
	members["manifest.json"] = strings.ReplaceAll(members["manifest.json"], traj, "another-run")
	pack := filepath.Join(h.project, "renamed.tir")
	writeZip(t, pack, members)
	if out := h.mustRun("", "import", "--work-dir", filepath.Join(h.project, "received"), pack); out != importedOK {
		t.Fatalf("stdout %q, want %q", out, importedOK)
	}
}

func TestImportUsageAndWorkDirErrors(t *testing.T) {
	h, traj := recordedRun(t)
	pack := exportUnsigned(t, h, traj, "run.tir")
	dir := filepath.Join(h.project, "received")
	for _, args := range [][]string{
		{"import"},
		{"import", pack},
		{"import", "--work-dir", "", pack},
		{"import", "--work-dir", dir},
		{"import", "--work-dir", dir, pack, pack},
		{"import", "--work-dir", dir, "--trust-key", "abc", pack},
	} {
		if code, _, errOut := h.run("", args...); code != 2 || errOut == "" {
			t.Fatalf("%v: exit %d, want 2\nstderr: %s", args, code, errOut)
		}
	}
	if exists(dir) {
		t.Fatal("a usage error created the work dir")
	}

	file := filepath.Join(h.project, "file")
	broken := filepath.Join(h.project, "broken")
	if err := os.Mkdir(broken, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, file, "not a directory")
	writeTestFile(t, filepath.Join(broken, "nodes.sqlite"), strings.Repeat("not a database ", 100))
	for _, workDir := range []string{file, broken} {
		if code, out, errOut := h.run("", "import", "--work-dir", workDir, pack); code != 1 || out != "" || !strings.Contains(errOut, workDir) {
			t.Fatalf("%s: exit %d, want 1\nstdout: %s\nstderr: %s", workDir, code, out, errOut)
		}
	}
}
