package redact_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/redact"
)

func TestRedactPayloadSharedCases(t *testing.T) {
	file, err := os.Open(filepath.Join("..", "..", "..", "testdata", "redaction_cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	var cases []struct {
		Name     string         `json:"name"`
		Payload  map[string]any `json:"payload"`
		Expected map[string]any `json:"expected"`
	}
	decoder := json.NewDecoder(file)
	decoder.UseNumber()
	if err := decoder.Decode(&cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no shared redaction cases")
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			if got := redact.RedactPayload("INPUT", tc.Payload); !reflect.DeepEqual(got, tc.Expected) {
				t.Errorf("RedactPayload() = %#v, want %#v", got, tc.Expected)
			}
		})
	}
}

func TestRedactValueNonStringLeafPassesThrough(t *testing.T) {
	if redact.RedactValue("count", 42) != 42 {
		t.Fatal("non-string leaf should pass through unchanged")
	}
	if redact.RedactValue("ok", true) != true {
		t.Fatal("bool leaf should pass through unchanged")
	}
}

func TestRedactValueNativeTokenCounts(t *testing.T) {
	for _, count := range []any{int(4096), uint64(168), float64(120.5)} {
		if got := redact.RedactValue("max_tokens", count); got != count {
			t.Errorf("numeric count (%T) %v became %v", count, count, got)
		}
	}
	if got := redact.RedactValue("max_tokens", json.Number("example")); got != redact.Redacted {
		t.Errorf("invalid JSON number became %v, want redaction", got)
	}
}

func TestRedactValueMatchesPythonSecretShapes(t *testing.T) {
	gcp := "AIzaSyD-" + strings.Repeat("a", 31)
	redacted := []struct{ key, val string }{
		{"key", "sk_live_abc123def456ghi789"},
		{"key", "rk_live_abc123def456ghi789"},
		{"key", "sk_test_abc123def456ghi789"},
		{"key", "rk_test_abc123def456ghi789"},
		{"key", gcp},
		{"config", "postgres://user:s3cret@host/db"},
		{"config", "mongodb+srv://admin:password@cluster"},
		{"config", "redis://default:hunter2@cache.internal:6379"},
		{"config", "amqp://guest:guest@rabbitmq:5672"},
		{"config", "redis://:hunter2@cache.internal:6379"},
		{"db_url", "postgres://user:s3cret@host/db"},
		{"database_url", "mysql://root:pass@localhost/app"},
		{"connection_string", "Server=host;Password=x"},
		{"dsn", "host=db user=app password=secret"},
	}
	for _, tc := range redacted {
		if got := redact.RedactValue(tc.key, tc.val); got != redact.Redacted {
			t.Fatalf("%s %q => %#v", tc.key, tc.val, got)
		}
	}
	kept := []struct{ key, val string }{
		{"url", "https://example.com/path"},
		{"url", "ssh://git@github.com/repo"},
		{"url", "https://api.example.com"},
		{"key", "sk_live_short"},
		{"key", "AIzaTooShort"},
		{"note", "plain text"},
	}
	for _, tc := range kept {
		if got := redact.RedactValue(tc.key, tc.val); got != tc.val {
			t.Fatalf("%s %q => %#v", tc.key, tc.val, got)
		}
	}
}

func TestRedactValueTrajirPrivateKey(t *testing.T) {
	key := "trajir-private-key:" + strings.Repeat("0a", 64)
	for _, v := range []string{
		key,
		"trajir-private-key:" + strings.Repeat("0A", 64),
		"cat rel.key => " + key + "\n",
	} {
		if got := redact.RedactValue("output", v); got != redact.Redacted {
			t.Fatalf("%q => %#v", v, got)
		}
	}
	for _, v := range []string{
		"trajir-private-key:<hex>",
		strings.Repeat("0a", 32),
	} {
		if got := redact.RedactValue("output", v); got != v {
			t.Fatalf("%q => %#v", v, got)
		}
	}
}

func TestRedactValueListRedactsSecretShapedStrings(t *testing.T) {
	out := redact.RedactValue("notes", []any{"benign", "AKIAABCDEFGHIJKLMNOP"})
	list := out.([]any)
	if list[0] != "benign" {
		t.Fatalf("list[0]=%v", list[0])
	}
	if list[1] != redact.Redacted {
		t.Fatalf("list[1]=%v", list[1])
	}
}

func TestRedactPayloadNonMapPayload(t *testing.T) {
	out := redact.RedactPayload("TOOL_CALL", "not a map")
	if out["redacted"] != true {
		t.Fatalf("out=%v", out)
	}
}

func TestRedactProjectionContextNil(t *testing.T) {
	out := redact.RedactProjectionContext(nil)
	if out["redacted"] != true {
		t.Fatalf("out=%v", out)
	}
}

func TestRedactProjectionContextFreeFormDict(t *testing.T) {
	out := redact.RedactProjectionContext(map[string]any{
		"api_key": "shh",
		"note":    "benign",
	})
	if out["redacted"] != nil {
		t.Fatalf("out=%v, should not have redacted=true", out)
	}
	if out["api_key"] != redact.Redacted {
		t.Fatalf("api_key=%v", out["api_key"])
	}
	if out["note"] != "benign" {
		t.Fatalf("note=%v", out["note"])
	}
}

func TestRedactProjectionContextSkipsNonMapItems(t *testing.T) {
	out := redact.RedactProjectionContext(map[string]any{
		"items": []any{"not-a-map", map[string]any{"id": "n1", "kind": "TOOL_CALL", "payload": map[string]any{}}},
	})
	items := out["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items=%v want len 1 (non-map skipped)", items)
	}
}

func TestRedactProjectionContext(t *testing.T) {
	ctx := map[string]any{
		"items": []any{
			map[string]any{
				"id":   "n1",
				"kind": "TOOL_CALL",
				"payload": map[string]any{
					"args": map[string]any{
						"note":    "found it: AKIAABCDEFGHIJKLMNOP",
						"message": "benign",
					},
				},
			},
			map[string]any{
				"id":   "c1",
				"kind": "CONSTRAINT",
				"payload": map[string]any{
					"rule":    "keep",
					"api_key": "x",
				},
			},
			map[string]any{
				"id":      "th1",
				"kind":    "THOUGHT",
				"payload": map[string]any{"text": "private"},
			},
		},
	}
	out := redact.RedactProjectionContext(ctx)
	if out["redacted"] != true {
		t.Fatal("expected redacted flag")
	}
	items := out["items"].([]any)
	byID := map[string]map[string]any{}
	for _, it := range items {
		m := it.(map[string]any)
		byID[m["id"].(string)] = m
	}
	args := byID["n1"]["payload"].(map[string]any)["args"].(map[string]any)
	if args["note"] != redact.Redacted {
		t.Fatalf("note=%v", args["note"])
	}
	if args["message"] != "benign" {
		t.Fatalf("message=%v", args["message"])
	}
	cp := byID["c1"]["payload"].(map[string]any)
	if cp["rule"] != "keep" || cp["api_key"] != redact.Redacted {
		t.Fatalf("constraint payload=%v", cp)
	}
	tp := byID["th1"]["payload"].(map[string]any)
	if tp["redacted"] != true {
		t.Fatalf("thought=%v", tp)
	}
}

// The first 64 hex digits are the Ed25519 seed, which is enough to rebuild
// the key, so a cut or wrapped key must be redacted too.
func TestRedactValuePartialTrajirPrivateKey(t *testing.T) {
	const prefix = "trajir-private-key:"
	for _, v := range []string{
		prefix + strings.Repeat("0a", 32),
		prefix + strings.Repeat("0a", 50) + "0",
		prefix + strings.Repeat("0a", 40) + "\n" + strings.Repeat("0a", 24),
		prefix + strings.Repeat("0a", 8),
	} {
		if got := redact.RedactValue("output", v); got != redact.Redacted {
			t.Fatalf("%q => %#v", v, got)
		}
	}
}
