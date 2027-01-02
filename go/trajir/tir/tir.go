// Package tir implements portable .tir package export and import for the Go IR core.
//
// Layout and semantics match pkg/trajectory_ir/package/tir.py (README §9):
//
//	manifest.json
//	nodes.ndjson
//	seals.json
//	artifacts-manifest.json
//	COMPAT.json
//	artifacts/cas/<shard>/<hash>   // fat only
//	SIGNATURE                      // optional; trajir-pkg-sig-v1 (README §9.1)
//
// Unsigned packages remain valid by default. When SIGNATURE is present, Load
// verifies it (fail closed on tamper). Sign/Verify implement the package
// signature scheme; see signature.go.
package tir

import (
	"archive/zip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/cas"
	nodelog "github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/log"
	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/nodes"
	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/redact"
)

// Package format constants match the Python reference.
const (
	PackageFormatVersion = "0.1"
	// RuntimeVersion is this reader. It matches pyproject.toml. A package
	// min_runtime may be older than this. It must not be newer.
	RuntimeVersion = "0.4.1"

	MaxZipEntries             = 10_000
	MaxUncompressedEntryBytes = 32 * 1024 * 1024  // 32 MiB
	MaxTotalUncompressedBytes = 128 * 1024 * 1024 // 128 MiB
	MaxNodes                  = 100_000
	MaxSeals                  = 100_000
	MaxArtifacts              = 10_000
)

// Mode is the package mode: thin (no embedded bytes) or fat (CAS artifacts).
type Mode string

const (
	ModeThin Mode = "thin"
	ModeFat  Mode = "fat"
)

// COMPAT is written into every package (same keys as Python).
var COMPAT = map[string]string{
	"package_format":      PackageFormatVersion,
	"min_runtime":         "0.1.0",
	"node_id_scheme":      "sha256(tenant|trajectory|step|seq|kind|payload_hash)",
	"payload_hash_scheme": "sha256(rfc8785(payload))",
}

var requiredMembers = []string{
	"manifest.json",
	"nodes.ndjson",
	"seals.json",
	"artifacts-manifest.json",
	"COMPAT.json",
}

// Sentinel errors (compare with errors.Is / errors.As).
var (
	ErrTir          = errors.New("tir")
	ErrVerification = errors.New("tir verification")
	ErrLimit        = errors.New("tir limit")
	ErrUnsafePath   = errors.New("tir unsafe path")
	// ErrFormat means the package names a package_format this reader does
	// not implement, or the format fields are missing or disagree.
	ErrFormat = errors.New("tir unsupported format")
	// ErrRuntime means COMPAT.json min_runtime is newer than this reader,
	// or the field is present but not MAJOR.MINOR.PATCH.
	ErrRuntime = errors.New("tir runtime")
)

// ArtifactRef is one artifact entry for thin or fat packages.
type ArtifactRef struct {
	LogicalPath string
	ContentHash string
	URI         *string
	Size        *int
}

// Package is an in-memory representation of a (usually verified) .tir zip.
type Package struct {
	Manifest          map[string]any
	Nodes             []map[string]any
	Seals             []map[string]any
	ArtifactsManifest []map[string]any
	ArtifactBytes     map[string][]byte // content_hash -> bytes (fat only)
	// Signature is set when the package has a valid SIGNATURE member (nil if unsigned).
	Signature *SignatureInfo
}

// ExportOptions configure Export.
type ExportOptions struct {
	Mode          Mode
	TenantID      *string // when set, only that tenant's nodes are exported
	Artifacts     []ArtifactRef
	ArtifactBytes map[string][]byte // content_hash -> bytes (required for fat)
	CAS           cas.Store
	// SignKey, when set, must be a full ed25519 private key (64 bytes). Export then
	// writes SIGNATURE after the zip (README §9.1). A non-empty key of the wrong
	// length fails closed; it does not silently produce an unsigned package.
	SignKey    ed25519.PrivateKey
	SignerMeta SignerMeta
	// OnExported, when set, runs after the package file is written.
	// A panic in the observer is logged. It does not change the export result.
	OnExported func(ExportNotice)
	// Redacted, when true, strips thoughts and fields that match a secret-like
	// key name or value shape before export (matches export_tir(redacted=True)
	// in the Python reference). This is a keyword/pattern heuristic, not a
	// general secret scanner: it will not catch every secret, so redacted
	// output still needs a human review pass before being shared outside the
	// tenant. Fat mode is forced down to thin in redacted output since
	// embedded artifact bytes may themselves hold secrets.
	Redacted bool
}

// ExportNotice describes one finished Export for an optional observer.
type ExportNotice struct {
	Path        string
	Mode        string
	Redacted    bool
	Bytes       int64
	MemberCount int
	NodeCount   int
	OK          bool
	Error       string
}

// contentHash returns SHA-256 hex of data.
func contentHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func safeZipName(name string) error {
	// Match Python _safe_zip_name: reject absolute paths, ".." segments, odd artifacts/.
	if name == "" || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "\\") {
		return fmt.Errorf("%w: %q", ErrUnsafePath, name)
	}
	parts := strings.Split(strings.ReplaceAll(name, "\\", "/"), "/")
	if len(parts) > 0 && parts[0] == "" {
		return fmt.Errorf("%w: %q", ErrUnsafePath, name)
	}
	for _, p := range parts {
		if p == ".." {
			return fmt.Errorf("%w: %q", ErrUnsafePath, name)
		}
	}
	if strings.HasPrefix(name, "artifacts/") && name != "artifacts/" && !strings.HasPrefix(name, "artifacts/cas/") {
		return fmt.Errorf("%w: unexpected artifact path %q", ErrVerification, name)
	}
	return nil
}

func marshalPretty(v any) ([]byte, error) {
	// sort_keys=True equivalent: encoding/json sorts map keys.
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func marshalLine(v any) ([]byte, error) {
	// Compact JSON with sorted map keys while keeping large whole floats as ".0".
	b, err := nodes.MarshalJSON(v)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func asString(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

func asInt(v any) (int, error) {
	switch n := v.(type) {
	case int:
		return n, nil
	case int64:
		return int(n), nil
	case float64:
		return int(n), nil
	case json.Number:
		i, err := n.Int64()
		return int(i), err
	default:
		return 0, fmt.Errorf("want int, got %T", v)
	}
}

func asStepN(v any) (*int, error) {
	if v == nil {
		return nil, nil
	}
	i, err := asInt(v)
	if err != nil {
		return nil, err
	}
	return &i, nil
}

func decodeNodeLine(line string) (map[string]any, error) {
	rec, err := nodes.DecodeObject([]byte(line))
	if err != nil {
		return nil, err
	}
	for k, v := range rec {
		if k == "payload" {
			continue
		}
		rec[k] = coerceJSONNumbers(v)
	}
	return rec, nil
}

func coerceJSONNumbers(v any) any {
	switch n := v.(type) {
	case json.Number:
		f, err := n.Float64()
		if err != nil {
			return n
		}
		s := string(n)
		if !strings.ContainsAny(s, ".eE") && strconv.FormatFloat(f, 'f', -1, 64) != s {
			return n
		}
		return f
	case map[string]any:
		for k, child := range n {
			n[k] = coerceJSONNumbers(child)
		}
		return n
	case []any:
		for i := range n {
			n[i] = coerceJSONNumbers(n[i])
		}
		return n
	default:
		return v
	}
}

func asPayload(v any) (map[string]any, error) {
	if v == nil {
		return map[string]any{}, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("payload must be an object, got %T", v)
	}
	return m, nil
}

// redactNodeRecord returns a copy of a node record with thoughts/secrets
// stripped, matching Python's _redact_node. payload_hash and id are
// recomputed from the redacted payload since export produces a new,
// differently-hashed package; ts is carried over unchanged (wall clock is
// never part of node identity).
func redactNodeRecord(rec map[string]any) (map[string]any, error) {
	kind, _ := asString(rec["kind"])
	payload, err := asPayload(rec["payload"])
	if err != nil {
		return nil, err
	}
	var newPayload map[string]any
	if kind == "PROJECT_CONTEXT" {
		newPayload = redact.RedactProjectionContext(payload)
	} else {
		newPayload = redact.RedactPayload(kind, payload)
	}
	tenant, _ := asString(rec["tenant_id"])
	traj, _ := asString(rec["trajectory_id"])
	stepN, err := asStepN(rec["step_n"])
	if err != nil {
		return nil, err
	}
	seq, err := asInt(rec["seq"])
	if err != nil {
		return nil, err
	}
	ph, err := nodes.PayloadHash(newPayload)
	if err != nil {
		return nil, err
	}
	id, err := nodes.NodeID(tenant, traj, stepN, seq, kind, ph)
	if err != nil {
		return nil, err
	}
	var ts float64
	if v, ok := nodes.AsFloat64(rec["ts"]); ok {
		ts = v
	}
	return map[string]any{
		"id":            id,
		"trajectory_id": traj,
		"tenant_id":     tenant,
		"step_n":        rec["step_n"],
		"seq":           seq,
		"kind":          kind,
		"payload":       newPayload,
		"ts":            ts,
		"payload_hash":  ph,
	}, nil
}

// verifyNodeRecord recomputes id from fields; fails on mismatch.
func verifyNodeRecord(rec map[string]any) error {
	payload, err := asPayload(rec["payload"])
	if err != nil {
		return fmt.Errorf("%w: node %v: %v", ErrVerification, rec["id"], err)
	}
	ph, err := nodes.PayloadHash(payload)
	if err != nil {
		return fmt.Errorf("%w: node %v: %v", ErrVerification, rec["id"], err)
	}
	tenant, _ := asString(rec["tenant_id"])
	traj, _ := asString(rec["trajectory_id"])
	kind, _ := asString(rec["kind"])
	stepN, err := asStepN(rec["step_n"])
	if err != nil {
		return fmt.Errorf("%w: node %v: step_n: %v", ErrVerification, rec["id"], err)
	}
	seq, err := asInt(rec["seq"])
	if err != nil {
		return fmt.Errorf("%w: node %v: seq: %v", ErrVerification, rec["id"], err)
	}
	expected, err := nodes.NodeID(tenant, traj, stepN, seq, kind, ph)
	if err != nil {
		return fmt.Errorf("%w: node %v: %v", ErrVerification, rec["id"], err)
	}
	got, _ := asString(rec["id"])
	if got != expected {
		return fmt.Errorf(
			"%w: node id mismatch kind=%s seq=%d recorded=%s expected=%s",
			ErrVerification, kind, seq, got, expected,
		)
	}
	if raw, ok := rec["payload_hash"]; ok {
		if s, _ := asString(raw); s != "" && s != ph {
			return fmt.Errorf(
				"%w: payload_hash mismatch for node %s: recorded=%s expected=%s",
				ErrVerification, got, s, ph,
			)
		}
	}
	return nil
}

func verifySingleTenant(manifest map[string]any, nodeList []map[string]any) error {
	var seen string
	haveSeen := false
	for _, n := range nodeList {
		tid, _ := asString(n["tenant_id"])
		if !haveSeen {
			seen, haveSeen = tid, true
			continue
		}
		if tid != seen {
			return fmt.Errorf("%w: package contains mixed tenant_id values", ErrVerification)
		}
	}
	if mTenant, ok := asString(manifest["tenant_id"]); ok && mTenant != "" && mTenant != seen {
		return fmt.Errorf("%w: manifest tenant_id %q does not match node tenant_id %q", ErrVerification, mTenant, seen)
	}
	return nil
}

func sealsFromNodes(nodeList []map[string]any) ([]map[string]any, error) {
	seals := make([]map[string]any, 0)
	for _, n := range nodeList {
		kind, _ := asString(n["kind"])
		if kind != "DECISION" {
			continue
		}
		payload, err := asPayload(n["payload"])
		if err != nil {
			return nil, err
		}
		ph, err := nodes.PayloadHash(payload)
		if err != nil {
			return nil, err
		}
		id, _ := asString(n["id"])
		seq, err := asInt(n["seq"])
		if err != nil {
			return nil, err
		}
		seals = append(seals, map[string]any{
			"type":         "DECISION_SEAL",
			"node_id":      id,
			"step_n":       n["step_n"],
			"seq":          seq,
			"content_hash": ph,
		})
	}
	return seals, nil
}

func ensureArtifactsInCAS(store cas.Store, artifacts []ArtifactRef) error {
	var missing []string
	for _, a := range artifacts {
		h, err := cas.NormalizeHash(a.ContentHash)
		if err != nil {
			return fmt.Errorf("%w: artifact content_hash invalid: %v", ErrTir, err)
		}
		// Stores that can report a lookup error (S3) must not turn an
		// outage into "missing".
		if ex, ok := store.(interface {
			Exists(string) (bool, error)
		}); ok {
			found, err := ex.Exists(h)
			if err != nil {
				return fmt.Errorf("%w: CAS lookup for %s: %w", ErrTir, h, err)
			}
			if !found {
				missing = append(missing, h)
			}
			continue
		}
		if !store.Has(h) {
			missing = append(missing, h)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: CAS missing content hashes required by package: %s", cas.ErrNotFound, strings.Join(missing, ", "))
	}
	return nil
}

var signExport = Sign

var beforeExportReplace func() error

// Export writes a .tir zip for trajectoryID from nodeLog.
func Export(nodeLog *nodelog.NodeLog, trajectoryID, dest string, opts ExportOptions) (string, error) {
	if nodeLog == nil {
		return "", fmt.Errorf("%w: nil NodeLog", ErrTir)
	}
	mode := opts.Mode
	if mode == "" {
		mode = ModeThin
	}
	if mode != ModeThin && mode != ModeFat {
		return "", fmt.Errorf("%w: unsupported mode %q; use thin or fat", ErrTir, mode)
	}
	if len(opts.SignKey) != 0 && len(opts.SignKey) != ed25519.PrivateKeySize {
		return "", fmt.Errorf("%w: invalid ed25519 private key size", ErrSignature)
	}

	var nodeList []map[string]any
	var err error
	if opts.TenantID != nil {
		nodeList, err = nodeLog.ListNodes(trajectoryID, *opts.TenantID)
	} else {
		nodeList, err = nodeLog.ListNodesAllTenants(trajectoryID)
	}
	if err != nil {
		return "", err
	}
	if len(nodeList) == 0 {
		return "", fmt.Errorf("%w: no nodes for trajectory_id=%q", ErrTir, trajectoryID)
	}

	exportTenant, _ := asString(nodeList[0]["tenant_id"])
	for _, n := range nodeList {
		tid, _ := asString(n["tenant_id"])
		if tid != exportTenant {
			return "", fmt.Errorf(
				"%w: trajectory contains mixed tenant_id values; pass TenantID to scope export",
				ErrTir,
			)
		}
		if err := verifyNodeRecord(n); err != nil {
			return "", err
		}
	}

	if opts.Redacted {
		redactedList := make([]map[string]any, 0, len(nodeList))
		for _, n := range nodeList {
			rn, err := redactNodeRecord(n)
			if err != nil {
				return "", err
			}
			redactedList = append(redactedList, rn)
		}
		nodeList = redactedList
		if mode == ModeFat {
			// Fat artifacts may hold secrets; omit bytes in redacted mode.
			mode = ModeThin
			opts.Artifacts = nil
			opts.ArtifactBytes = nil
		}
	}

	artifactBytes := map[string][]byte{}
	artifacts := opts.Artifacts
	if artifacts == nil {
		artifacts = []ArtifactRef{}
	}
	if opts.CAS != nil && mode == ModeThin && len(artifacts) > 0 {
		if err := ensureArtifactsInCAS(opts.CAS, artifacts); err != nil {
			return "", err
		}
	}
	if mode == ModeFat {
		for _, ref := range artifacts {
			data, ok := opts.ArtifactBytes[ref.ContentHash]
			if !ok {
				return "", fmt.Errorf("%w: fat export missing bytes for content_hash=%s", ErrTir, ref.ContentHash)
			}
			if contentHash(data) != ref.ContentHash {
				return "", fmt.Errorf("%w: artifact bytes do not match content_hash=%s", ErrTir, ref.ContentHash)
			}
			if len(data) > MaxUncompressedEntryBytes {
				return "", fmt.Errorf("%w: artifact %s exceeds size limit", ErrLimit, ref.ContentHash)
			}
			artifactBytes[ref.ContentHash] = data
		}
		if len(artifacts) > MaxArtifacts {
			return "", fmt.Errorf("%w: too many artifacts: %d > %d", ErrLimit, len(artifacts), MaxArtifacts)
		}
	}

	seals, err := sealsFromNodes(nodeList)
	if err != nil {
		return "", err
	}
	// Load rejects a package over these limits, so refuse here instead of
	// writing one that cannot be read back.
	if len(nodeList) > MaxNodes {
		return "", fmt.Errorf("%w: too many nodes to export: %d > %d", ErrLimit, len(nodeList), MaxNodes)
	}
	if len(seals) > MaxSeals {
		return "", fmt.Errorf("%w: too many seals to export: %d > %d", ErrLimit, len(seals), MaxSeals)
	}
	manifest := map[string]any{
		"package_format": PackageFormatVersion,
		"trajectory_id":  trajectoryID,
		"tenant_id":      exportTenant,
		"mode":           string(mode),
		"node_count":     len(nodeList),
		"seal_count":     len(seals),
		"signature":      nil,
		"redacted":       opts.Redacted,
	}

	artManifest := make([]map[string]any, 0, len(artifacts))
	for _, a := range artifacts {
		entry := map[string]any{
			"logical_path": a.LogicalPath,
			"content_hash": a.ContentHash,
			"uri":          nil,
			"size":         nil,
		}
		if a.URI != nil {
			entry["uri"] = *a.URI
		}
		if a.Size != nil {
			entry["size"] = *a.Size
		} else if data, ok := artifactBytes[a.ContentHash]; ok {
			entry["size"] = len(data)
		}
		artManifest = append(artManifest, entry)
	}

	destPath := dest
	if filepath.Ext(destPath) != ".tir" {
		destPath = destPath + ".tir"
	}

	f, err := os.CreateTemp(filepath.Dir(destPath), ".tir-export-*.tmp")
	if err != nil {
		return "", err
	}
	tmpName := f.Name()
	published := false
	defer func() {
		_ = f.Close()
		if !published {
			_ = os.Remove(tmpName)
		}
	}()

	zw := zip.NewWriter(f)
	// total counts uncompressed bytes against the same per-member and
	// per-package limits Load applies.
	total := 0
	account := func(name string, n int) error {
		if n > MaxUncompressedEntryBytes {
			return fmt.Errorf("%w: %s would be over %d bytes, the most a reader accepts per member; the trajectory is too large for one package",
				ErrLimit, name, MaxUncompressedEntryBytes)
		}
		if total+n > MaxTotalUncompressedBytes {
			return fmt.Errorf("%w: package would be over %d bytes uncompressed, the most a reader accepts",
				ErrLimit, MaxTotalUncompressedBytes)
		}
		total += n
		return nil
	}
	writeFile := func(name string, body []byte) error {
		if err := account(name, len(body)); err != nil {
			return err
		}
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = w.Write(body)
		return err
	}

	mb, err := marshalPretty(manifest)
	if err != nil {
		_ = zw.Close()
		return "", err
	}
	if err := writeFile("manifest.json", mb); err != nil {
		_ = zw.Close()
		return "", err
	}
	cb, err := marshalPretty(COMPAT)
	if err != nil {
		_ = zw.Close()
		return "", err
	}
	if err := writeFile("COMPAT.json", cb); err != nil {
		_ = zw.Close()
		return "", err
	}
	sb, err := marshalPretty(seals)
	if err != nil {
		_ = zw.Close()
		return "", err
	}
	if err := writeFile("seals.json", sb); err != nil {
		_ = zw.Close()
		return "", err
	}
	ab, err := marshalPretty(artManifest)
	if err != nil {
		_ = zw.Close()
		return "", err
	}
	if err := writeFile("artifacts-manifest.json", ab); err != nil {
		_ = zw.Close()
		return "", err
	}

	member, err := zw.Create("nodes.ndjson")
	if err != nil {
		_ = zw.Close()
		return "", err
	}
	nodesSize := 0
	for _, n := range nodeList {
		line, err := marshalLine(n)
		if err != nil {
			_ = zw.Close()
			return "", err
		}
		nodesSize += len(line)
		if nodesSize > MaxUncompressedEntryBytes {
			_ = zw.Close()
			return "", account("nodes.ndjson", nodesSize)
		}
		if _, err := member.Write(line); err != nil {
			_ = zw.Close()
			return "", err
		}
	}
	if err := account("nodes.ndjson", nodesSize); err != nil {
		_ = zw.Close()
		return "", err
	}

	if mode == ModeFat {
		for h, data := range artifactBytes {
			shard := h
			if len(shard) >= 2 {
				shard = h[:2]
			}
			name := fmt.Sprintf("artifacts/cas/%s/%s", shard, h)
			if err := writeFile(name, data); err != nil {
				_ = zw.Close()
				return "", err
			}
		}
	}

	if err := zw.Close(); err != nil {
		return "", err
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	// os.CreateTemp creates the file 0600; restore the 0644 mode that
	// os.Create used to give exported packages (see rewriteZipWithSignature).
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return "", err
	}
	memberCount := 5
	if mode == ModeFat {
		memberCount += len(artifactBytes)
	}
	notice := ExportNotice{
		Path:        destPath,
		Mode:        string(mode),
		Redacted:    opts.Redacted,
		MemberCount: memberCount,
		NodeCount:   len(nodeList),
	}
	// Sign the temp before it is installed so a failed sign never touches
	// destPath: an existing package stays in place and no unsigned zip is
	// ever published.
	if len(opts.SignKey) != 0 {
		if err := signExport(tmpName, opts.SignKey, opts.SignerMeta); err != nil {
			notice.OK = false
			notice.Error = err.Error()
			if st, statErr := os.Stat(tmpName); statErr == nil {
				notice.Bytes = st.Size()
			}
			notifyExport(opts.OnExported, notice)
			return "", err
		}
	}
	if beforeExportReplace != nil {
		if err := beforeExportReplace(); err != nil {
			return "", err
		}
	}
	if err := installFile(tmpName, destPath); err != nil {
		notice.OK = false
		notice.Error = err.Error()
		if st, statErr := os.Stat(tmpName); statErr == nil {
			notice.Bytes = st.Size()
		}
		notifyExport(opts.OnExported, notice)
		return "", err
	}
	published = true

	if st, err := os.Stat(destPath); err == nil {
		notice.Bytes = st.Size()
	}
	notice.OK = true
	notifyExport(opts.OnExported, notice)
	return destPath, nil
}

func notifyExport(fn func(ExportNotice), n ExportNotice) {
	if fn == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			log.Printf("tir: export observer: %v", r)
		}
	}()
	fn(n)
}

// Load reads and verifies a .tir zip without writing to a NodeLog.
// Verification is always on; use LoadUnverified for explicit opt-out.
func Load(path string) (*Package, error) {
	return loadImplWithOptions(path, true, VerifyOptions{})
}

// LoadWithOptions reads and verifies a .tir zip with explicit signature verification policy.
func LoadWithOptions(path string, opts VerifyOptions) (*Package, error) {
	return loadImplWithOptions(path, true, opts)
}

// LoadReader reads and verifies a .tir zip from an already-open io.ReaderAt.
// Use this instead of Load when the caller has already opened the file to
// avoid a time-of-check to time-of-use race (TOCTOU / CWE-367).
func LoadReader(r io.ReaderAt, size int64) (*Package, error) {
	return LoadReaderWithOptions(r, size, VerifyOptions{})
}

// LoadReaderWithOptions reads and verifies a .tir zip from an already-open io.ReaderAt with signature policy.
func LoadReaderWithOptions(r io.ReaderAt, size int64, opts VerifyOptions) (*Package, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return nil, fmt.Errorf("%w: open zip: %v", ErrTir, err)
	}
	return loadFromZipWithOptions(zr, true, opts)
}

// LoadUnverified loads without hash verification. UNSAFE for untrusted input.
//
// Requires TRAJIR_ALLOW_UNVERIFIED=1 in the environment. Without this the call
// returns ErrTir to prevent accidental use in locked-down deployments. When
// allowed, a warning is logged for audit.
func LoadUnverified(path string) (*Package, error) {
	if os.Getenv("TRAJIR_ALLOW_UNVERIFIED") != "1" {
		return nil, fmt.Errorf(
			"%w: LoadUnverified() is blocked by default; "+
				"set TRAJIR_ALLOW_UNVERIFIED=1 to allow unverified package loading",
			ErrTir,
		)
	}
	log.Printf("WARNING: LoadUnverified called: path=%s", path)
	return loadImplWithOptions(path, false, VerifyOptions{})
}

func loadImplWithOptions(path string, verify bool, opts VerifyOptions) (*Package, error) {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return nil, fmt.Errorf("%w: package not found: %s", ErrTir, path)
	}

	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("%w: open zip: %v", ErrTir, err)
	}
	defer zr.Close()
	return loadFromZipWithOptions(&zr.Reader, verify, opts)
}

func loadFromZipWithOptions(zr *zip.Reader, verify bool, opts VerifyOptions) (*Package, error) {

	if len(zr.File) > MaxZipEntries {
		return nil, fmt.Errorf("%w: too many zip entries: %d > %d", ErrLimit, len(zr.File), MaxZipEntries)
	}

	// Reject duplicate member names up front (CWE-436). collectZipMembers also
	// checks this, but unsigned Load skips that path to avoid a second decompress.
	byName := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		name := f.Name
		if strings.HasSuffix(name, "/") {
			continue
		}
		if err := safeZipName(name); err != nil {
			return nil, err
		}
		if _, exists := byName[name]; exists {
			return nil, fmt.Errorf("%w: duplicate zip member %q", ErrTir, name)
		}
		byName[name] = f
	}
	for _, req := range requiredMembers {
		if _, ok := byName[req]; !ok {
			return nil, fmt.Errorf("%w: package missing files: %s", ErrTir, req)
		}
	}

	budget := MaxTotalUncompressedBytes
	// Also allow reading artifact members not in the initial required set.
	readAny := func(f *zip.File) ([]byte, error) {
		return readZipMemberBounded(f, &budget)
	}

	readMember := func(name string) ([]byte, error) {
		f, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("%w: missing %s", ErrTir, name)
		}
		return readAny(f)
	}

	rawManifest, err := readMember("manifest.json")
	if err != nil {
		return nil, err
	}
	var manifest map[string]any
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		return nil, fmt.Errorf("%w: manifest.json: %v", ErrTir, err)
	}

	rawSeals, err := readMember("seals.json")
	if err != nil {
		return nil, err
	}
	var seals []map[string]any
	if err := json.Unmarshal(rawSeals, &seals); err != nil {
		return nil, fmt.Errorf("%w: seals.json: %v", ErrTir, err)
	}
	if len(seals) > MaxSeals {
		return nil, fmt.Errorf("%w: too many seals: > %d", ErrLimit, MaxSeals)
	}

	rawArtMan, err := readMember("artifacts-manifest.json")
	if err != nil {
		return nil, err
	}
	var artManifest []map[string]any
	if err := json.Unmarshal(rawArtMan, &artManifest); err != nil {
		return nil, fmt.Errorf("%w: artifacts-manifest.json: %v", ErrTir, err)
	}
	if len(artManifest) > MaxArtifacts {
		return nil, fmt.Errorf("%w: too many artifact manifest entries: > %d", ErrLimit, MaxArtifacts)
	}

	rawCompat, err := readMember("COMPAT.json")
	if err != nil {
		return nil, err
	}
	if err := checkPackageFormat(manifest, rawCompat); err != nil {
		return nil, err
	}

	rawNodes, err := readMember("nodes.ndjson")
	if err != nil {
		return nil, err
	}
	nodeList := make([]map[string]any, 0)
	for _, line := range strings.Split(string(rawNodes), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		rec, err := decodeNodeLine(line)
		if err != nil {
			return nil, fmt.Errorf("%w: nodes.ndjson: %v", ErrTir, err)
		}
		nodeList = append(nodeList, rec)
		if len(nodeList) > MaxNodes {
			return nil, fmt.Errorf("%w: too many nodes: > %d", ErrLimit, MaxNodes)
		}
	}

	artifactBytes := map[string][]byte{}
	for _, f := range zr.File {
		name := f.Name
		if strings.HasPrefix(name, "artifacts/cas/") && !strings.HasSuffix(name, "/") {
			data, err := readAny(f)
			if err != nil {
				return nil, err
			}
			h := filepath.Base(name)
			if len(h) != 64 || !isHex(h) {
				return nil, fmt.Errorf("%w: invalid artifact content hash name: %q", ErrVerification, h)
			}
			if contentHash(data) != h {
				return nil, fmt.Errorf(
					"%w: embedded artifact name %s does not match content hash",
					ErrVerification, h,
				)
			}
			artifactBytes[h] = data
			if len(artifactBytes) > MaxArtifacts {
				return nil, fmt.Errorf("%w: too many embedded artifacts: > %d", ErrLimit, MaxArtifacts)
			}
		}
	}

	if verify {
		if len(nodeList) == 0 {
			return nil, fmt.Errorf("%w: package has no nodes", ErrVerification)
		}
		for _, n := range nodeList {
			if err := verifyNodeRecord(n); err != nil {
				return nil, err
			}
		}
		if err := verifySingleTenant(manifest, nodeList); err != nil {
			return nil, err
		}
		expectedSeals, err := sealsFromNodes(nodeList)
		if err != nil {
			return nil, err
		}
		byID := make(map[string]map[string]any, len(seals))
		for _, s := range seals {
			if id, ok := asString(s["node_id"]); ok {
				byID[id] = s
			}
		}
		for _, exp := range expectedSeals {
			id, _ := asString(exp["node_id"])
			got, ok := byID[id]
			if !ok {
				return nil, fmt.Errorf("%w: missing seal for decision node %s", ErrVerification, id)
			}
			wantHash, _ := asString(exp["content_hash"])
			gotHash, _ := asString(got["content_hash"])
			if gotHash != wantHash {
				return nil, fmt.Errorf("%w: seal content_hash mismatch for %s", ErrVerification, id)
			}
		}
		mode, _ := asString(manifest["mode"])
		if mode == "" {
			mode = string(ModeThin)
		}
		if mode == string(ModeFat) {
			for _, entry := range artManifest {
				h, _ := asString(entry["content_hash"])
				if _, ok := artifactBytes[h]; !ok {
					return nil, fmt.Errorf("%w: fat package missing artifact bytes %s", ErrVerification, h)
				}
			}
		}
		if mode == string(ModeThin) && len(artifactBytes) > 0 {
			return nil, fmt.Errorf("%w: thin package must not embed artifact bytes", ErrVerification)
		}
	}

	// Signature check after hash/seal integrity (README §9.1 order).
	// Use the already-open archive only — never re-open path (TOCTOU / CWE-367).
	// Present-but-invalid SIGNATURE fails even for LoadUnverified (tamper).
	// Unsigned packages skip the second decompress pass (no SIGNATURE member).
	var sigInfo *SignatureInfo
	requiresSig := opts.RequireSignature || opts.TrustedKeys != nil || opts.TrustedKeyIDs != nil
	_, hasSig := byName[SignatureMemberName]
	if requiresSig && !hasSig {
		return nil, fmt.Errorf("%w: package is unsigned (SIGNATURE missing)", ErrSignature)
	}
	if hasSig {
		sigInfo, err = verifySignatureFromZipFiles(zr.File, opts)
		if err != nil {
			return nil, err
		}
	}

	return &Package{
		Manifest:          manifest,
		Nodes:             nodeList,
		Seals:             seals,
		ArtifactsManifest: artManifest,
		ArtifactBytes:     artifactBytes,
		Signature:         sigInfo,
	}, nil
}

func isHex(s string) bool {
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// ImportOptions configures signature verification and trust store policies for Import.
type ImportOptions struct {
	Verify VerifyOptions
}

// ImportWithOptions verifies a package under opts and appends its nodes into nodeLog (idempotent by id).
// Verification cannot be disabled — forged packages must not enter a durable log.
func ImportWithOptions(path string, nodeLog *nodelog.NodeLog, opts ImportOptions) (*Package, error) {
	if nodeLog == nil {
		return nil, fmt.Errorf("%w: nil NodeLog", ErrTir)
	}
	pkg, err := LoadWithOptions(path, opts.Verify)
	if err != nil {
		return nil, err
	}
	items, err := PrepareImport(pkg)
	if err != nil {
		return nil, err
	}
	if err := nodeLog.AppendMany(items); err != nil {
		return nil, err
	}
	return pkg, nil
}

// packageConflictError is an ErrSlotConflict inside one package. The text leaves
// out the one of ErrSlotConflict, which starts with "postgres:".
type packageConflictError string

func (e packageConflictError) Error() string { return string(e) }
func (e packageConflictError) Unwrap() error { return nodelog.ErrSlotConflict }

// PrepareImport turns the nodes of a loaded package into items for
// NodeLog.AppendMany and writes nothing, so a caller can find a bad package
// before it opens a log. It refuses a node that cannot be rebuilt with the same
// id, and returns ErrSlotConflict if two different nodes of the package have
// the same slot. An exact repeat of a node is left out.
func PrepareImport(pkg *Package) ([]nodelog.AppendItem, error) {
	if pkg == nil {
		return nil, fmt.Errorf("%w: nil Package", ErrTir)
	}
	// The same columns as the unique index idx_nodes_slot, where a missing
	// step_n counts as -1.
	type slot struct {
		tenant, traj, kind string
		step, seq          int
	}
	seen := make(map[slot]string, len(pkg.Nodes))
	items := make([]nodelog.AppendItem, 0, len(pkg.Nodes))
	for _, n := range pkg.Nodes {
		kind, _ := asString(n["kind"])
		traj, _ := asString(n["trajectory_id"])
		tenant, _ := asString(n["tenant_id"])
		stepN, err := asStepN(n["step_n"])
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrVerification, err)
		}
		seq, err := asInt(n["seq"])
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrVerification, err)
		}
		payload, err := asPayload(n["payload"])
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrVerification, err)
		}
		node, err := nodes.NewNode(kind, traj, tenant, stepN, seq, payload)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrVerification, err)
		}
		wantID, _ := asString(n["id"])
		if node.ID != wantID {
			return nil, fmt.Errorf(
				"%w: rebuilt node id %s != package id %s",
				ErrVerification, node.ID, wantID,
			)
		}
		at := slot{tenant: tenant, traj: traj, kind: kind, step: -1, seq: seq}
		if stepN != nil {
			at.step = *stepN
		}
		if prev, ok := seen[at]; ok {
			if prev == node.ID {
				continue
			}
			return nil, packageConflictError(fmt.Sprintf(
				"package has two different nodes at trajectory=%s step=%v seq=%d kind=%s",
				traj, n["step_n"], seq, kind))
		}
		seen[at] = node.ID
		items = append(items, nodelog.AppendItem{
			Kind:         kind,
			StepN:        stepN,
			Payload:      payload,
			TrajectoryID: traj,
			TenantID:     tenant,
			Seq:          seq,
		})
	}
	return items, nil
}

// Import verifies a package and appends its nodes into nodeLog (idempotent by id).
// Verification cannot be disabled — forged packages must not enter a durable log.
func Import(path string, nodeLog *nodelog.NodeLog) (*Package, error) {
	return ImportWithOptions(path, nodeLog, ImportOptions{})
}

// checkPackageFormat rejects a package whose package_format this reader does
// not implement (MASTER_SPECIFICATION §9). manifest.json and COMPAT.json must
// both name it, agree, and use the MAJOR.MINOR form. A newer minor of the same
// major is accepted. A different major is refused before any node is read.
func checkPackageFormat(manifest map[string]any, rawCompat []byte) error {
	var compat map[string]any
	if err := json.Unmarshal(rawCompat, &compat); err != nil {
		return fmt.Errorf("%w: COMPAT.json: %v", ErrTir, err)
	}
	fromCompat, ok := compat["package_format"].(string)
	if !ok {
		return fmt.Errorf("%w: COMPAT.json has no package_format string", ErrFormat)
	}
	fromManifest, ok := manifest["package_format"].(string)
	if !ok {
		return fmt.Errorf("%w: manifest.json has no package_format string", ErrFormat)
	}
	if fromCompat != fromManifest {
		return fmt.Errorf("%w: manifest.json package_format %q != COMPAT.json %q",
			ErrFormat, fromManifest, fromCompat)
	}
	got, ok := formatMajor(fromCompat)
	if !ok {
		return fmt.Errorf("%w: package_format %q is not MAJOR.MINOR", ErrFormat, fromCompat)
	}
	want, _ := formatMajor(PackageFormatVersion)
	if got != want {
		return fmt.Errorf("%w: package_format %s, this reader implements %s",
			ErrFormat, fromCompat, PackageFormatVersion)
	}
	return checkMinRuntime(compat)
}

// checkMinRuntime rejects a min_runtime this reader is too old to load.
// A missing field still loads. A present value must be MAJOR.MINOR.PATCH
// and must not be newer than RuntimeVersion. The error names both versions.
func checkMinRuntime(compat map[string]any) error {
	raw, present := compat["min_runtime"]
	if !present || raw == nil {
		return nil
	}
	value, ok := raw.(string)
	if !ok || !validRuntimeVersion(value) {
		return fmt.Errorf("%w: min_runtime %v is not MAJOR.MINOR.PATCH, this reader is %s",
			ErrRuntime, raw, RuntimeVersion)
	}
	if !validRuntimeVersion(RuntimeVersion) {
		return fmt.Errorf("%w: reader version %q is not MAJOR.MINOR.PATCH", ErrRuntime, RuntimeVersion)
	}
	if versionNewer(value, RuntimeVersion) {
		return fmt.Errorf("%w: min_runtime %s, this reader is %s", ErrRuntime, value, RuntimeVersion)
	}
	return nil
}

func validRuntimeVersion(v string) bool {
	_, ok := runtimeParts(v)
	return ok
}

func runtimeParts(v string) ([3]int, bool) {
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i, part := range parts {
		if !allDigits(part) {
			return [3]int{}, false
		}
		n, err := strconv.Atoi(part)
		if err != nil {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

// versionNewer reports whether got is a newer MAJOR.MINOR.PATCH than reader.
func versionNewer(got, reader string) bool {
	g, okG := runtimeParts(got)
	r, okR := runtimeParts(reader)
	if !okG || !okR {
		return false
	}
	for i := 0; i < 3; i++ {
		if g[i] != r[i] {
			return g[i] > r[i]
		}
	}
	return false
}

// formatMajor returns MAJOR from a "MAJOR.MINOR" string of ASCII digits.
func formatMajor(v string) (int, bool) {
	major, minor, ok := strings.Cut(v, ".")
	if !ok || !allDigits(major) || !allDigits(minor) {
		return 0, false
	}
	n, err := strconv.Atoi(major)
	if err != nil {
		return 0, false
	}
	return n, true
}

func allDigits(s string) bool {
	if s == "" || len(s) > 9 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
