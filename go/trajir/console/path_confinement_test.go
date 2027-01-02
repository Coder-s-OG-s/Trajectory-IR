package console

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestStoreRejectsExternalTrajectoryLinks(t *testing.T) {
	t.Parallel()
	for _, linkDir := range []bool{false, true} {
		name := "event-file"
		if linkDir {
			name = "trajectory-directory"
		}
		t.Run(name, func(t *testing.T) {
			st, err := OpenStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			e := sampleEvent(KindNodeAppended)
			e.ID = "outside"
			encoded, err := json.Marshal(e)
			if err != nil {
				t.Fatal(err)
			}
			original := append(encoded, '\n')
			outside := t.TempDir()
			target := filepath.Join(outside, e.TrajectoryID+".ndjson")
			if err := os.WriteFile(target, original, 0o600); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(st.Root(), trajectoriesDir)
			if linkDir {
				// Empty, disposable test directory only.
				if err := os.Remove(dir); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, dir); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
				if _, err := st.ListTrajectories(); err == nil {
					t.Error("listing escaped the configured root")
				}
			} else if err := os.Symlink(target, filepath.Join(dir, e.TrajectoryID+".ndjson")); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			if _, err := st.ReadEvents(e.TrajectoryID); err == nil {
				t.Error("read escaped the trajectory directory")
			}
			e.ID = "append-attempt"
			if err := st.Append(e); err == nil {
				t.Error("append escaped the trajectory directory")
			}
			actual, err := os.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(actual, original) {
				t.Error("external file was modified")
			}
		})
	}
}
