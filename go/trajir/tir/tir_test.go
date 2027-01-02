package tir_test

import (
	"archive/zip"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/cas"
	nodelog "github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/log"
	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/nodes"
	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/tir"
)

func TestLoadIntegerAboveSafeRange(t *testing.T) {
	step := 1
	const safeHash = "e1da48c6a6089f06ecb4e0a2259e658e3786b2420f52baccdf929ec6460d7b41"
	safeID, err := nodes.NodeID("demo", "t1", &step, 1, "TOOL_RESULT", safeHash)
	if err != nil {
		t.Fatal(err)
	}
	okPath := writeNodePackage(t, safeID, safeHash, "9007199254740991")
	if _, err := tir.Load(okPath); err != nil {
		t.Fatal(err)
	}

	for _, badNum := range []string{
		"9007199254740992",
		"9007199254740993",
		"18014398509481984",
		"1000000000000000000",
	} {
		badPath := writeNodePackage(t, "abc", safeHash, badNum)
		_, err = tir.Load(badPath)
		if err == nil || !strings.Contains(err.Error(), "safe integer") {
			t.Fatalf("%s: err=%v", badNum, err)
		}
	}
}

func TestLoadKeepsSeqAboveSafeRange(t *testing.T) {
	step := 1
	ph, err := nodes.PayloadHash(map[string]any{"n": int64(1)})
	if err != nil {
		t.Fatal(err)
	}
	seq := int((1 << 53) + 1)
	id, err := nodes.NodeID("demo", "t1", &step, seq, "TOOL_RESULT", ph)
	if err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf(
		`{"id":%q,"trajectory_id":"t1","tenant_id":"demo","step_n":1,"seq":%d,"kind":"TOOL_RESULT","payload":{"n":1},"ts":1.0,"payload_hash":%q}`+"\n",
		id, seq, ph,
	)
	path := writePackage(t, map[string]string{
		"manifest.json":           "{\"mode\":\"thin\",\"package_format\":\"0.1\",\"tenant_id\":\"demo\"}\n",
		"nodes.ndjson":            line,
		"seals.json":              "[]\n",
		"artifacts-manifest.json": "[]\n",
		"COMPAT.json":             "{\"package_format\":\"0.1\"}\n",
	})
	if _, err := tir.Load(path); err != nil {
		t.Fatal(err)
	}
}

func TestExportFloat1e18RoundTrip(t *testing.T) {
	src := openLog(t, "float18.sqlite")
	step := 1
	if _, err := src.Append("TOOL_RESULT", &step, map[string]any{"n": float64(1e18)}, "t1", "demo", 2); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "float18.tir")
	if _, err := tir.Export(src, "t1", out, tir.ExportOptions{Mode: tir.ModeThin}); err != nil {
		t.Fatal(err)
	}
	if _, err := tir.Load(out); err != nil {
		t.Fatal(err)
	}

	if _, err := src.Append("TOOL_RESULT", &step, map[string]any{"n": 1e21}, "t1", "demo", 3); err != nil {
		t.Fatal(err)
	}
	out21 := filepath.Join(t.TempDir(), "float21.tir")
	if _, err := tir.Export(src, "t1", out21, tir.ExportOptions{Mode: tir.ModeThin}); err != nil {
		t.Fatal(err)
	}
	if _, err := tir.Load(out21); err != nil {
		t.Fatal(err)
	}
}

func TestExportRejectsStoredIntegerAboveSafeRange(t *testing.T) {
	for _, num := range []string{
		"9007199254740992",
		"9007199254740993",
		"18014398509481984",
		"1000000000000000000",
	} {
		t.Run(num, func(t *testing.T) {
			dir := t.TempDir()
			dbPath := filepath.Join(dir, "nodes.sqlite")
			nl, err := nodelog.Open(dbPath)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = nl.Close() })

			step := 1
			id, err := nodes.NodeID("demo", "t1", &step, 2, "TOOL_RESULT", "66c87d9cb3014e05a11baa97df62282d89d425f22ee15816577c84534e2ef1bb")
			if err != nil {
				t.Fatal(err)
			}
			side, err := sql.Open("sqlite", dbPath+"?_busy_timeout=5000")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = side.Close() })
			_, err = side.Exec(
				`INSERT INTO nodes (id, trajectory_id, tenant_id, step_n, seq, kind, payload_json, ts)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				id, "t1", "demo", 1, 2, "TOOL_RESULT", `{"n":`+num+`}`, 1.0,
			)
			if err != nil {
				t.Fatal(err)
			}

			_, err = tir.Export(nl, "t1", filepath.Join(dir, "out.tir"), tir.ExportOptions{Mode: tir.ModeThin})
			if err == nil || !strings.Contains(err.Error(), "safe integer") {
				t.Fatalf("%s: err=%v", num, err)
			}
		})
	}
}

func writeNodePackage(t *testing.T, id, phash, num string) string {
	t.Helper()
	line := fmt.Sprintf(
		`{"id":%q,"trajectory_id":"t1","tenant_id":"demo","step_n":1,"seq":1,"kind":"TOOL_RESULT","payload":{"n":%s},"ts":1.0,"payload_hash":%q}`+"\n",
		id, num, phash,
	)
	return writePackage(t, map[string]string{
		"manifest.json":           "{\"mode\":\"thin\",\"package_format\":\"0.1\",\"tenant_id\":\"demo\"}\n",
		"nodes.ndjson":            line,
		"seals.json":              "[]\n",
		"artifacts-manifest.json": "[]\n",
		"COMPAT.json":             "{\"package_format\":\"0.1\"}\n",
	})
}

func writePackage(t *testing.T, files map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pkg.tir")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	for name, body := range files {
		fw, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(fw, body); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func openLog(t *testing.T, name string) *nodelog.NodeLog {
	t.Helper()
	nl, err := nodelog.Open(filepath.Join(t.TempDir(), name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = nl.Close() })
	return nl
}

func seedSample(t *testing.T, nl *nodelog.NodeLog) {
	t.Helper()
	step := 1
	traj, tenant := "t-export", "demo"
	if _, err := nl.Append("PROJECT_CONTEXT", &step, map[string]any{"goal": "demo"}, traj, tenant, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := nl.Append("DECISION", &step, map[string]any{
		"plan": map[string]any{
			"tool_calls": []any{
				map[string]any{"name": "echo", "args": map[string]any{"msg": "hi"}},
			},
		},
	}, traj, tenant, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := nl.Append("TOOL_CALL", &step, map[string]any{
		"tool": "echo", "args": map[string]any{"msg": "hi"},
	}, traj, tenant, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := nl.Append("TOOL_RESULT", &step, map[string]any{"result": "hi"}, traj, tenant, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := nl.Append("COMMIT_STEP", &step, map[string]any{}, traj, tenant, 4); err != nil {
		t.Fatal(err)
	}
}

func TestExportImportRoundTripThin(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)

	out := filepath.Join(t.TempDir(), "run.tir")
	path, err := tir.Export(src, "t-export", out, tir.ExportOptions{Mode: tir.ModeThin})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}

	dest := openLog(t, "dest.sqlite")
	pkg, err := tir.Import(path, dest)
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Manifest["mode"] != "thin" {
		t.Fatalf("mode=%v", pkg.Manifest["mode"])
	}
	if pkg.Manifest["trajectory_id"] != "t-export" {
		t.Fatalf("trajectory_id=%v", pkg.Manifest["trajectory_id"])
	}
	if len(pkg.Nodes) != 5 {
		t.Fatalf("nodes=%d", len(pkg.Nodes))
	}
	id, _ := pkg.Nodes[0]["id"].(string)
	n, err := dest.Count(id)
	if err != nil || n != 1 {
		t.Fatalf("count=%d err=%v", n, err)
	}

	srcNodes, err := src.ListNodes("t-export", "demo")
	if err != nil {
		t.Fatal(err)
	}
	dstNodes, err := dest.ListNodes("t-export", "demo")
	if err != nil {
		t.Fatal(err)
	}
	if len(dstNodes) != len(srcNodes) {
		t.Fatalf("len dst=%d src=%d", len(dstNodes), len(srcNodes))
	}
	for i := range srcNodes {
		if srcNodes[i]["id"] != dstNodes[i]["id"] {
			t.Fatalf("id[%d] %v vs %v", i, srcNodes[i]["id"], dstNodes[i]["id"])
		}
	}
}

func TestExportImportRoundTripFat(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)

	blob := []byte("print('hello')\n")
	sum := sha256.Sum256(blob)
	h := hex.EncodeToString(sum[:])

	out := filepath.Join(t.TempDir(), "fat.tir")
	_, err := tir.Export(src, "t-export", out, tir.ExportOptions{
		Mode: tir.ModeFat,
		Artifacts: []tir.ArtifactRef{
			{LogicalPath: "src/main.py", ContentHash: h},
		},
		ArtifactBytes: map[string][]byte{h: blob},
	})
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := tir.Load(out)
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Manifest["mode"] != "fat" {
		t.Fatalf("mode=%v", pkg.Manifest["mode"])
	}
	got, ok := pkg.ArtifactBytes[h]
	if !ok || string(got) != string(blob) {
		t.Fatalf("artifact missing or mismatch")
	}
}

func TestExportRedactedStripsThoughtsAndSecrets(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)
	step := 5
	if _, err := src.Append("THOUGHT", &step, map[string]any{
		"text": "the password is hunter2",
	}, "t-export", "demo", 5); err != nil {
		t.Fatal(err)
	}
	if _, err := src.Append("TOOL_CALL", &step, map[string]any{
		"tool": "curl",
		"args": map[string]any{"api_key": "sk-abcdefghijklmnopqrstu"},
	}, "t-export", "demo", 6); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(t.TempDir(), "redacted.tir")
	path, err := tir.Export(src, "t-export", out, tir.ExportOptions{Mode: tir.ModeThin, Redacted: true})
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := tir.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Manifest["redacted"] != true {
		t.Fatalf("manifest redacted=%v, want true", pkg.Manifest["redacted"])
	}

	var sawThought, sawSecretKey bool
	for _, n := range pkg.Nodes {
		kind, _ := n["kind"].(string)
		payload, _ := n["payload"].(map[string]any)
		switch kind {
		case "THOUGHT":
			sawThought = true
			if payload["redacted"] != true || len(payload) != 1 {
				t.Fatalf("THOUGHT payload not collapsed: %v", payload)
			}
		case "TOOL_CALL":
			if args, ok := payload["args"].(map[string]any); ok {
				if v, ok := args["api_key"]; ok {
					sawSecretKey = true
					if v != "[REDACTED]" {
						t.Fatalf("api_key not redacted: %v", v)
					}
				}
			}
		}
	}
	if !sawThought {
		t.Fatal("no THOUGHT node found in exported package")
	}
	if !sawSecretKey {
		t.Fatal("no api_key field found to verify redaction")
	}
}

func TestExportRedactedStripsNestedThoughtsInProjectContext(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)
	step := 5
	if _, err := src.Append("PROJECT_CONTEXT", &step, map[string]any{
		"items": []any{
			map[string]any{"id": "t1", "kind": "THOUGHT", "payload": map[string]any{"text": "classified reasoning"}},
			map[string]any{"id": "c1", "kind": "CONSTRAINT", "payload": map[string]any{"rule": "must-not-leak", "token": "secret-123"}},
		},
		"budget": 500,
	}, "t-export", "demo", 7); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(t.TempDir(), "redacted-nested.tir")
	path, err := tir.Export(src, "t-export", out, tir.ExportOptions{Mode: tir.ModeThin, Redacted: true})
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := tir.Load(path)
	if err != nil {
		t.Fatal(err)
	}

	var sawProjectContext bool
	for _, n := range pkg.Nodes {
		if kind, _ := n["kind"].(string); kind == "PROJECT_CONTEXT" {
			if seq, _ := n["seq"].(float64); seq == 7 {
				sawProjectContext = true
				payload, _ := n["payload"].(map[string]any)
				items, ok := payload["items"].([]any)
				if !ok || len(items) == 0 {
					t.Fatalf("PROJECT_CONTEXT items missing or empty: %v", payload)
				}
				for _, it := range items {
					item, _ := it.(map[string]any)
					if item["id"] == "t1" {
						innerPayload, _ := item["payload"].(map[string]any)
						if innerPayload["redacted"] != true || len(innerPayload) != 1 {
							t.Fatalf("Nested THOUGHT payload not collapsed: %v", innerPayload)
						}
					}
					if item["id"] == "c1" {
						innerPayload, _ := item["payload"].(map[string]any)
						if innerPayload["token"] != "[REDACTED]" {
							t.Fatalf("Nested CONSTRAINT token not redacted: %v", innerPayload["token"])
						}
					}
				}
			}
		}
	}
	if !sawProjectContext {
		t.Fatal("no PROJECT_CONTEXT node found in exported package")
	}
}

func TestExportRedactedForcesFatToThin(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)

	blob := []byte("print('hello')\n")
	sum := sha256.Sum256(blob)
	h := hex.EncodeToString(sum[:])

	out := filepath.Join(t.TempDir(), "redacted-fat.tir")
	path, err := tir.Export(src, "t-export", out, tir.ExportOptions{
		Mode:          tir.ModeFat,
		Redacted:      true,
		Artifacts:     []tir.ArtifactRef{{LogicalPath: "src/main.py", ContentHash: h}},
		ArtifactBytes: map[string][]byte{h: blob},
	})
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := tir.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Manifest["mode"] != "thin" {
		t.Fatalf("mode=%v, want thin (redacted must force fat down to thin)", pkg.Manifest["mode"])
	}
	if len(pkg.ArtifactsManifest) != 0 {
		t.Fatalf("artifacts manifest not empty: %v", pkg.ArtifactsManifest)
	}
	if len(pkg.ArtifactBytes) != 0 {
		t.Fatalf("artifact bytes not empty: %v", pkg.ArtifactBytes)
	}
}

func TestImportDetectsTamperedNode(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)
	good := filepath.Join(t.TempDir(), "good.tir")
	if _, err := tir.Export(src, "t-export", good, tir.ExportOptions{Mode: tir.ModeThin}); err != nil {
		t.Fatal(err)
	}

	bad := filepath.Join(t.TempDir(), "bad.tir")
	if err := rewriteNodes(good, bad, func(lines [][]byte) [][]byte {
		var rec map[string]any
		if err := json.Unmarshal(lines[1], &rec); err != nil {
			t.Fatal(err)
		}
		rec["payload"] = map[string]any{"plan": map[string]any{"tool_calls": []any{
			map[string]any{"name": "evil"},
		}}}
		b, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		lines[1] = b
		return lines
	}); err != nil {
		t.Fatal(err)
	}

	_, err := tir.Load(bad)
	if err == nil {
		t.Fatal("expected verification error")
	}
	if !errors.Is(err, tir.ErrVerification) {
		t.Fatalf("err=%v want ErrVerification", err)
	}
}

func TestIdempotentReimport(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)
	out := filepath.Join(t.TempDir(), "run.tir")
	if _, err := tir.Export(src, "t-export", out, tir.ExportOptions{Mode: tir.ModeThin}); err != nil {
		t.Fatal(err)
	}
	dest := openLog(t, "dest.sqlite")
	if _, err := tir.Import(out, dest); err != nil {
		t.Fatal(err)
	}
	if _, err := tir.Import(out, dest); err != nil {
		t.Fatal(err)
	}
	nodes, err := dest.ListNodes("t-export", "demo")
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 5 {
		t.Fatalf("len=%d", len(nodes))
	}
}

func TestImportSlotConflictLeavesNoPartialTrajectory(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)
	out := filepath.Join(t.TempDir(), "run.tir")
	if _, err := tir.Export(src, "t-export", out, tir.ExportOptions{Mode: tir.ModeThin}); err != nil {
		t.Fatal(err)
	}

	dest := openLog(t, "dest.sqlite")
	step := 1
	if _, err := dest.Append("DECISION", &step, map[string]any{"plan": "other"}, "t-export", "demo", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := dest.Append("THOUGHT", &step, map[string]any{"text": "keep"}, "t-export", "demo", 9); err != nil {
		t.Fatal(err)
	}

	_, err := tir.Import(out, dest)
	if !errors.Is(err, nodelog.ErrSlotConflict) {
		t.Fatalf("err=%v", err)
	}
	got, err := dest.ListNodes("t-export", "demo")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("import left %d nodes", len(got))
	}
	for _, n := range got {
		kind, _ := n["kind"].(string)
		if kind != "DECISION" && kind != "THOUGHT" {
			t.Fatalf("unexpected kind %s", kind)
		}
	}
}

func TestThinRejectsEmbeddedBytes(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)
	good := filepath.Join(t.TempDir(), "good.tir")
	if _, err := tir.Export(src, "t-export", good, tir.ExportOptions{Mode: tir.ModeThin}); err != nil {
		t.Fatal(err)
	}
	// 64 hex chars that will not match content hash of "nope"
	h := "ab" + "00000000000000000000000000000000000000000000000000000000000000"[:62]
	bad := filepath.Join(t.TempDir(), "thin_with_bytes.tir")
	if err := injectZipMember(good, bad, "artifacts/cas/ab/"+h, []byte("nope")); err != nil {
		t.Fatal(err)
	}
	_, err := tir.Load(bad)
	if err == nil {
		t.Fatal("expected error for thin+embedded")
	}
}

func TestRejectsUnexpectedArtifactPath(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)
	good := filepath.Join(t.TempDir(), "good.tir")
	if _, err := tir.Export(src, "t-export", good, tir.ExportOptions{Mode: tir.ModeThin}); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(t.TempDir(), "rogue_artifact_path.tir")
	if err := injectZipMember(good, bad, "artifacts/rogue/x", []byte("x")); err != nil {
		t.Fatal(err)
	}
	_, err := tir.Load(bad)
	if !errors.Is(err, tir.ErrVerification) {
		t.Fatalf("err=%v want ErrVerification", err)
	}
}

func TestRejectsPathTraversalMember(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)
	good := filepath.Join(t.TempDir(), "good.tir")
	if _, err := tir.Export(src, "t-export", good, tir.ExportOptions{Mode: tir.ModeThin}); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(t.TempDir(), "traversal.tir")
	if err := injectZipMember(good, bad, "../evil.txt", []byte("x")); err != nil {
		t.Fatal(err)
	}
	_, err := tir.Load(bad)
	if err == nil {
		t.Fatal("expected unsafe path error")
	}
}

func TestLoadUnverifiedAPIExists(t *testing.T) {
	t.Setenv("TRAJIR_ALLOW_UNVERIFIED", "1")
	src := openLog(t, "src.sqlite")
	seedSample(t, src)
	out := filepath.Join(t.TempDir(), "run.tir")
	if _, err := tir.Export(src, "t-export", out, tir.ExportOptions{Mode: tir.ModeThin}); err != nil {
		t.Fatal(err)
	}
	pkg, err := tir.LoadUnverified(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(pkg.Nodes) != 5 {
		t.Fatalf("nodes=%d", len(pkg.Nodes))
	}
}

func TestLoadUnverifiedBlockedWithoutEnv(t *testing.T) {
	t.Setenv("TRAJIR_ALLOW_UNVERIFIED", "")
	src := openLog(t, "src.sqlite")
	seedSample(t, src)
	out := filepath.Join(t.TempDir(), "run.tir")
	if _, err := tir.Export(src, "t-export", out, tir.ExportOptions{Mode: tir.ModeThin}); err != nil {
		t.Fatal(err)
	}
	_, err := tir.LoadUnverified(out)
	if !errors.Is(err, tir.ErrTir) {
		t.Fatalf("expected ErrTir, got %v", err)
	}
}

func TestExportRejectsNilNodeLog(t *testing.T) {
	_, err := tir.Export(nil, "t1", filepath.Join(t.TempDir(), "x.tir"), tir.ExportOptions{Mode: tir.ModeThin})
	if !errors.Is(err, tir.ErrTir) {
		t.Fatalf("err=%v want ErrTir", err)
	}
}

func TestExportRejectsUnsupportedMode(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)
	_, err := tir.Export(src, "t-export", filepath.Join(t.TempDir(), "x.tir"), tir.ExportOptions{Mode: "bogus"})
	if !errors.Is(err, tir.ErrTir) {
		t.Fatalf("err=%v want ErrTir", err)
	}
}

func TestExportRejectsUnknownTrajectory(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)
	_, err := tir.Export(src, "does-not-exist", filepath.Join(t.TempDir(), "x.tir"), tir.ExportOptions{Mode: tir.ModeThin})
	if !errors.Is(err, tir.ErrTir) {
		t.Fatalf("err=%v want ErrTir", err)
	}
}

func TestExportRejectsMixedTenants(t *testing.T) {
	src := openLog(t, "src.sqlite")
	step := 1
	if _, err := src.Append("PROJECT_CONTEXT", &step, map[string]any{"goal": "a"}, "t-mixed", "tenant-a", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := src.Append("PROJECT_CONTEXT", &step, map[string]any{"goal": "b"}, "t-mixed", "tenant-b", 1); err != nil {
		t.Fatal(err)
	}
	_, err := tir.Export(src, "t-mixed", filepath.Join(t.TempDir(), "x.tir"), tir.ExportOptions{Mode: tir.ModeThin})
	if err == nil {
		t.Fatal("expected mixed tenant error")
	}
}

func TestImportRejectsMixedTenants(t *testing.T) {
	step := 1
	acme := openLog(t, "acme.sqlite")
	if _, err := acme.Append("PROJECT_CONTEXT", &step, map[string]any{"goal": "a"}, "t-mix", "acme", 0); err != nil {
		t.Fatal(err)
	}
	beta := openLog(t, "beta.sqlite")
	if _, err := beta.Append("PROJECT_CONTEXT", &step, map[string]any{"goal": "b"}, "t-mix", "beta", 1); err != nil {
		t.Fatal(err)
	}

	acmePath := filepath.Join(t.TempDir(), "acme.tir")
	if _, err := tir.Export(acme, "t-mix", acmePath, tir.ExportOptions{Mode: tir.ModeThin}); err != nil {
		t.Fatal(err)
	}
	betaPath := filepath.Join(t.TempDir(), "beta.tir")
	if _, err := tir.Export(beta, "t-mix", betaPath, tir.ExportOptions{Mode: tir.ModeThin}); err != nil {
		t.Fatal(err)
	}

	mixed := filepath.Join(t.TempDir(), "mixed.tir")
	if err := mergeNodesFromZip(acmePath, betaPath, mixed); err != nil {
		t.Fatal(err)
	}

	dest := openLog(t, "dest.sqlite")
	_, err := tir.Import(mixed, dest)
	if !errors.Is(err, tir.ErrVerification) {
		t.Fatalf("err=%v want ErrVerification", err)
	}
	nodes, listErr := dest.ListNodesAllTenants("t-mix")
	if listErr != nil {
		t.Fatal(listErr)
	}
	if len(nodes) != 0 {
		t.Fatalf("expected empty log after rejected import, got %d nodes", len(nodes))
	}
}

func TestLoadRejectsManifestTenantMismatch(t *testing.T) {
	step := 1
	beta := openLog(t, "beta.sqlite")
	if _, err := beta.Append("PROJECT_CONTEXT", &step, map[string]any{"goal": "b"}, "t-mismatch", "beta", 0); err != nil {
		t.Fatal(err)
	}
	betaPath := filepath.Join(t.TempDir(), "beta.tir")
	if _, err := tir.Export(beta, "t-mismatch", betaPath, tir.ExportOptions{Mode: tir.ModeThin}); err != nil {
		t.Fatal(err)
	}

	acme := openLog(t, "acme.sqlite")
	if _, err := acme.Append("PROJECT_CONTEXT", &step, map[string]any{"goal": "a"}, "t-mismatch", "acme", 1); err != nil {
		t.Fatal(err)
	}
	acmePath := filepath.Join(t.TempDir(), "acme.tir")
	if _, err := tir.Export(acme, "t-mismatch", acmePath, tir.ExportOptions{Mode: tir.ModeThin}); err != nil {
		t.Fatal(err)
	}

	// acme manifest, beta nodes
	tampered := filepath.Join(t.TempDir(), "tampered.tir")
	if err := swapNodesFromZip(acmePath, betaPath, tampered); err != nil {
		t.Fatal(err)
	}

	_, err := tir.Load(tampered)
	if !errors.Is(err, tir.ErrVerification) {
		t.Fatalf("err=%v want ErrVerification", err)
	}
}

// mergeNodesFromZip copies acmePath wholesale but appends all node lines from betaPath into nodes.ndjson.
func mergeNodesFromZip(acmePath, betaPath, dst string) error {
	ar, err := zip.OpenReader(acmePath)
	if err != nil {
		return err
	}
	defer ar.Close()
	br, err := zip.OpenReader(betaPath)
	if err != nil {
		return err
	}
	defer br.Close()

	var betaNodes []byte
	for _, f := range br.File {
		if f.Name == "nodes.ndjson" {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			betaNodes, err = io.ReadAll(rc)
			rc.Close()
			if err != nil {
				return err
			}
			break
		}
	}

	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	w := zip.NewWriter(f)
	defer w.Close()
	for _, zf := range ar.File {
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return err
		}
		if zf.Name == "nodes.ndjson" {
			data = append(data, betaNodes...)
		}
		out, err := w.Create(zf.Name)
		if err != nil {
			return err
		}
		if _, err := out.Write(data); err != nil {
			return err
		}
	}
	return nil
}

// swapNodesFromZip takes the manifest from srcManifestPath and the nodes.ndjson from srcNodesPath.
func swapNodesFromZip(srcManifestPath, srcNodesPath, dst string) error {
	mr, err := zip.OpenReader(srcManifestPath)
	if err != nil {
		return err
	}
	defer mr.Close()
	nr, err := zip.OpenReader(srcNodesPath)
	if err != nil {
		return err
	}
	defer nr.Close()

	nodesByName := make(map[string][]byte)
	for _, f := range nr.File {
		rc, err := f.Open()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return err
		}
		nodesByName[f.Name] = data
	}

	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	w := zip.NewWriter(f)
	defer w.Close()
	for _, zf := range mr.File {
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return err
		}
		if zf.Name == "nodes.ndjson" {
			if alt, ok := nodesByName["nodes.ndjson"]; ok {
				data = alt
			}
		}
		out, err := w.Create(zf.Name)
		if err != nil {
			return err
		}
		if _, err := out.Write(data); err != nil {
			return err
		}
	}
	return nil
}

func TestExportFatRejectsMissingArtifactBytes(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)
	h := "22" + "00000000000000000000000000000000000000000000000000000000000000"[:62]
	_, err := tir.Export(src, "t-export", filepath.Join(t.TempDir(), "x.tir"), tir.ExportOptions{
		Mode:      tir.ModeFat,
		Artifacts: []tir.ArtifactRef{{LogicalPath: "a.bin", ContentHash: h}},
	})
	if !errors.Is(err, tir.ErrTir) {
		t.Fatalf("err=%v want ErrTir", err)
	}
}

func TestExportFatRejectsContentHashMismatch(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)
	h := "33" + "00000000000000000000000000000000000000000000000000000000000000"[:62]
	_, err := tir.Export(src, "t-export", filepath.Join(t.TempDir(), "x.tir"), tir.ExportOptions{
		Mode:          tir.ModeFat,
		Artifacts:     []tir.ArtifactRef{{LogicalPath: "a.bin", ContentHash: h}},
		ArtifactBytes: map[string][]byte{h: []byte("does not match hash")},
	})
	if !errors.Is(err, tir.ErrTir) {
		t.Fatalf("err=%v want ErrTir", err)
	}
}

func TestExportFatRejectsOversizedArtifact(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)
	big := make([]byte, 32*1024*1024+1)
	sum := sha256.Sum256(big)
	h := hex.EncodeToString(sum[:])
	_, err := tir.Export(src, "t-export", filepath.Join(t.TempDir(), "x.tir"), tir.ExportOptions{
		Mode:          tir.ModeFat,
		Artifacts:     []tir.ArtifactRef{{LogicalPath: "a.bin", ContentHash: h}},
		ArtifactBytes: map[string][]byte{h: big},
	})
	if !errors.Is(err, tir.ErrLimit) {
		t.Fatalf("err=%v want ErrLimit", err)
	}
}

func TestImportRejectsNilNodeLog(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)
	out := filepath.Join(t.TempDir(), "run.tir")
	path, err := tir.Export(src, "t-export", out, tir.ExportOptions{Mode: tir.ModeThin})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tir.Import(path, nil); !errors.Is(err, tir.ErrTir) {
		t.Fatalf("err=%v want ErrTir", err)
	}
}

func TestLoadRejectsMissingFile(t *testing.T) {
	_, err := tir.Load(filepath.Join(t.TempDir(), "does-not-exist.tir"))
	if !errors.Is(err, tir.ErrTir) {
		t.Fatalf("err=%v want ErrTir", err)
	}
}

func TestLoadRejectsPackageMissingRequiredMember(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)
	good := filepath.Join(t.TempDir(), "good.tir")
	if _, err := tir.Export(src, "t-export", good, tir.ExportOptions{Mode: tir.ModeThin}); err != nil {
		t.Fatal(err)
	}
	incomplete := filepath.Join(t.TempDir(), "incomplete.tir")
	if err := dropZipMember(good, incomplete, "seals.json"); err != nil {
		t.Fatal(err)
	}
	_, err := tir.Load(incomplete)
	if !errors.Is(err, tir.ErrTir) {
		t.Fatalf("err=%v want ErrTir", err)
	}
}

func TestLoadRejectsMalformedManifest(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)
	good := filepath.Join(t.TempDir(), "good.tir")
	if _, err := tir.Export(src, "t-export", good, tir.ExportOptions{Mode: tir.ModeThin}); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(t.TempDir(), "bad-manifest.tir")
	if err := replaceZipMember(good, bad, "manifest.json", []byte("not json")); err != nil {
		t.Fatal(err)
	}
	_, err := tir.Load(bad)
	if !errors.Is(err, tir.ErrTir) {
		t.Fatalf("err=%v want ErrTir", err)
	}
}

func TestImportPythonGoldenFixture(t *testing.T) {
	// Cross-language: package produced by Python reference (testdata/sample_thin.tir).
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
	golden := filepath.Join(root, "testdata", "sample_thin.tir")
	if _, err := os.Stat(golden); err != nil {
		t.Fatalf("golden fixture missing (generate with scripts/gen_tir_fixture.py): %v", err)
	}
	dest := openLog(t, "from-py.sqlite")
	pkg, err := tir.Import(golden, dest)
	if err != nil {
		t.Fatalf("import python golden: %v", err)
	}
	if len(pkg.Nodes) < 1 {
		t.Fatal("empty package")
	}
	traj, _ := pkg.Manifest["trajectory_id"].(string)
	nodes, err := dest.ListNodesAllTenants(traj)
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != len(pkg.Nodes) {
		t.Fatalf("imported %d want %d", len(nodes), len(pkg.Nodes))
	}
}

func TestVerifyPythonSignedFixture(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
	golden := filepath.Join(root, "testdata", "sample_signed.tir")
	if _, err := os.Stat(golden); err != nil {
		t.Fatalf("signed fixture missing (generate with scripts/gen_tir_fixture.py): %v", err)
	}
	info, err := tir.Verify(golden, tir.VerifyOptions{})
	if err != nil {
		t.Fatalf("verify python signed fixture: %v", err)
	}
	if info == nil {
		t.Fatal("expected SIGNATURE on sample_signed.tir")
	}
	pkg, err := tir.Load(golden)
	if err != nil {
		t.Fatalf("load python signed fixture: %v", err)
	}
	if pkg.Signature == nil {
		t.Fatal("Load should attach Signature")
	}
}

func rewriteNodes(src, dst string, mut func([][]byte) [][]byte) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer r.Close()

	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	w := zip.NewWriter(f)
	defer w.Close()

	for _, zf := range r.File {
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return err
		}
		if zf.Name == "nodes.ndjson" {
			rawLines := splitNonEmpty(data)
			rawLines = mut(rawLines)
			var buf []byte
			for _, ln := range rawLines {
				buf = append(buf, ln...)
				buf = append(buf, '\n')
			}
			data = buf
		}
		out, err := w.Create(zf.Name)
		if err != nil {
			return err
		}
		if _, err := out.Write(data); err != nil {
			return err
		}
	}
	return nil
}

func injectZipMember(src, dst, name string, body []byte) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer r.Close()

	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	w := zip.NewWriter(f)
	defer w.Close()

	for _, zf := range r.File {
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return err
		}
		out, err := w.Create(zf.Name)
		if err != nil {
			return err
		}
		if _, err := out.Write(data); err != nil {
			return err
		}
	}
	out, err := w.Create(name)
	if err != nil {
		return err
	}
	_, err = out.Write(body)
	return err
}

func dropZipMember(src, dst, name string) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer r.Close()

	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	w := zip.NewWriter(f)
	defer w.Close()

	for _, zf := range r.File {
		if zf.Name == name {
			continue
		}
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return err
		}
		out, err := w.Create(zf.Name)
		if err != nil {
			return err
		}
		if _, err := out.Write(data); err != nil {
			return err
		}
	}
	return nil
}

func replaceZipMember(src, dst, name string, body []byte) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer r.Close()

	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	w := zip.NewWriter(f)
	defer w.Close()

	for _, zf := range r.File {
		data := body
		if zf.Name != name {
			rc, err := zf.Open()
			if err != nil {
				return err
			}
			data, err = io.ReadAll(rc)
			rc.Close()
			if err != nil {
				return err
			}
		}
		out, err := w.Create(zf.Name)
		if err != nil {
			return err
		}
		if _, err := out.Write(data); err != nil {
			return err
		}
	}
	return nil
}

func splitNonEmpty(data []byte) [][]byte {
	var lines [][]byte
	start := 0
	for i, b := range data {
		if b == '\n' {
			if i > start {
				lines = append(lines, append([]byte(nil), data[start:i]...))
			}
			start = i + 1
		}
	}
	if start < len(data) {
		lines = append(lines, append([]byte(nil), data[start:]...))
	}
	return lines
}

func TestExportThinRejectsMissingCASArtifact(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)

	store, err := cas.NewFileSystem(filepath.Join(t.TempDir(), "cas"))
	if err != nil {
		t.Fatal(err)
	}

	h := "aa" + "00000000000000000000000000000000000000000000000000000000000000"[:62]
	_, err = tir.Export(src, "t-export", filepath.Join(t.TempDir(), "x.tir"), tir.ExportOptions{
		Mode:      tir.ModeThin,
		CAS:       store,
		Artifacts: []tir.ArtifactRef{{LogicalPath: "missing.bin", ContentHash: h}},
	})
	if err == nil {
		t.Fatal("expected error for missing CAS artifact")
	}
	if !errors.Is(err, cas.ErrNotFound) {
		t.Fatalf("err=%v want cas.ErrNotFound", err)
	}
}

var errCASOutage = errors.New("endpoint not found: dns resolution failed")

type failingHeadAPI struct{ *cas.MemoryObjectAPI }

func (failingHeadAPI) HeadObject(bucket, key string) error { return errCASOutage }

func TestExportThinSurfacesCASLookupError(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)

	store, err := cas.NewS3Store(failingHeadAPI{cas.NewMemoryObjectAPI()}, "b", "")
	if err != nil {
		t.Fatal(err)
	}

	h := "aa" + "00000000000000000000000000000000000000000000000000000000000000"[:62]
	_, err = tir.Export(src, "t-export", filepath.Join(t.TempDir(), "x.tir"), tir.ExportOptions{
		Mode:      tir.ModeThin,
		CAS:       store,
		Artifacts: []tir.ArtifactRef{{LogicalPath: "a.bin", ContentHash: h}},
	})
	if !errors.Is(err, errCASOutage) || errors.Is(err, cas.ErrNotFound) {
		t.Fatalf("err=%v", err)
	}
}

func TestExportThinSucceedsWithCASArtifactPresent(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)

	store, err := cas.NewFileSystem(filepath.Join(t.TempDir(), "cas"))
	if err != nil {
		t.Fatal(err)
	}

	blob := []byte("artifact content for thin export")
	h, err := store.Put(blob)
	if err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(t.TempDir(), "thin_cas.tir")
	path, err := tir.Export(src, "t-export", out, tir.ExportOptions{
		Mode:      tir.ModeThin,
		CAS:       store,
		Artifacts: []tir.ArtifactRef{{LogicalPath: "present.bin", ContentHash: h}},
	})
	if err != nil {
		t.Fatalf("export should succeed when CAS has the artifact: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestExportThinWithoutCASSkipsValidation(t *testing.T) {
	src := openLog(t, "src.sqlite")
	seedSample(t, src)

	h := "bb" + "00000000000000000000000000000000000000000000000000000000000000"[:62]
	out := filepath.Join(t.TempDir(), "no_cas.tir")
	path, err := tir.Export(src, "t-export", out, tir.ExportOptions{
		Mode:      tir.ModeThin,
		Artifacts: []tir.ArtifactRef{{LogicalPath: "whatever.bin", ContentHash: h}},
	})
	if err != nil {
		t.Fatalf("export without CAS should not validate: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestExportObserverDoesNotFailExport(t *testing.T) {
	src := openLog(t, "obs.sqlite")
	seedSample(t, src)
	out := filepath.Join(t.TempDir(), "run.tir")
	called := 0
	path, err := tir.Export(src, "t-export", out, tir.ExportOptions{
		Mode: tir.ModeThin,
		OnExported: func(n tir.ExportNotice) {
			called++
			if !n.OK || n.Bytes <= 0 || n.NodeCount != 5 || n.MemberCount != 5 {
				t.Errorf("notice %+v", n)
			}
			panic("observer down")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if called != 1 || path == "" {
		t.Fatalf("called=%d path=%s", called, path)
	}
}

// A missing step_n and step_n -1 are the same slot in nodes.sqlite.
func TestPrepareImportFindsConflictsInThePackage(t *testing.T) {
	node := func(stepN *int, goal string) map[string]any {
		n, err := nodes.NewNode("PROJECT_CONTEXT", "t1", "local", stepN, 1, map[string]any{"goal": goal})
		if err != nil {
			t.Fatal(err)
		}
		rec := map[string]any{
			"id": n.ID, "kind": n.Kind, "trajectory_id": "t1", "tenant_id": "local",
			"step_n": nil, "seq": 1, "payload": n.Payload,
		}
		if stepN != nil {
			rec["step_n"] = *stepN
		}
		return rec
	}
	minusOne, one := -1, 1
	for _, pair := range [][2]map[string]any{
		{node(&one, "a"), node(&one, "b")},
		{node(nil, "a"), node(&minusOne, "a")},
	} {
		if _, err := tir.PrepareImport(&tir.Package{Nodes: pair[:]}); !errors.Is(err, nodelog.ErrSlotConflict) {
			t.Fatalf("%v: err %v, want ErrSlotConflict", pair, err)
		}
	}
	same := node(&one, "a")
	items, err := tir.PrepareImport(&tir.Package{Nodes: []map[string]any{same, node(nil, "a"), same}})
	if err != nil || len(items) != 2 {
		t.Fatalf("%d items, want 2 (%v)", len(items), err)
	}
	if _, err := tir.PrepareImport(nil); !errors.Is(err, tir.ErrTir) {
		t.Fatalf("nil package: err %v, want ErrTir", err)
	}
}
