package emit

import (
	"bytes"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type trackingReadCloser struct {
	io.Reader
	closed bool
}

func (t *trackingReadCloser) Close() error {
	t.closed = true
	return nil
}

type cooldownTransport func(*http.Request) (*http.Response, error)

func (f cooldownTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func consoleResponse(status int) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(""))}
}

// Move the retry deadline instead of sleeping through a real 30-second cooldown.
func expireCooldown(sink *HTTPSink) {
	state := stateForHTTPSink(sink)
	state.mu.Lock()
	state.retryAt = time.Now().Add(-time.Second)
	state.mu.Unlock()
}

// Compile guard for the original unkeyed literal shape.
var _ = HTTPSink{"", "", nil}

func TestHTTPSinkCooldown(t *testing.T) {
	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(old)

	calls := 0
	sink := &HTTPSink{
		BaseURL: "http://console.invalid",
		Token:   "secret-token",
		Client: &http.Client{Transport: cooldownTransport(func(*http.Request) (*http.Response, error) {
			calls++
			if calls <= 2 {
				return nil, io.ErrUnexpectedEOF
			}
			return consoleResponse(http.StatusCreated), nil
		})},
	}
	for i := 0; i < 10; i++ {
		SafeEmit(sink, Event{Payload: map[string]any{"marker": "body-not-logged"}})
	}
	if calls != 1 {
		t.Fatalf("offline console received %d requests, want 1", calls)
	}
	if remaining := time.Until(stateForHTTPSink(sink).retryAt); remaining <= 0 || remaining > httpCooldown {
		t.Fatalf("unexpected cooldown: %s", remaining)
	}

	expireCooldown(sink)
	SafeEmit(sink, Event{})
	SafeEmit(sink, Event{})
	if calls != 2 {
		t.Fatalf("failed probe should renew cooldown, got %d requests", calls)
	}
	if count := strings.Count(logs.String(), "paused"); count != 1 {
		t.Fatalf("expected one pause warning, got logs: %s", logs.String())
	}
	if !strings.Contains(logs.String(), io.ErrUnexpectedEOF.Error()) {
		t.Fatalf("expected pause warning to include transport error %q, got logs: %s", io.ErrUnexpectedEOF.Error(), logs.String())
	}
	if strings.Contains(logs.String(), "secret-token") || strings.Contains(logs.String(), "body-not-logged") {
		t.Fatalf("pause warning must not log token or event body, got logs: %s", logs.String())
	}

	expireCooldown(sink)
	SafeEmit(sink, Event{})
	SafeEmit(sink, Event{})
	if calls != 4 {
		t.Fatalf("expected recovered delivery, got %d requests", calls)
	}
	if count := strings.Count(logs.String(), "resumed"); count != 1 {
		t.Fatalf("expected one recovery warning, got logs: %s", logs.String())
	}
}

func TestHTTPSinkHTTP400DoesNotPause(t *testing.T) {
	calls := 0
	sink := &HTTPSink{
		BaseURL: "http://console.invalid",
		Client: &http.Client{Transport: cooldownTransport(func(*http.Request) (*http.Response, error) {
			calls++
			switch calls {
			case 1:
				return nil, io.ErrUnexpectedEOF
			case 2:
				return consoleResponse(http.StatusBadRequest), nil
			default:
				return consoleResponse(http.StatusCreated), nil
			}
		})},
	}
	SafeEmit(sink, Event{})
	expireCooldown(sink)
	if err := sink.Emit(Event{}); err == nil || !strings.Contains(err.Error(), "400") {
		t.Fatalf("expected status 400 error, got %v", err)
	}
	if err := sink.Emit(Event{}); err != nil || calls != 3 {
		t.Fatalf("HTTP response must clear cooldown: calls=%d err=%v", calls, err)
	}
}

func TestHTTPSinkOnlyOneRecoveryProbe(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	sink := &HTTPSink{
		BaseURL: "http://console.invalid",
		Client: &http.Client{Transport: cooldownTransport(func(*http.Request) (*http.Response, error) {
			switch calls.Add(1) {
			case 1:
				return nil, io.ErrUnexpectedEOF
			case 2:
				close(started)
				<-release
			}
			return consoleResponse(http.StatusCreated), nil
		})},
	}
	SafeEmit(sink, Event{})
	expireCooldown(sink)
	done := make(chan struct{})
	go func() {
		defer close(done)
		SafeEmit(sink, Event{})
	}()
	defer func() {
		close(release)
		<-done
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("probe did not start")
	}
	skipped := make(chan struct{})
	go func() {
		defer close(skipped)
		SafeEmit(sink, Event{})
	}()
	select {
	case <-skipped:
	case <-time.After(time.Second):
		t.Fatal("another event blocked behind the probe")
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("concurrent event started another probe: %d requests", got)
	}
}

func TestHTTPSinkErrorWithResponseClosesBodyAndClearsCooldown(t *testing.T) {
	calls := 0
	body := &trackingReadCloser{Reader: strings.NewReader("")}
	redirectErr := errors.New("redirect stopped")
	sink := &HTTPSink{
		BaseURL: "http://console.invalid",
		Client: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return redirectErr
			},
			Transport: cooldownTransport(func(*http.Request) (*http.Response, error) {
				calls++
				switch calls {
				case 1:
					return nil, io.ErrUnexpectedEOF
				case 2:
					return &http.Response{
						StatusCode: http.StatusFound,
						Header:     http.Header{"Location": {"http://console.invalid/next"}},
						Body:       body,
					}, nil
				default:
					return consoleResponse(http.StatusCreated), nil
				}
			}),
		},
	}

	SafeEmit(sink, Event{})
	expireCooldown(sink)
	if err := sink.Emit(Event{}); !errors.Is(err, redirectErr) {
		t.Fatalf("expected redirect error, got %v", err)
	}
	if !body.closed {
		t.Fatal("expected response body to be closed when client.Do returns resp and err")
	}
	if err := sink.Emit(Event{}); err != nil || calls != 3 {
		t.Fatalf("HTTP response with error must clear cooldown: calls=%d err=%v", calls, err)
	}
}

func TestHTTPSinkStateIdentity(t *testing.T) {
	sink := &HTTPSink{"http://same", "", nil}
	other := &HTTPSink{"http://same", "", nil}
	const workers = 64
	start := make(chan struct{})
	results := make(chan *httpSinkState, workers)
	for i := 0; i < workers; i++ {
		go func() {
			<-start
			results <- stateForHTTPSink(sink)
		}()
	}
	close(start)
	first := <-results
	for i := 1; i < workers; i++ {
		if state := <-results; state != first {
			t.Fatal("concurrent access created multiple states for one sink")
		}
	}
	if stateForHTTPSink(other) == first {
		t.Fatal("distinct sinks must not share cooldown state")
	}
}
