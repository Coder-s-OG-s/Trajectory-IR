// Package emit is a small console sink for hosts.
//
// The default is off. A nil Sink does nothing. Sink failures are logged and
// never returned to the durable path. This package does not import the
// console UI.
package emit

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"weak"
)

const SchemaVersion = "console-events-v1"

const (
	KindNodeAppended     = "node.appended"
	KindSealCreated      = "seal.created"
	KindContextProjected = "context.projected"
	KindExportCompleted  = "export.completed"
	KindImportCompleted  = "import.completed"
	KindAuditCompleted   = "audit.completed"
	ObservationBudget    = 50000
)

// Event is one console-events-v1 object.
type Event struct {
	SchemaVersion string         `json:"schema_version"`
	ID            string         `json:"id"`
	TS            string         `json:"ts"`
	Kind          string         `json:"kind"`
	Source        string         `json:"source"`
	TrajectoryID  string         `json:"trajectory_id"`
	TenantID      string         `json:"tenant_id,omitempty"`
	Runtime       string         `json:"runtime,omitempty"`
	Payload       map[string]any `json:"payload"`
}

// Sink accepts one event. Implementations must be safe to call after a
// successful node append or package write.
type Sink interface {
	Emit(Event) error
}

// SinkFunc adapts a function to Sink.
type SinkFunc func(Event) error

func (f SinkFunc) Emit(e Event) error {
	if f == nil {
		return nil
	}
	return f(e)
}

// FileSink appends NDJSON under Dir/trajectories/<id>.ndjson, the same layout
// the console store reads.
type FileSink struct {
	Dir string
	mu  sync.Mutex
}

func (f *FileSink) Emit(e Event) error {
	if f == nil || strings.TrimSpace(f.Dir) == "" {
		return errors.New("emit: file sink data dir required")
	}
	e = normalize(e)
	if err := validTrajectoryID(e.TrajectoryID); err != nil {
		return err
	}
	if e.Kind == KindExportCompleted {
		if src, _ := e.Payload["path"].(string); strings.TrimSpace(src) != "" {
			if rel, err := StagePackage(f.Dir, e.TrajectoryID, src, e.ID); err == nil && rel != "" {
				e.Payload["console_path"] = rel
			}
		}
	}
	dir := filepath.Join(f.Dir, "trajectories")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, e.TrajectoryID+".ndjson")
	f.mu.Lock()
	defer f.mu.Unlock()
	fh, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer fh.Close()
	_, err = fh.Write(append(line, '\n'))
	return err
}

// HTTPSink POSTs one event to BaseURL/v1/events. Transport outages are
// best-effort: events are dropped during a cooldown, not queued for replay.
type HTTPSink struct {
	BaseURL string
	Token   string
	Client  *http.Client
}

// Keep cooldown state outside HTTPSink so existing unkeyed literals still compile.
// Weak keys and cleanup avoid retaining sinks solely because they emitted events.
type httpSinkState struct {
	mu      sync.Mutex
	retryAt time.Time
	probing bool
}

var httpSinkStates sync.Map // weak.Pointer[HTTPSink] -> *httpSinkState

func stateForHTTPSink(h *HTTPSink) *httpSinkState {
	defer runtime.KeepAlive(h)
	key := weak.Make(h)
	if state, ok := httpSinkStates.Load(key); ok {
		return state.(*httpSinkState)
	}
	state, loaded := httpSinkStates.LoadOrStore(key, &httpSinkState{})
	if !loaded {
		runtime.AddCleanup(h, func(key weak.Pointer[HTTPSink]) {
			httpSinkStates.Delete(key)
		}, key)
	}
	return state.(*httpSinkState)
}

const httpCooldown = 30 * time.Second

func (h *HTTPSink) Emit(e Event) error {
	if h == nil || strings.TrimSpace(h.BaseURL) == "" {
		return errors.New("emit: http sink url required")
	}

	defer runtime.KeepAlive(h)
	state := stateForHTTPSink(h)

	// Guard only cooldown state, never the network request.
	state.mu.Lock()
	probe := !state.retryAt.IsZero()
	if state.probing || (probe && time.Now().Before(state.retryAt)) {
		state.mu.Unlock()
		return nil
	}
	if probe {
		state.probing = true
	}
	state.mu.Unlock()

	var transportErr error
	responded := false
	defer func() {
		if transportErr == nil && !probe {
			return
		}
		transition := ""
		state.mu.Lock()
		if transportErr != nil && (probe || state.retryAt.IsZero()) {
			if state.retryAt.IsZero() {
				transition = "paused"
			}
			state.retryAt = time.Now().Add(httpCooldown)
		} else if probe && responded {
			state.retryAt = time.Time{}
			transition = "resumed"
		}
		if probe {
			state.probing = false
		}
		state.mu.Unlock()
		switch transition {
		case "paused":
			log.Printf("console http sink paused for %s: %v", httpCooldown, transportErr)
		case "resumed":
			log.Print("console http sink resumed")
		}
	}()

	e = normalize(e)
	body, err := json.Marshal(e)
	if err != nil {
		return err
	}
	url := strings.TrimRight(h.BaseURL, "/") + "/v1/events"
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if h.Token != "" {
		req.Header.Set("Authorization", "Bearer "+h.Token)
	}
	client := h.Client
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		if resp != nil {
			// A redirect policy can reject an HTTP response.
			_ = resp.Body.Close()
			responded = true
			return err
		}
		transportErr = err
		return nil
	}
	responded = true
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("emit: console http status %d", resp.StatusCode)
	}
	return nil
}

// FromEnv returns a sink when TRAJIR_CONSOLE_SINK is file or http.
// Any other value, including empty, returns nil.
func FromEnv() Sink {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("TRAJIR_CONSOLE_SINK"))) {
	case "file":
		return &FileSink{Dir: os.Getenv("TRAJIR_CONSOLE_DATA")}
	case "http":
		url := strings.TrimSpace(os.Getenv("TRAJIR_CONSOLE_URL"))
		if url == "" {
			url = "http://127.0.0.1:8787"
		}
		return &HTTPSink{BaseURL: url, Token: os.Getenv("TRAJIR_CONSOLE_TOKEN")}
	default:
		return nil
	}
}

// SafeEmit fills the envelope and logs sink errors. It does not return them.
// A panic inside the sink is recovered.
func SafeEmit(s Sink, e Event) {
	if s == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			log.Printf("console sink: %v", r)
		}
	}()
	if err := s.Emit(normalize(e)); err != nil {
		log.Printf("console sink: %v", err)
	}
}

// PackageFact is the payload for export.completed or import.completed.
type PackageFact struct {
	Kind         string
	TrajectoryID string
	TenantID     string
	Path         string
	Mode         string
	Redacted     *bool
	Bytes        int64
	MemberCount  int
	NodeCount    int
	OK           *bool
	Error        string
	Source       string
	Runtime      string
}

// AuditFact is the payload for audit.completed (trajir verify).
type AuditFact struct {
	TrajectoryID string
	TenantID     string
	Path         string
	OK           bool
	Findings     []any
	Source       string
	Runtime      string
}

// NoteAudit emits one trajir verify / evidence auditor event. Nil sink is a no-op.
func NoteAudit(s Sink, f AuditFact) {
	payload := map[string]any{
		"path": f.Path,
		"ok":   f.OK,
	}
	if f.Findings != nil {
		payload["findings"] = f.Findings
	}
	source := f.Source
	if source == "" {
		source = "cli"
	}
	runtime := f.Runtime
	if runtime == "" {
		runtime = "trajir-verify"
	}
	SafeEmit(s, Event{
		Kind:         KindAuditCompleted,
		Source:       source,
		Runtime:      runtime,
		TrajectoryID: f.TrajectoryID,
		TenantID:     f.TenantID,
		Payload:      payload,
	})
}

// NotePackage emits one package event. Nil sink is a no-op.
func NotePackage(s Sink, f PackageFact) {
	payload := map[string]any{
		"path":         f.Path,
		"mode":         f.Mode,
		"bytes":        f.Bytes,
		"member_count": f.MemberCount,
		"node_count":   f.NodeCount,
	}
	if f.Redacted != nil {
		payload["redacted"] = *f.Redacted
	}
	if f.OK != nil {
		if f.Kind == KindImportCompleted {
			payload["verify_ok"] = *f.OK
		} else {
			payload["ok"] = *f.OK
		}
	}
	if f.Error != "" {
		payload["error"] = f.Error
	}
	source := f.Source
	if source == "" {
		source = "go"
	}
	SafeEmit(s, Event{
		Kind:         f.Kind,
		Source:       source,
		Runtime:      f.Runtime,
		TrajectoryID: f.TrajectoryID,
		TenantID:     f.TenantID,
		Payload:      payload,
	})
}

// ProjectionFact is the payload for context.projected.
type ProjectionFact struct {
	TrajectoryID     string
	TenantID         string
	StepN            int
	Budget           int
	Metric           string
	SizeUnits        int
	RawSizeUnits     int
	IncludedIDs      []string
	DroppedIDs       []string
	RawCharLen       int
	ProjectedCharLen int
	Source           string
	Runtime          string
}

// NoteProjection emits one context.projected event. Nil sink is a no-op.
func NoteProjection(s Sink, f ProjectionFact) {
	budget := f.Budget
	if budget == 0 {
		budget = ObservationBudget
	}
	metric := f.Metric
	if metric == "" {
		metric = "rfc8785_bytes"
	}
	included := f.IncludedIDs
	if included == nil {
		included = []string{}
	}
	dropped := f.DroppedIDs
	if dropped == nil {
		dropped = []string{}
	}
	payload := map[string]any{
		"budget":             budget,
		"metric":             metric,
		"size_units":         f.SizeUnits,
		"included_ids":       included,
		"dropped_ids":        dropped,
		"raw_size_units":     f.RawSizeUnits,
		"raw_char_len":       f.RawCharLen,
		"projected_char_len": f.ProjectedCharLen,
	}
	if f.StepN > 0 {
		payload["step_n"] = f.StepN
	}
	source := f.Source
	if source == "" {
		source = "go"
	}
	SafeEmit(s, Event{
		Kind:         KindContextProjected,
		Source:       source,
		Runtime:      f.Runtime,
		TrajectoryID: f.TrajectoryID,
		TenantID:     f.TenantID,
		Payload:      payload,
	})
}

func normalize(e Event) Event {
	if e.SchemaVersion == "" {
		e.SchemaVersion = SchemaVersion
	}
	if e.ID == "" {
		e.ID = newID()
	}
	if e.TS == "" {
		e.TS = time.Now().UTC().Format(time.RFC3339)
	}
	if e.Source == "" {
		e.Source = "go"
	}
	if e.Payload == nil {
		e.Payload = map[string]any{}
	}
	return e
}

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}

func validTrajectoryID(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("emit: trajectory_id required")
	}
	if strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") || len(id) > 200 {
		return errors.New("emit: bad trajectory_id")
	}
	return nil
}
