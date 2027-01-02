package console

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func fakePythonCommand(t *testing.T, dir, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("placeholder"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestResolvePythonFallsBackToPython3(t *testing.T) {
	root := t.TempDir()
	python3 := fakePythonCommand(t, t.TempDir(), "python3")
	t.Setenv("TRAJIR_PYTHON", "")
	t.Setenv("PATH", filepath.Dir(python3))

	got, err := resolvePython(root)
	if err != nil {
		t.Fatal(err)
	}
	if got != python3 {
		t.Fatalf("resolved %q, want %q", got, python3)
	}
}

func TestResolvePythonReportsMissingCommands(t *testing.T) {
	t.Setenv("TRAJIR_PYTHON", "")
	t.Setenv("PATH", t.TempDir())

	got, err := resolvePython(t.TempDir())
	if got != "" || err == nil {
		t.Fatalf("resolved %q with error %v, want a missing-interpreter error", got, err)
	}
	for _, name := range []string{"TRAJIR_PYTHON", "python", "python3"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error %q does not mention %s", err, name)
		}
	}
}

func TestResolvePythonKeepsExistingPrecedence(t *testing.T) {
	root := t.TempDir()
	pathDir := t.TempDir()
	python := fakePythonCommand(t, pathDir, "python")
	fakePythonCommand(t, pathDir, "python3")
	t.Setenv("PATH", pathDir)
	t.Setenv("TRAJIR_PYTHON", "custom-python")

	got, err := resolvePython(root)
	if err != nil || got != "custom-python" {
		t.Fatalf("override resolved %q, error %v", got, err)
	}

	t.Setenv("TRAJIR_PYTHON", "")
	venvDir := filepath.Join(root, ".venv", "bin")
	venvName := "python"
	if runtime.GOOS == "windows" {
		venvDir = filepath.Join(root, ".venv", "Scripts")
	}
	venvPython := fakePythonCommand(t, venvDir, venvName)
	got, err = resolvePython(root)
	if err != nil || got != venvPython {
		t.Fatalf("venv resolved %q, error %v, want %q", got, err, venvPython)
	}

	if err := os.Remove(venvPython); err != nil {
		t.Fatal(err)
	}
	got, err = resolvePython(root)
	if err != nil || got != python {
		t.Fatalf("PATH resolved %q, error %v, want python before python3", got, err)
	}
}

func TestRunLangGraphDemoReportsMissingPython(t *testing.T) {
	root := t.TempDir()
	demoDir := filepath.Join(root, "integrations", "langgraph")
	if err := os.MkdirAll(demoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(demoDir, "demo_stub.py"), []byte("print('ok')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRAJIR_EVIDENCE_ROOT", root)
	t.Setenv("TRAJIR_PYTHON", "")
	t.Setenv("PATH", t.TempDir())

	srv := NewServer(store, "demo-token")
	req := httptest.NewRequest(http.MethodPost, "/v1/local/run-langgraph-demo", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8787"
	req.Header.Set("Authorization", "Bearer demo-token")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
	}
	for _, name := range []string{"TRAJIR_PYTHON", "python", "python3"} {
		if !strings.Contains(rec.Body.String(), name) {
			t.Errorf("response %q does not mention %s", rec.Body.String(), name)
		}
	}
}
