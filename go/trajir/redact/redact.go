// Package redact implements shared secret/thought scrubbing for export and projection (R08).
package redact

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
)

var (
	secretKeyRE = regexp.MustCompile(`(?i)(` +
		`password|passwd|pass[_-]?phrase|secret|api[_-]?key|access[_-]?key|` +
		`authorization|credential|private[_-]?key|` +
		`database[_-]?url|connection[_-]?string|db[_-]?url|dsn` +
		`)`)
	// Split names to recognize author metadata without weakening auth matching.
	keySeparatorRE     = regexp.MustCompile(`[^a-zA-Z0-9]+`)
	camelCaseRE        = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	acronymRE          = regexp.MustCompile(`([A-Z])([A-Z][a-z])`)
	tokenCountSuffixRE = regexp.MustCompile(`(?:(?i:[_-]tokens)|Tokens)\z`)
	credentialTokenRE  = regexp.MustCompile(`(?i)otp|csrf|access|refresh|reset|session`)
	secretValRE        = regexp.MustCompile(
		`AKIA[0-9A-Z]{16}` +
			`|[Bb]earer\s+[A-Za-z0-9\-_.=]{10,}` +
			`|gh[pousr]_[A-Za-z0-9]{20,}` +
			`|sk-[A-Za-z0-9]{20,}` +
			`|[sr]k_live_[A-Za-z0-9]{8,}` +
			`|[sr]k_test_[A-Za-z0-9]{8,}` +
			`|xox[baprs]-[A-Za-z0-9-]{10,}` +
			`|AIza[0-9A-Za-z_-]{35}` +
			`|-----BEGIN[ A-Z]*PRIVATE KEY-----` +
			`|trajir-private-key:[0-9a-fA-F]{16,}` +
			`|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}` +
			`|[a-zA-Z][a-zA-Z0-9+.-]*://[^:@\s]*:[^@\s]+@`,
	)
)

const Redacted = "[REDACTED]"

func isAuthorWord(word string) bool {
	switch strings.ToLower(word) {
	case "author", "authors", "authored", "authorship":
		return true
	default:
		return false
	}
}

func hasAuthKey(key string) bool {
	if !strings.Contains(strings.ToLower(key), "auth") {
		return false
	}
	for _, part := range keySeparatorRE.Split(key, -1) {
		if isAuthorWord(part) {
			continue
		}
		words := acronymRE.ReplaceAllString(part, "${1}_${2}")
		words = camelCaseRE.ReplaceAllString(words, "${1}_${2}")
		// Rejoin the other words to retain substring matching across case changes.
		var remaining strings.Builder
		for _, word := range strings.Split(words, "_") {
			if isAuthorWord(word) {
				remaining.WriteByte('_')
			} else {
				remaining.WriteString(word)
			}
		}
		if strings.Contains(strings.ToLower(remaining.String()), "auth") {
			return true
		}
	}
	return false
}

func isSecretKey(key string, value any) bool {
	if secretKeyRE.MatchString(key) || hasAuthKey(key) {
		return true
	}

	if strings.EqualFold(key, "tokenizer") {
		return false
	}

	// Ignore only the count suffix so other secret markers still apply.
	if suffix := tokenCountSuffixRE.FindStringIndex(key); suffix != nil && suffix[0] > 0 && isNumeric(value) &&
		!credentialTokenRE.MatchString(key[:suffix[0]]) {
		key = key[:suffix[0]]
	}
	return strings.Contains(strings.ToLower(key), "token")
}

func isNumeric(value any) bool {
	// Trajectory payloads decoded from JSON can keep numbers as json.Number.
	if number, ok := value.(json.Number); ok {
		_, err := json.Marshal(number)
		return number != "" && err == nil
	}
	switch reflect.ValueOf(value).Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64:
		return true
	default:
		return false
	}
}

// RedactValue scrubs a value by key name or secret-shaped string.
func RedactValue(key string, value any) any {
	if isSecretKey(key, value) {
		return Redacted
	}
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, child := range v {
			out[k] = RedactValue(k, child)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = RedactValue(key, child)
		}
		return out
	case string:
		if secretValRE.MatchString(v) {
			return Redacted
		}
		return v
	default:
		return value
	}
}

// RedactPayload scrubs a node payload for projection/export.
func RedactPayload(kind string, payload any) map[string]any {
	if kind == "THOUGHT" {
		return map[string]any{"redacted": true}
	}
	if m, ok := payload.(map[string]any); ok {
		out := make(map[string]any, len(m))
		for k, v := range m {
			out[k] = RedactValue(k, v)
		}
		return out
	}
	return map[string]any{"redacted": true}
}

// RedactProjectionContext scrubs a projector-style context map (items list).
func RedactProjectionContext(context map[string]any) map[string]any {
	if context == nil {
		return map[string]any{"redacted": true}
	}
	rawItems, ok := context["items"].([]any)
	if !ok {
		// Free-form dict: redact top-level keys.
		out := make(map[string]any, len(context))
		for k, v := range context {
			out[k] = RedactValue(k, v)
		}
		return out
	}
	newItems := make([]any, 0, len(rawItems))
	for _, it := range rawItems {
		item, ok := it.(map[string]any)
		if !ok {
			continue
		}
		kind, _ := item["kind"].(string)
		cp := make(map[string]any, len(item))
		for k, v := range item {
			cp[k] = v
		}
		cp["payload"] = RedactPayload(kind, item["payload"])
		newItems = append(newItems, cp)
	}
	out := make(map[string]any, len(context)+1)
	for k, v := range context {
		out[k] = v
	}
	out["items"] = newItems
	out["redacted"] = true
	return out
}
