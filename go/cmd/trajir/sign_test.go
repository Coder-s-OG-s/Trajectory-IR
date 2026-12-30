package main

import (
	"archive/zip"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
	privHex, ok := strings.CutPrefix(strings.TrimSpace(string(privRaw)), "trajir-private-key:")
	if !ok {
		t.Fatal("private key file has no trajir-private-key: prefix")
	}
	priv, err := hex.DecodeString(privHex)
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
	if strings.Contains(out, privHex[:64]) || strings.Contains(errOut, privHex[:64]) {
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

// readKeyHex returns the hex part of a private key file.
func readKeyHex(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimPrefix(strings.TrimSpace(string(raw)), privateKeyPrefix)
}

func TestSignRejectsSeedAndPublicKeyFiles(t *testing.T) {
	h, traj := recordedRun(t)
	privPath, pubHex, _ := genKeys(t, h, h.project, "seed")
	privHex := readKeyHex(t, privPath)
	seedHex := privHex[:2*ed25519.SeedSize]
	pack := exportUnsigned(t, h, traj, "seed.tir")

	files := map[string]string{filepath.Join(h.project, "seed.pub"): "not a trajir private key"}
	for name, tc := range map[string][2]string{
		"bare-seed.key":     {seedHex, "not a trajir private key"},
		"bare-full.key":     {privHex, "not a trajir private key"},
		"prefixed-seed.key": {privateKeyPrefix + seedHex, "decodes to 32 bytes"},
		"prefixed-pub.key":  {privateKeyPrefix + pubHex, "decodes to 32 bytes"},
	} {
		p := filepath.Join(h.project, name)
		writeTestFile(t, p, tc[0]+"\n")
		files[p] = tc[1]
	}
	out := filepath.Join(h.project, "never.tir")
	for p, want := range files {
		for _, args := range [][]string{
			{"sign", pack, "--sign-key", p},
			{"export", "--project", h.project, "--host", "claude", "--trajectory", traj, "--sign-key", p, "-o", out},
		} {
			code, _, errOut := h.run("", args...)
			if code != 1 || !strings.Contains(errOut, want) {
				t.Errorf("%s --sign-key %s: exit %d stderr %q", args[0], filepath.Base(p), code, errOut)
			}
			if strings.Contains(errOut, seedHex) {
				t.Errorf("%s: stderr leaks key material", args[0])
			}
		}
	}
	if _, ok := zipMembers(t, pack)[tir.SignatureMemberName]; ok {
		t.Fatal("a rejected key signed the package")
	}
	if exists(out) {
		t.Fatal("export with a rejected key wrote a package")
	}
}

func TestSignFailures(t *testing.T) {
	h, traj := recordedRun(t)
	privPath, pubHex, keyID := genKeys(t, h, h.project, "signer")
	_, otherPub, otherID := genKeys(t, h, h.project, "other")
	pack := exportUnsigned(t, h, traj, "pack.tir")

	badHex := filepath.Join(h.project, "bad.key")
	_ = os.WriteFile(badHex, []byte(privateKeyPrefix+"not-a-hex-key\n"), 0o600)
	shortKey := filepath.Join(h.project, "short.key")
	_ = os.WriteFile(shortKey, []byte(privateKeyPrefix+"abcd\n"), 0o600)
	corruptPriv := filepath.Join(h.project, "corrupt.key")
	privHex := readKeyHex(t, privPath)
	priv, _ := hex.DecodeString(privHex)
	priv[len(priv)-1] ^= 0xff
	_ = os.WriteFile(corruptPriv, []byte(privateKeyPrefix+hex.EncodeToString(priv)), 0o600)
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
		if strings.Contains(errOut, privHex[:64]) {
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
	writeZip(t, dst, members)
}

func writeZip(t *testing.T, dst string, members map[string]string) {
	t.Helper()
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

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		n := e.Name()
		if strings.HasSuffix(n, ".tmp") || strings.HasSuffix(n, ".trajir-replace-bak") {
			t.Errorf("leftover file %s in %s", n, dir)
		}
	}
}

func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("cannot create symlinks: %v", err)
		}
		t.Fatal(err)
	}
}

func TestSigningFlagsRejectEmptyValues(t *testing.T) {
	h, traj := recordedRun(t)
	privPath, _, _ := genKeys(t, h, h.project, "signer")
	pack := exportUnsigned(t, h, traj, "pack.tir")
	before := readTestFile(t, pack)
	out := filepath.Join(h.project, "never.tir")
	export := func(extra ...string) []string {
		return append([]string{"export", "--project", h.project, "--host", "claude", "--trajectory", traj, "-o", out}, extra...)
	}
	cases := []struct {
		flag string
		args []string
	}{
		{"--sign-key", export("--sign-key", "")},
		{"--sign-key", export("--sign-key=")},
		{"--key-id", export("--sign-key", privPath, "--key-id", "")},
		{"--key-id", export("--key-id", "")},
		{"--signer-id", export("--sign-key", privPath, "--signer-id", "")},
		{"--sign-key", []string{"sign", pack, "--sign-key", ""}},
		{"--key-id", []string{"sign", pack, "--sign-key", privPath, "--key-id", ""}},
		{"--signer-id", []string{"sign", pack, "--sign-key", privPath, "--signer-id", " "}},
		{"-o", []string{"sign", pack, "--sign-key", privPath, "-o", ""}},
		{"-o", []string{"sign", "-o=", pack, "--sign-key", privPath}},
	}
	for _, tc := range cases {
		code, _, errOut := h.run("", tc.args...)
		if code != 2 || !strings.Contains(errOut, tc.flag+" was passed with an empty value") {
			t.Errorf("%q: exit %d stderr %q", tc.args, code, errOut)
		}
	}
	if exists(out) {
		t.Fatal("export with an empty flag wrote a package")
	}
	if readTestFile(t, pack) != before {
		t.Fatal("sign with an empty flag changed the package")
	}
}

func TestSignFailureKeepsExistingOutput(t *testing.T) {
	h, traj := recordedRun(t)
	privPath, pubHex, _ := genKeys(t, h, h.project, "signer")
	pack := exportUnsigned(t, h, traj, "pack.tir")
	out := filepath.Join(h.project, "out.tir")
	writeTestFile(t, out, "previous output")

	bad := filepath.Join(h.project, "bad.tir")
	writeTestFile(t, bad, "this is not a zip")
	if code, _, errOut := h.run("", "sign", bad, "--sign-key", privPath, "-o", out); code != 1 {
		t.Fatalf("exit %d stderr %q", code, errOut)
	}
	if readTestFile(t, out) != "previous output" {
		t.Fatal("failed sign changed the existing -o file")
	}

	// A failure inside the signing step, after the package passed validation.
	key, err := readPrivateKeyFile(privPath)
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	failing := func(path string, _ ed25519.PrivateKey, _ tir.SignerMeta) error {
		if path == out || path == pack {
			t.Errorf("signing %s directly instead of a temp file", path)
		}
		return boom
	}
	before := readTestFile(t, pack)
	for _, dest := range []string{out, pack} {
		if err := signPackage(pack, dest, key, tir.SignerMeta{}, failing); !errors.Is(err, boom) {
			t.Fatalf("err = %v, want boom", err)
		}
	}
	if readTestFile(t, out) != "previous output" || readTestFile(t, pack) != before {
		t.Fatal("failed signing step changed a file")
	}
	assertNoTempFiles(t, h.project)

	// A successful sign still replaces an existing regular file.
	h.mustRun("", "sign", pack, "--sign-key", privPath, "-o", out)
	h.mustRun("", "verify", out, "--require-signature", "--trust-key", pubHex)
	assertNoTempFiles(t, h.project)
}

func TestSignRejectsOutputOverKeyFile(t *testing.T) {
	h, traj := recordedRun(t)
	privPath, _, _ := genKeys(t, h, h.project, "signer")
	pack := exportUnsigned(t, h, traj, "pack.tir")
	before := readTestFile(t, privPath)
	t.Chdir(h.project)

	outs := []string{privPath, "signer.key", "." + string(filepath.Separator) + "signer.key"}
	hard := filepath.Join(h.project, "hard.key")
	if err := os.Link(privPath, hard); err == nil {
		outs = append(outs, hard)
	}
	link := filepath.Join(h.project, "link.key")
	if err := os.Symlink(privPath, link); err == nil {
		outs = append(outs, link)
	}
	for _, o := range outs {
		for _, args := range [][]string{
			{"sign", pack, "--sign-key", privPath, "-o", o},
			{"export", "--project", h.project, "--host", "claude", "--trajectory", traj, "--sign-key", privPath, "-o", o},
		} {
			code, _, errOut := h.run("", args...)
			if code != 2 || !strings.Contains(errOut, "is the --sign-key file") {
				t.Errorf("%s -o %s: exit %d stderr %q", args[0], o, code, errOut)
			}
		}
	}
	if readTestFile(t, privPath) != before {
		t.Fatal("the key file was changed")
	}
}

// tir.Export appends .tir to -o, so "-o release" writes release.tir.
func TestExportRejectsKeyFileNamedLikeOutput(t *testing.T) {
	h, traj := recordedRun(t)
	privPath, _, _ := genKeys(t, h, h.project, "signer")
	before := readTestFile(t, privPath)
	key := filepath.Join(h.project, "release.tir")
	if err := os.Rename(privPath, key); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := h.run("", "export", "--project", h.project, "--host", "claude", "--trajectory", traj,
		"--sign-key", key, "-o", filepath.Join(h.project, "release"))
	if code != 2 || !strings.Contains(errOut, "is the --sign-key file") {
		t.Errorf("exit %d stderr %q", code, errOut)
	}
	if readTestFile(t, key) != before {
		t.Fatal("the key file was changed")
	}
}

func TestSignRejectsInvalidPackages(t *testing.T) {
	h, traj := recordedRun(t)
	privPath, _, _ := genKeys(t, h, h.project, "signer")
	pack := exportUnsigned(t, h, traj, "pack.tir")

	notZip := filepath.Join(h.project, "notzip.tir")
	writeTestFile(t, notZip, "this is not a zip")
	noManifest := filepath.Join(h.project, "nomanifest.tir")
	members := zipMembers(t, pack)
	delete(members, "manifest.json")
	writeZip(t, noManifest, members)
	badNode := filepath.Join(h.project, "badnode.tir")
	members = zipMembers(t, pack)
	edited := strings.Replace(members["nodes.ndjson"], "deploy", "destroy", 1)
	if edited == members["nodes.ndjson"] {
		t.Fatal("could not edit nodes.ndjson")
	}
	members["nodes.ndjson"] = edited
	writeZip(t, badNode, members)

	for _, p := range []string{notZip, noManifest, badNode} {
		before := readTestFile(t, p)
		out := filepath.Join(h.project, "never.tir")
		for _, extra := range [][]string{nil, {"-o", out}} {
			code, _, errOut := h.run("", append([]string{"sign", p, "--sign-key", privPath}, extra...)...)
			if code != 1 || !strings.Contains(errOut, "refusing to sign an invalid package") {
				t.Errorf("%s: exit %d stderr %q", filepath.Base(p), code, errOut)
			}
		}
		if readTestFile(t, p) != before || exists(out) {
			t.Errorf("%s: refused sign wrote output", filepath.Base(p))
		}
	}
	assertNoTempFiles(t, h.project)
}

func TestSignRejectsTamperedSignedPackage(t *testing.T) {
	h, traj := recordedRun(t)
	privPath, _, _ := genKeys(t, h, h.project, "signer")
	otherPriv, otherPub, _ := genKeys(t, h, h.project, "other")
	pack := exportUnsigned(t, h, traj, "pack.tir")
	h.mustRun("", "sign", pack, "--sign-key", privPath)

	members := zipMembers(t, pack)
	var manifest map[string]any
	if err := json.Unmarshal([]byte(members["manifest.json"]), &manifest); err != nil {
		t.Fatal(err)
	}
	manifest["redacted"] = true
	edited, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	members["manifest.json"] = string(edited)
	tampered := filepath.Join(h.project, "tampered.tir")
	writeZip(t, tampered, members)

	// Without its signature the edited package is structurally valid, so
	// only the signature check can catch the edit.
	delete(members, tir.SignatureMemberName)
	stripped := filepath.Join(h.project, "stripped.tir")
	writeZip(t, stripped, members)
	if _, err := tir.Load(stripped); err != nil {
		t.Fatalf("edited manifest should load when unsigned: %v", err)
	}

	before := readTestFile(t, tampered)
	for _, key := range []string{privPath, otherPriv} {
		code, _, errOut := h.run("", "sign", tampered, "--sign-key", key)
		if code != 1 || !strings.Contains(errOut, "existing signature is invalid") {
			t.Errorf("exit %d stderr %q", code, errOut)
		}
	}
	if readTestFile(t, tampered) != before {
		t.Fatal("refused sign changed the tampered package")
	}

	// An intact package signed by another key can still be re-signed.
	h.mustRun("", "sign", pack, "--sign-key", otherPriv)
	h.mustRun("", "verify", pack, "--require-signature", "--trust-key", otherPub)
}

func TestSignResolvesSymlinkedPackage(t *testing.T) {
	h, traj := recordedRun(t)
	privPath, pubHex, _ := genKeys(t, h, h.project, "signer")
	for i, withOut := range []bool{false, true} {
		real := exportUnsigned(t, h, traj, fmt.Sprintf("real%d.tir", i))
		link := filepath.Join(h.project, fmt.Sprintf("link%d.tir", i))
		symlinkOrSkip(t, real, link)
		args := []string{"sign", link, "--sign-key", privPath}
		if withOut {
			args = append(args, "-o", link)
		}
		h.mustRun("", args...)
		st, err := os.Lstat(link)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode()&os.ModeSymlink == 0 {
			t.Fatal("sign replaced the symlink")
		}
		h.mustRun("", "verify", real, "--require-signature", "--trust-key", pubHex)
		h.mustRun("", "verify", link, "--require-signature", "--trust-key", pubHex)
	}

	// A different symlink given as -o is not a regular file and is refused.
	src := exportUnsigned(t, h, traj, "src.tir")
	other := filepath.Join(h.project, "other.tir")
	writeTestFile(t, other, "keep")
	link := filepath.Join(h.project, "otherlink.tir")
	symlinkOrSkip(t, other, link)
	if code, _, errOut := h.run("", "sign", src, "--sign-key", privPath, "-o", link); code != 1 || !strings.Contains(errOut, "not a regular file") {
		t.Fatalf("exit %d stderr %q", code, errOut)
	}
	if readTestFile(t, link) != "keep" {
		t.Fatal("sign -o changed the symlink target")
	}
}

func makeDirWithFile(t *testing.T, dir string) {
	t.Helper()
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "inside"), "keep")
}

func assertDirUntouched(t *testing.T, dir string) {
	t.Helper()
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() {
		t.Fatalf("%s is no longer a directory (%v)", dir, err)
	}
	if readTestFile(t, filepath.Join(dir, "inside")) != "keep" {
		t.Fatalf("contents of %s changed", dir)
	}
}

func TestSignRejectsDirectoryOutput(t *testing.T) {
	h, traj := recordedRun(t)
	privPath, _, _ := genKeys(t, h, h.project, "signer")
	pack := exportUnsigned(t, h, traj, "pack.tir")
	dir := filepath.Join(h.project, "outdir")
	makeDirWithFile(t, dir)
	if code, _, errOut := h.run("", "sign", pack, "--sign-key", privPath, "-o", dir); code != 1 || !strings.Contains(errOut, "not a regular file") {
		t.Fatalf("exit %d stderr %q", code, errOut)
	}
	assertDirUntouched(t, dir)
	if err := renameReplace(pack, dir); err == nil {
		t.Fatal("renameReplace accepted a directory")
	}
	assertDirUntouched(t, dir)
	assertNoTempFiles(t, h.project)
}

func TestKeygenRejectsDirectoryTarget(t *testing.T) {
	h := newHarness(t)
	for _, tc := range []struct{ dirExt, fileExt string }{{".key", ".pub"}, {".pub", ".key"}} {
		prefix := filepath.Join(h.project, "k"+tc.dirExt[1:])
		makeDirWithFile(t, prefix+tc.dirExt)
		for _, extra := range [][]string{nil, {"--force"}} {
			code, _, errOut := h.run("", append([]string{"keygen", "-o", prefix}, extra...)...)
			if code != 1 || !strings.Contains(errOut, "not a regular file") {
				t.Errorf("%s %v: exit %d stderr %q", tc.dirExt, extra, code, errOut)
			}
			assertDirUntouched(t, prefix+tc.dirExt)
			if exists(prefix + tc.fileExt) {
				t.Errorf("refused keygen wrote %s", tc.fileExt)
			}
		}
		// --force must not replace the other half before failing.
		writeTestFile(t, prefix+tc.fileExt, "old")
		if code, _, _ := h.run("", "keygen", "--force", "-o", prefix); code != 1 {
			t.Errorf("%s --force: exit %d, want 1", tc.dirExt, code)
		}
		if readTestFile(t, prefix+tc.fileExt) != "old" {
			t.Errorf("refused keygen --force replaced %s", tc.fileExt)
		}
		assertDirUntouched(t, prefix+tc.dirExt)
	}
	assertNoTempFiles(t, h.project)
}

func TestExportRedactsTrajirPrivateKey(t *testing.T) {
	h := newHarness(t)
	privPath, pubHex, _ := genKeys(t, h, h.project, "signer")
	privHex := readKeyHex(t, privPath)
	in := map[string]any{"command": "cat signer.key"}
	h.mustRun(claudeEvent(h, "t1", "Bash", in, nil), "hook", "pre", "--host", "claude")
	resp := map[string]any{"tool_response": "contents: " + readTestFile(t, privPath) + "public: " + pubHex}
	h.mustRun(claudeEvent(h, "t1", "Bash", in, resp), "hook", "post", "--host", "claude")

	plain := exportUnsigned(t, h, "claude-abc123", "plain.tir")
	if !strings.Contains(zipMembers(t, plain)["nodes.ndjson"], privHex) {
		t.Fatal("plain export does not contain the key; redaction test would be vacuous")
	}
	red := filepath.Join(h.project, "red.tir")
	h.mustRun("", "export", "--project", h.project, "--host", "claude", "--trajectory", "claude-abc123", "--redacted", "-o", red)
	all := strings.Join(values(zipMembers(t, red)), "")
	if strings.Contains(all, privHex[:64]) {
		t.Fatal("--redacted export still contains the private key")
	}
	if !strings.Contains(all, "[REDACTED]") {
		t.Fatal("--redacted export has no [REDACTED] marker")
	}
}
