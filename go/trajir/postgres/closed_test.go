package postgres

import (
	"errors"
	"testing"
)

func TestClosedLogReturnsErrClosed(t *testing.T) {
	l := &NodeLog{} // what Close leaves behind
	if _, err := l.ListNodes("tr", "te"); !errors.Is(err, ErrClosed) {
		t.Errorf("ListNodes: %v", err)
	}
	if _, err := l.HasTrajectory("tr", "te"); !errors.Is(err, ErrClosed) {
		t.Errorf("HasTrajectory: %v", err)
	}
	if _, err := l.Append("DECISION", nil, nil, "tr", "te", 0); !errors.Is(err, ErrClosed) {
		t.Errorf("Append: %v", err)
	}
}
