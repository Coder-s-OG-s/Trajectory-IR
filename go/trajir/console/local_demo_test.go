package console

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResolveEvidenceRootUsesCheckoutThatContainsTheDemo(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, ".console-data")
	demoDir := filepath.Join(root, "integrations", "langgraph")
	if err := os.MkdirAll(demoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(demoDir, "demo_stub.py"), []byte("print('ok')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRAJIR_EVIDENCE_ROOT", "")
	got, err := resolveEvidenceRoot(data)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Clean(got) != filepath.Clean(root) {
		t.Fatalf("got %s want %s", got, root)
	}
}

func TestResolveEvidenceRootDoesNotGuessAPrivateWorktree(t *testing.T) {
	parent := t.TempDir()
	consoleWT := filepath.Join(parent, "console-checkout")
	evidenceWT := filepath.Join(parent, "Trajectory-IR-wt-evidence")
	data := filepath.Join(consoleWT, ".console-data")
	demoDir := filepath.Join(evidenceWT, "integrations", "langgraph")
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(demoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(demoDir, "demo_stub.py"), []byte("print('ok')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRAJIR_EVIDENCE_ROOT", "")
	if _, err := resolveEvidenceRoot(data); err == nil {
		t.Fatal("a private worktree name must not be a fallback")
	}
}

func testPython(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"python", "python3"} {
		p, err := exec.LookPath(name)
		if err == nil {
			return p
		}
	}
	t.Skip("python not on PATH")
	return ""
}

// runLangGraphDemo posts to the demo route with script as demo_stub.py.
func runLangGraphDemo(t *testing.T, timeout time.Duration, script string) *httptest.ResponseRecorder {
	t.Helper()
	root := t.TempDir()
	demoDir := filepath.Join(root, "integrations", "langgraph")
	if err := os.MkdirAll(demoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(demoDir, "demo_stub.py"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(st, "demo-token")
	srv.DemoTimeout = timeout
	t.Setenv("TRAJIR_EVIDENCE_ROOT", root)
	t.Setenv("TRAJIR_PYTHON", testPython(t))
	req := httptest.NewRequest(http.MethodPost, "/v1/local/run-langgraph-demo", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8787"
	req.Header.Set("Authorization", "Bearer demo-token")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

// The script exits on its own, so the timeout only bounds a hang. Python can
// take several seconds to start on a cold Windows runner.
func TestRunLangGraphDemoSendsToken(t *testing.T) {
	for _, tc := range []struct {
		name, exit string
		status     int
	}{
		{"demo succeeds", "0", http.StatusOK},
		{"demo fails", "1", http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := "import os, sys\nprint(os.environ.get('TRAJIR_CONSOLE_TOKEN', ''))\nsys.exit(" + tc.exit + ")\n"
			rec := runLangGraphDemo(t, time.Minute, script)
			body := rec.Body.String()
			if rec.Code != tc.status {
				t.Fatalf("status %d body %s", rec.Code, body)
			}
			if !strings.Contains(body, "demo-token") {
				t.Fatalf("token was not passed to the demo: %s", body)
			}
		})
	}
}

func TestRunLangGraphDemoStopsOnTimeout(t *testing.T) {
	start := time.Now()
	rec := runLangGraphDemo(t, 3*time.Second, "import time\ntime.sleep(30)\n")
	if time.Since(start) > 12*time.Second {
		t.Fatal("demo was not stopped")
	}
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
}

func TestResolveEvidenceRootEnv(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TRAJIR_EVIDENCE_ROOT", dir)
	got, err := resolveEvidenceRoot(filepath.Join(t.TempDir(), ".console-data"))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Clean(got) != filepath.Clean(dir) {
		t.Fatalf("got %s want %s", got, dir)
	}
}
