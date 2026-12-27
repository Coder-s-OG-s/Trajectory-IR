package main

import (
	"archive/zip"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/tir"
)

// recordedRun records one Claude tool call whose input carries a secret-like
// field, and returns the harness and the trajectory id.
func recordedRun(t *testing.T) (*harness, string) {
	t.Helper()
	h := newHarness(t)
	in := map[string]any{"command": "deploy", "api_key": "super-secret-value-123"}
	h.mustRun(claudeEvent(h, "t1", "Bash", in, nil), "hook", "pre", "--host", "claude")
	h.mustRun(claudeEvent(h, "t1", "Bash", in, map[string]any{"tool_response": "ok"}), "hook", "post", "--host", "claude")
	return h, "claude-abc123"
}

func exportUnsigned(t *testing.T, h *harness, traj, name string) string {
	t.Helper()
	pack := filepath.Join(h.project, name)
	h.mustRun("", "export", "--project", h.project, "--host", "claude", "--trajectory", traj, "-o", pack)
	return pack
}

// genKeys runs keygen into dir/name and returns the private path, public hex and key id.
func genKeys(t *testing.T, h *harness, dir, name string) (privPath, pubHex, keyID string) {
	t.Helper()
	prefix := filepath.Join(dir, name)
	out := h.mustRun("", "keygen", "-o", prefix, "--json")
	var res map[string]string
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("keygen --json output %q: %v", out, err)
	}
	return res["private_key_file"], res["public_key"], res["key_id"]
}

func zipMembers(t *testing.T, path string) map[string]string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(b)
	}
	return out
}

func TestKeygenWritesKeypair(t *testing.T) {
	h := newHarness(t)
	prefix := filepath.Join(h.project, "rel")
	code, out, errOut := h.run("", "keygen", "-o", prefix)
	if code != 0 {
		t.Fatalf("exit %d stderr %q", code, errOut)
	}
	privRaw, err := os.ReadFile(prefix + ".key")
	if err != nil {
		t.Fatal(err)
	}
	priv, err := hex.DecodeString(strings.TrimSpace(string(privRaw)))
	if err != nil || len(priv) != ed25519.PrivateKeySize {
		t.Fatalf("private key file is not %d hex bytes: %v", ed25519.PrivateKeySize, err)
	}
	pubRaw, err := os.ReadFile(prefix + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	pubHex := strings.TrimSpace(string(pubRaw))
	pub, err := hex.DecodeString(pubHex)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		t.Fatalf("public key file %q is not a hex public key: %v", pubHex, err)
	}
	if !equalBytes(ed25519.PrivateKey(priv).Public().(ed25519.PublicKey), pub) {
		t.Fatal("public key does not match private key")
	}
	if strings.Contains(out, strings.TrimSpace(string(privRaw))) || strings.Contains(errOut, strings.TrimSpace(string(privRaw))) {
		t.Fatal("keygen printed the private key")
	}
	if !strings.Contains(out, pubHex) || !strings.Contains(out, tir.KeyID(pub)) {
		t.Fatalf("keygen output %q misses public key or key id", out)
	}
	if runtime.GOOS != "windows" {
		for path, want := range map[string]os.FileMode{prefix + ".key": 0o600, prefix + ".pub": 0o644} {
			st, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := st.Mode().Perm(); got != want {
				t.Errorf("%s mode %o, want %o", path, got, want)
			}
		}
	}
}

func TestKeygenDefaultPrefixAndJSON(t *testing.T) {
	h := newHarness(t)
	t.Chdir(h.project)
	out := h.mustRun("", "keygen", "--json")
	var res map[string]string
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("json %q: %v", out, err)
	}
	if res["private_key_file"] != "trajir-signing.key" || res["public_key_file"] != "trajir-signing.pub" {
		t.Fatalf("default files %v", res)
	}
	if _, ok := res["private_key"]; ok {
		t.Fatal("json output includes private key material")
	}
	for _, p := range []string{"trajir-signing.key", "trajir-signing.pub"} {
		if _, err := os.Stat(filepath.Join(h.project, p)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestKeygenRefusesOverwriteUnlessForced(t *testing.T) {
	h := newHarness(t)
	prefix := filepath.Join(h.project, "k")
	h.mustRun("", "keygen", "-o", prefix)
	before, _ := os.ReadFile(prefix + ".key")

	code, _, errOut := h.run("", "keygen", "-o", prefix)
	if code != 1 || !strings.Contains(errOut, "--force") {
		t.Fatalf("overwrite exit %d stderr %q", code, errOut)
	}
	after, _ := os.ReadFile(prefix + ".key")
	if string(before) != string(after) {
		t.Fatal("refused keygen still changed the private key")
	}

	// Only the public file exists: still refuse, and do not write a new private key.
	prefix2 := filepath.Join(h.project, "half")
	if err := os.WriteFile(prefix2+".pub", []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = h.run("", "keygen", "-o", prefix2)
	if code != 1 || !strings.Contains(errOut, "half.pub") {
		t.Fatalf("half overwrite exit %d stderr %q", code, errOut)
	}
	if _, err := os.Stat(prefix2 + ".key"); err == nil {
		t.Fatal("private key written although the public key file existed")
	}

	h.mustRun("", "keygen", "--force", "-o", prefix)
	forced, _ := os.ReadFile(prefix + ".key")
	if string(before) == string(forced) {
		t.Fatal("--force did not replace the key")
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(prefix+".key", 0o644); err != nil {
			t.Fatal(err)
		}
		h.mustRun("", "keygen", "--force", "-o", prefix)
		st, _ := os.Stat(prefix + ".key")
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("--force left private key mode %o, want 600", st.Mode().Perm())
		}
	}
	leftovers, _ := filepath.Glob(filepath.Join(h.project, ".k.*"))
	if len(leftovers) != 0 {
		t.Fatalf("temp files left behind: %v", leftovers)
	}
}

func TestKeygenUsageErrors(t *testing.T) {
	h := newHarness(t)
	for _, args := range [][]string{
		{"keygen", "extra"},
		{"keygen", "-o", filepath.Join(h.project, "x"), "extra"},
		{"keygen", "--bogus"},
		{"keygen", "-o"},
		{"keygen", "-o", ""},
	} {
		code, _, _ := h.run("", args...)
		if code != 2 {
			t.Errorf("%v exit %d, want 2", args, code)
		}
	}
}

func TestSignRoundTripWithVerify(t *testing.T) {
	h, traj := recordedRun(t)
	privPath, pubHex, keyID := genKeys(t, h, h.project, "signer")

	// Flags after the path, signed in place.
	pack := exportUnsigned(t, h, traj, "inplace.tir")
	if code, _, _ := h.run("", "verify", "--require-signature", pack); code != 1 {
		t.Fatalf("unsigned pack passed --require-signature (exit %d)", code)
	}
	before, _ := os.Stat(pack)
	out := h.mustRun("", "sign", pack, "--sign-key", privPath, "--key-id", keyID)
	if !strings.Contains(out, keyID) {
		t.Fatalf("sign output %q misses key id", out)
	}
	after, _ := os.Stat(pack)
	if runtime.GOOS != "windows" && before.Mode().Perm() != after.Mode().Perm() {
		t.Fatalf("sign changed mode %o -> %o", before.Mode().Perm(), after.Mode().Perm())
	}
	h.mustRun("", "verify", pack, "--require-signature", "--trust-key", pubHex, "--trust-key-id", keyID)

	// The public key file can be passed straight to --trust-key.
	pubFile, _ := os.ReadFile(filepath.Join(h.project, "signer.pub"))
	h.mustRun("", "verify", "--trust-key", strings.TrimSpace(string(pubFile)), pack)

	// -o leaves the input unsigned and writes a signed copy.
	src := exportUnsigned(t, h, traj, "src.tir")
	dst := filepath.Join(h.project, "dst.tir")
	h.mustRun("", "sign", "-o", dst, src, "--sign-key="+privPath)
	h.mustRun("", "verify", dst, "--require-signature", "--trust-key", pubHex)
	if _, ok := zipMembers(t, src)[tir.SignatureMemberName]; ok {
		t.Fatal("sign -o modified the input package")
	}
	if code, _, _ := h.run("", "verify", "--require-signature", src); code != 1 {
		t.Fatalf("input of sign -o is signed (exit %d)", code)
	}

	// Re-signing replaces the signature and still verifies.
	h.mustRun("", "sign", dst, "--sign-key", privPath, "--signer-id", "release-bot")
	h.mustRun("", "verify", dst, "--require-signature", "--trust-key", pubHex)
}

func TestSignAcceptsSeedFile(t *testing.T) {
	h, traj := recordedRun(t)
	privPath, pubHex, _ := genKeys(t, h, h.project, "seed")
	raw, _ := os.ReadFile(privPath)
	priv, _ := hex.DecodeString(strings.TrimSpace(string(raw)))
	seedPath := filepath.Join(h.project, "seed-only.key")
	if err := os.WriteFile(seedPath, []byte(hex.EncodeToString(priv[:ed25519.SeedSize])+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pack := exportUnsigned(t, h, traj, "seed.tir")
	h.mustRun("", "sign", pack, "--sign-key", seedPath)
	h.mustRun("", "verify", pack, "--require-signature", "--trust-key", pubHex)
}

func TestSignFailures(t *testing.T) {
	h, traj := recordedRun(t)
	privPath, pubHex, keyID := genKeys(t, h, h.project, "signer")
	_, otherPub, otherID := genKeys(t, h, h.project, "other")
	pack := exportUnsigned(t, h, traj, "pack.tir")

	badHex := filepath.Join(h.project, "bad.key")
	_ = os.WriteFile(badHex, []byte("not-a-hex-key\n"), 0o600)
	shortKey := filepath.Join(h.project, "short.key")
	_ = os.WriteFile(shortKey, []byte("abcd\n"), 0o600)
	corruptPriv := filepath.Join(h.project, "corrupt.key")
	raw, _ := os.ReadFile(privPath)
	priv, _ := hex.DecodeString(strings.TrimSpace(string(raw)))
	priv[len(priv)-1] ^= 0xff
	_ = os.WriteFile(corruptPriv, []byte(hex.EncodeToString(priv)), 0o600)
	notZip := filepath.Join(h.project, "notzip.tir")
	_ = os.WriteFile(notZip, []byte("this is not a zip"), 0o644)

	runtimeCases := []struct {
		name string
		args []string
		want string
	}{
		{"missing key file", []string{"sign", pack, "--sign-key", filepath.Join(h.project, "nope.key")}, "nope.key"},
		{"bad hex", []string{"sign", pack, "--sign-key", badHex}, "not hex"},
		{"wrong length", []string{"sign", pack, "--sign-key", shortKey}, "decodes to"},
		{"inconsistent key", []string{"sign", pack, "--sign-key", corruptPriv}, "not a valid"},
		{"missing pack", []string{"sign", filepath.Join(h.project, "missing.tir"), "--sign-key", privPath}, ""},
		{"corrupt pack", []string{"sign", notZip, "--sign-key", privPath}, ""},
		{"missing pack with -o", []string{"sign", filepath.Join(h.project, "missing.tir"), "--sign-key", privPath, "-o", filepath.Join(h.project, "o.tir")}, ""},
	}
	for _, tc := range runtimeCases {
		code, _, errOut := h.run("", tc.args...)
		if code != 1 || !strings.HasPrefix(errOut, "trajir sign:") || !strings.Contains(errOut, tc.want) {
			t.Errorf("%s: exit %d stderr %q", tc.name, code, errOut)
		}
		if strings.Contains(errOut, strings.TrimSpace(string(raw))) {
			t.Errorf("%s: stderr leaks key material", tc.name)
		}
	}
	if _, err := os.Stat(filepath.Join(h.project, "o.tir")); err == nil {
		t.Error("failed sign -o left an output file")
	}
	if _, ok := zipMembers(t, pack)[tir.SignatureMemberName]; ok {
		t.Fatal("failed sign attempts signed the package")
	}

	usageCases := []struct {
		name string
		args []string
	}{
		{"no key", []string{"sign", pack}},
		{"no pack", []string{"sign", "--sign-key", privPath}},
		{"extra arg", []string{"sign", pack, "extra.tir", "--sign-key", privPath}},
		{"unknown flag", []string{"sign", pack, "--sign-key", privPath, "--bogus"}},
		{"wrong key id", []string{"sign", pack, "--sign-key", privPath, "--key-id", otherID}},
	}
	for _, tc := range usageCases {
		code, _, errOut := h.run("", tc.args...)
		if code != 2 {
			t.Errorf("%s: exit %d, want 2 (stderr %q)", tc.name, code, errOut)
		}
	}
	if keyID == otherID {
		t.Fatal("two generated keys share a key id")
	}

	// Signed by one key, verified against another: fails.
	h.mustRun("", "sign", pack, "--sign-key", privPath)
	if code, _, _ := h.run("", "verify", pack, "--trust-key", otherPub); code != 1 {
		t.Fatalf("verify with the wrong trust key exit %d, want 1", code)
	}
	h.mustRun("", "verify", pack, "--trust-key", pubHex)

	// Tampered after signing: fails.
	members := zipMembers(t, pack)
	_ = members
	tampered := filepath.Join(h.project, "tampered.tir")
	rewriteMember(t, pack, tampered)
	if code, _, errOut := h.run("", "verify", tampered, "--require-signature", "--trust-key", pubHex); code == 0 {
		t.Fatalf("tampered pack verified: %q", errOut)
	}
}

// rewriteMember copies src to dst with one byte appended to nodes.jsonl (or,
// failing that, to the first non-manifest member), so the signature no longer matches.
func rewriteMember(t *testing.T, src, dst string) {
	t.Helper()
	members := zipMembers(t, src)
	target := ""
	for name := range members {
		if name == "nodes.ndjson" {
			target = name
			break
		}
	}
	if target == "" {
		t.Fatalf("no nodes.ndjson member in %v", keysOf(members))
	}
	members[target] += "\n"
	f, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range members {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
}

func keysOf(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestExportSignedAndRedacted(t *testing.T) {
	h, traj := recordedRun(t)
	privPath, pubHex, keyID := genKeys(t, h, h.project, "signer")
	_, _, otherID := genKeys(t, h, h.project, "other")
	base := []string{"export", "--project", h.project, "--host", "claude", "--trajectory", traj}

	plain := filepath.Join(h.project, "plain.tir")
	h.mustRun("", append(append([]string{}, base...), "-o", plain)...)
	if !strings.Contains(strings.Join(values(zipMembers(t, plain)), ""), "super-secret-value-123") {
		t.Fatal("plain export does not contain the secret; redaction test would be vacuous")
	}

	signed := filepath.Join(h.project, "signed.tir")
	h.mustRun("", append(append([]string{}, base...), "--sign-key", privPath, "--key-id", keyID, "-o", signed)...)
	h.mustRun("", "verify", signed, "--require-signature", "--trust-key", pubHex, "--trust-key-id", keyID)

	red := filepath.Join(h.project, "red.tir")
	h.mustRun("", append(append([]string{}, base...), "--redacted", "-o", red)...)
	members := zipMembers(t, red)
	all := strings.Join(values(members), "")
	if strings.Contains(all, "super-secret-value-123") {
		t.Fatal("--redacted export still contains the secret")
	}
	if !strings.Contains(all, "[REDACTED]") {
		t.Fatalf("--redacted export has no [REDACTED] marker: %v", keysOf(members))
	}
	var manifest map[string]any
	if err := json.Unmarshal([]byte(members["manifest.json"]), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest["redacted"] != true {
		t.Fatalf("manifest redacted = %v, want true", manifest["redacted"])
	}
	h.mustRun("", "verify", red)

	both := filepath.Join(h.project, "both.tir")
	h.mustRun("", append(append([]string{}, base...), "--redacted", "--sign-key", privPath, "--signer-id", "ci", "-o", both)...)
	h.mustRun("", "verify", both, "--require-signature", "--trust-key", pubHex)
	if strings.Contains(strings.Join(values(zipMembers(t, both)), ""), "super-secret-value-123") {
		t.Fatal("redacted signed export still contains the secret")
	}

	usage := [][]string{
		append(append([]string{}, base...), "--key-id", keyID),
		append(append([]string{}, base...), "--signer-id", "ci"),
		append(append([]string{}, base...), "--sign-key", privPath, "--key-id", otherID),
	}
	for _, args := range usage {
		out := filepath.Join(h.project, "never.tir")
		code, _, errOut := h.run("", append(args, "-o", out)...)
		if code != 2 {
			t.Errorf("%v exit %d, want 2 (stderr %q)", args, code, errOut)
		}
		if _, err := os.Stat(out); err == nil {
			t.Errorf("%v wrote a package", args)
		}
	}
	missing := filepath.Join(h.project, "missing-key.tir")
	code, _, errOut := h.run("", append(append([]string{}, base...), "--sign-key", filepath.Join(h.project, "absent.key"), "-o", missing)...)
	if code != 1 || !strings.Contains(errOut, "absent.key") {
		t.Fatalf("missing key exit %d stderr %q", code, errOut)
	}
	if _, err := os.Stat(missing); err == nil {
		t.Fatal("export with a missing key wrote a package")
	}
}

func values(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}
