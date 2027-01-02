package console

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDashboardHomeRollup(t *testing.T) {
	t.Parallel()
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seedEconomy(t, st, "econ-a")
	plain := sampleEvent(KindNodeAppended)
	plain.TrajectoryID = "plain"
	plain.Payload = json.RawMessage(`{"node_id":"n1","kind":"TOOL_CALL"}`)
	if err := st.Append(plain); err != nil {
		t.Fatal(err)
	}

	got, err := st.Dashboard()
	if err != nil {
		t.Fatal(err)
	}
	if got.Savings.TokensAvoidedEstimated == nil || *got.Savings.TokensAvoidedEstimated != 80 {
		t.Fatalf("savings %+v", got.Savings.TokensAvoidedEstimated)
	}
	if len(got.Runs) != 2 {
		t.Fatalf("runs %+v", got.Runs)
	}
	if got.Runs[0].TrajectoryID != "econ-a" || got.Runs[1].TrajectoryID != "plain" {
		t.Fatalf("order %+v", got.Runs)
	}
	if got.Runs[0].EventCount != 3 || got.Runs[0].ProjectionHits != 2 {
		t.Fatalf("econ card %+v", got.Runs[0])
	}
	if got.Runs[0].RawCharLen == nil || *got.Runs[0].RawCharLen != 400 || got.Runs[0].ProjectedCharLen == nil || *got.Runs[0].ProjectedCharLen != 100 {
		t.Fatalf("econ chars %+v", got.Runs[0])
	}
	if got.Runs[0].PromptTokens != nil || got.Runs[0].CompletionTokens != nil || got.Runs[0].Model != "" {
		t.Fatalf("econ usage invented %+v", got.Runs[0])
	}
	if got.Runs[1].TokensAvoidedEstimated != nil || got.Runs[1].EventCount != 1 || got.Runs[1].RawCharLen != nil || got.Runs[1].LatestTokensAvoidedEstimated != nil {
		t.Fatalf("plain card %+v", got.Runs[1])
	}
}

func TestDashboardOrdersRunsByLatestTimestamp(t *testing.T) {
	t.Parallel()
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id string
		ts string
	}{
		{"aaa-old", "2026-01-05T09:00:00Z"},
		{"bbb-tie", "2026-12-26T20:00:00-05:00"},
		{"aaa-tie", "2026-12-27T06:30:00+05:30"},
		{"zzz-new", "2026-12-27T09:00:00Z"},
		{"zzz-new", "2026-02-01T09:00:00Z"},
	} {
		e := sampleEvent(KindNodeAppended)
		e.TrajectoryID, e.TS = tc.id, tc.ts
		if err := st.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(st.Root(), trajectoriesDir, "empty.ndjson"), nil, defaultFilePerm); err != nil {
		t.Fatal(err)
	}
	got, err := st.Dashboard()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"zzz-new", "aaa-tie", "bbb-tie", "aaa-old", "empty"}
	if len(got.Runs) != len(want) {
		t.Fatalf("runs %+v, want %v", got.Runs, want)
	}
	for i, id := range want {
		if got.Runs[i].TrajectoryID != id {
			t.Fatalf("runs %+v, want order %v", got.Runs, want)
		}
	}
}

func TestDashboardHTTP(t *testing.T) {
	t.Parallel()
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seedEconomy(t, st, "econ")
	srv := NewServer(st, "")
	req := httptest.NewRequest(http.MethodGet, "/v1/dashboard", nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var got DashboardView
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Runs) != 1 || got.Runs[0].TrajectoryID != "econ" {
		t.Fatalf("runs %+v", got.Runs)
	}
	if got.Savings.TokensAvoidedEstimated == nil || *got.Savings.TokensAvoidedEstimated != 80 {
		t.Fatalf("savings %+v", got.Savings)
	}
}

func TestDashboardUIShell(t *testing.T) {
	t.Parallel()
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(st, "")
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	html := rr.Body.String()
	for _, want := range []string{
		`id="home"`,
		`id="theme-toggle"`,
		`id="live-toggle"`,
		"Find a run",
		"All runs",
		"Tokens saved (est.)",
		"Show data folder",
		"Open PowerShell here",
		"Light mode",
		"Save on this browser",
		"List price for the illustration",
		`rel="icon"`,
		"/ui/logo.png",
		"/ui/logo_transparent.png",
		`alt="Trajectory IR"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing %q in html", want)
		}
	}
	req2 := httptest.NewRequest(http.MethodGet, "/ui/app.js", nil)
	rr2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr2, req2)
	js := rr2.Body.String()
	for _, want := range []string{
		"/v1/dashboard",
		"renderHome",
		"kindLabel",
		"applyTheme",
		"tickLive",
		`return "none"`,
		"hex-grid",
		"run-index",
		"bindHome",
		"barPct",
		"Run activity",
		"Token check",
		"Latest trim (est.)",
		"Lifetime sum (est.)",
		"List-price illustration",
		"No trim yet",
		"trajir_console_prices",
		"token-scroll",
		"hex unknown",
		"data-pager",
		"Per page",
		"Previous",
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("missing %q in js", want)
		}
	}
	for _, banned := range []string{"pctOf", "billed tokens", "city map"} {
		if strings.Contains(js, banned) {
			t.Fatalf("home js must not contain %q", banned)
		}
	}
	for _, src := range []string{html, js} {
		if strings.Contains(src, "\u2014") || strings.Contains(src, "\u2013") {
			t.Fatal("dashboard copy must not use em or en dashes")
		}
		if strings.Contains(src, "\u00b7") {
			t.Fatal("dashboard copy must not use middle dots")
		}
	}
	if strings.Contains(js, "slice(0, 40)") {
		t.Fatal("overview must page events instead of cutting the list at 40")
	}
}
