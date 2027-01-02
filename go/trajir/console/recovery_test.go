package console

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDashboardRecoversDamagedRun(t *testing.T) {
	t.Parallel()
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"run-a", "run-b", "run-c"} {
		e := sampleEvent(KindNodeAppended)
		e.TrajectoryID = id
		if err := st.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(st.Root(), trajectoriesDir, "run-b.ndjson")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	// A truncated event, whitespace, an oversize line and an invalid envelope.
	_, err = f.WriteString("{\"schema_version\":\"console-ev\n\n  \r\n" + strings.Repeat("x", (4<<20)+1) + "\n{}\n")
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	next := sampleEvent("future.observation")
	next.ID = "after-damage"
	next.TrajectoryID = "run-b"
	if err := st.Append(next); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(st, "synthetic-token")
	get := func(path string, out any) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer synthetic-token")
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)
		if rr.Code == http.StatusOK && out != nil {
			if err := json.Unmarshal(rr.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
		return rr.Code
	}
	type counts struct {
		TrajectoryID string `json:"trajectory_id"`
		EventCount   int    `json:"event_count"`
		SkippedLines int    `json:"skipped_lines"`
	}
	var dashboard struct {
		Runs    []counts `json:"runs"`
		Savings struct {
			SkippedLines int      `json:"skipped_lines"`
			ByTrajectory []counts `json:"by_trajectory"`
		} `json:"savings"`
	}
	if code := get("/v1/dashboard", &dashboard); code != http.StatusOK {
		t.Fatalf("dashboard status=%d", code)
	}
	if len(dashboard.Runs) != 3 {
		t.Fatalf("runs=%+v", dashboard.Runs)
	}
	for i, r := range dashboard.Runs {
		want := counts{TrajectoryID: []string{"run-a", "run-b", "run-c"}[i], EventCount: 1}
		if i == 1 {
			want.EventCount, want.SkippedLines = 2, 3
		}
		if r != want {
			t.Fatalf("card=%+v want=%+v", r, want)
		}
	}
	if dashboard.Savings.SkippedLines != 3 || len(dashboard.Savings.ByTrajectory) != 3 || dashboard.Savings.ByTrajectory[1].SkippedLines != 3 {
		t.Fatalf("savings=%+v", dashboard.Savings)
	}
	var about struct {
		RunCount     int `json:"run_count"`
		EventCount   int `json:"event_count"`
		SkippedLines int `json:"skipped_lines"`
	}
	if code := get("/v1/about", &about); code != http.StatusOK || about.RunCount != 3 || about.EventCount != 4 || about.SkippedLines != 3 {
		t.Fatalf("about status=%d counts=%+v", code, about)
	}
	if code := get("/v1/trajectories/run-b/events", nil); code != http.StatusBadRequest {
		t.Fatalf("strict event status=%d", code)
	}
	if code := get("/v1/trajectories/run-b/summary", nil); code != http.StatusBadRequest {
		t.Fatalf("strict summary status=%d", code)
	}
	if _, err := st.ReadEvents("run-b"); err == nil || !strings.Contains(err.Error(), "run-b.ndjson") {
		t.Fatalf("strict read error=%v", err)
	}
}

func TestDashboardRecoversAfterAppendToDamagedTail(t *testing.T) {
	t.Parallel()
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := sampleEvent(KindNodeAppended)
	if err := st.Append(e); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(st.Root(), trajectoriesDir, e.TrajectoryID+".ndjson")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"schema_version":"console-ev`)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	view, err := st.Dashboard()
	if err != nil || len(view.Runs) != 1 || view.Runs[0].EventCount != 1 || view.Runs[0].SkippedLines != 1 {
		t.Fatalf("truncated tail: %+v, %v", view, err)
	}
	e.ID = "after-tail"
	if err := st.Append(e); err != nil {
		t.Fatal(err)
	}
	view, err = st.Dashboard()
	if err != nil || len(view.Runs) != 1 || view.Runs[0].EventCount != 2 || view.Runs[0].SkippedLines != 1 {
		t.Fatalf("after append: %+v, %v", view, err)
	}
}

func TestRecoverNDJSONLineLimit(t *testing.T) {
	t.Parallel()
	e := sampleEvent(KindNodeAppended)
	line, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	// Legal JSON padded with spaces: only the physical line length differs.
	near := append(append([]byte(nil), line...), bytes.Repeat([]byte{' '}, maxEventLineBytes-1-len(line))...)
	oversize := append(append([]byte(nil), near...), ' ')
	raw := append(append(append(near, '\n'), oversize...), '\n')
	raw = append(raw, line...) // valid final line with no delimiter
	events, skipped := recoverNDJSON(raw)
	if len(events) != 2 || skipped != 1 {
		t.Fatalf("events=%d skipped=%d", len(events), skipped)
	}
	if _, err := parseNDJSON(raw); err == nil {
		t.Fatal("strict scanner must reject oversize line")
	}
}

func TestAppendSeparatesUnterminatedLine(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"truncated", "valid-no-newline", "valid-with-newline", "empty"} {
		t.Run(name, func(t *testing.T) {
			st, err := OpenStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			e := sampleEvent(KindNodeAppended)
			e.ID = "first"
			line, err := json.Marshal(e)
			if err != nil {
				t.Fatal(err)
			}
			var prefix []byte
			switch name {
			case "truncated":
				prefix = []byte(`{"schema_version":"console-ev`)
			case "valid-no-newline":
				prefix = line
			case "valid-with-newline":
				prefix = append(line, '\n')
			}
			path := filepath.Join(st.Root(), trajectoriesDir, e.TrajectoryID+".ndjson")
			if err := os.WriteFile(path, prefix, 0o644); err != nil {
				t.Fatal(err)
			}
			e.ID = "next"
			if err := st.Append(e); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			wantPrefix := append([]byte(nil), prefix...)
			if len(prefix) > 0 && prefix[len(prefix)-1] != '\n' {
				wantPrefix = append(wantPrefix, '\n')
			}
			encoded, err := json.Marshal(e)
			if err != nil {
				t.Fatal(err)
			}
			want := append(append(wantPrefix, encoded...), '\n')
			if !bytes.Equal(raw, want) {
				t.Fatalf("stored bytes differ: %q want %q", raw, want)
			}
		})
	}
}
