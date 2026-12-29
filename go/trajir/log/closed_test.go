package nodelog

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestCallsAfterCloseReturnErrClosed(t *testing.T) {
	l, err := Open(filepath.Join(t.TempDir(), "nodes.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := l.Close(); err != nil {
			t.Fatalf("close %d: %v", i+1, err)
		}
	}
	step := 1
	calls := map[string]func() error{
		"Append": func() error { _, err := l.Append("DECISION", &step, nil, "tr", "te", 0); return err },
		"AppendMany": func() error {
			return l.AppendMany([]AppendItem{{Kind: "DECISION", TrajectoryID: "tr", TenantID: "te"}})
		},
		"ClaimToolCall":       func() error { _, err := l.ClaimToolCall(1, nil, "tr", "te", 0); return err },
		"Has":                 func() error { _, err := l.Has("tr", "te", 1, "DECISION", nil); return err },
		"HasAllTenants":       func() error { _, err := l.HasAllTenants("tr", 1, "DECISION", nil); return err },
		"GetNodePayload":      func() error { _, _, err := l.GetNodePayload("tr", "te", &step, 0, "DECISION"); return err },
		"Count":               func() error { _, err := l.Count("id"); return err },
		"HasTrajectory":       func() error { _, err := l.HasTrajectory("tr", "te"); return err },
		"GetKindPayload":      func() error { _, _, err := l.GetKindPayload("tr", "te", 1, "DECISION"); return err },
		"CountByKind":         func() error { _, err := l.CountByKind("tr", "te"); return err },
		"ListNodes":           func() error { _, err := l.ListNodes("tr", "te"); return err },
		"ListNodesPage":       func() error { _, err := l.ListNodesPage("tr", "te", 1, 0); return err },
		"ListNodesAllTenants": func() error { _, err := l.ListNodesAllTenants("tr"); return err },
		"ListStepNodes":       func() error { _, err := l.ListStepNodes("tr", "te", 1); return err },
		"ListTrajectories":    func() error { _, err := l.ListTrajectories(); return err },
	}
	for name, call := range calls {
		if err := call(); !errors.Is(err, ErrClosed) {
			t.Errorf("%s after Close: got %v, want ErrClosed", name, err)
		}
	}
}

func TestListRejectsEmptyTenant(t *testing.T) {
	l, err := Open(filepath.Join(t.TempDir(), "nodes.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	if _, err := l.ListNodes("tr", ""); err == nil {
		t.Error("ListNodes accepted an empty tenant")
	}
	if _, err := l.ListStepNodes("tr", "", 1); err == nil {
		t.Error("ListStepNodes accepted an empty tenant")
	}
}
