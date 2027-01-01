package client

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/effects"
	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/emit"
)

func TestToolConsoleReadsOnlyCurrentStep(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nodes.sqlite")
	var got []emit.Event
	tr, err := OpenTrajectory("tenant", "run", Options{WorkDir: dir, NodesPath: path, ConsoleSink: emit.SinkFunc(func(e emit.Event) error { got = append(got, e); return nil })})
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	for _, step := range []int{1, 2} {
		for seq, kind := range []string{"TOOL_CALL", "TOOL_RESULT", "TOOL_CALL"} {
			if _, err := tr.log.Append(kind, &step, map[string]any{"tool": "echo"}, "run", "tenant", seq+2); err != nil {
				t.Fatal(err)
			}
		}
	}
	tr.emitToolNodes(2, 2, effects.PURE)
	if len(got) != 2 {
		t.Fatalf("events=%v", got)
	}
	expected := append([]emit.Event(nil), got...)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// A full-run read would decode the unrelated step and fail.
	if _, err := db.Exec(`UPDATE nodes SET payload_json='invalid json' WHERE step_n=1`); err != nil {
		t.Fatal(err)
	}
	got = nil
	tr.emitToolNodes(2, 2, effects.PURE)
	if len(got) != len(expected) {
		t.Fatalf("got %d events, want %d", len(got), len(expected))
	}
	for i, e := range got {
		if !reflect.DeepEqual(e.Payload, expected[i].Payload) || e.Kind != expected[i].Kind {
			t.Fatalf("event changed: %+v", e)
		}
		if e.Payload["step_n"] != 2 {
			t.Fatalf("wrong step: %+v", e)
		}
	}
}
