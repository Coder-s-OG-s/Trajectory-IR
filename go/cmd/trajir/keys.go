package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/tir"
)

// Signing keys on disk use hex text. A public key file holds the bare hex
// that trajir verify --trust-key takes. A private key file holds
// "trajir-private-key:" followed by the full 64-byte Ed25519 private key
// (seed followed by public key) as hex, which is what tir.Sign and
// tir.ExportOptions.SignKey accept. The prefix lets the Go and Python
// redactors recognise a leaked key, and keeps a public key from being
// mistaken for a private one. 32-byte seeds are not accepted.
const privateKeyPrefix = "trajir-private-key:"

// emptyFlag returns the first of names that was passed on the command line
// with an empty value. An unset shell variable such as --sign-key "$KEY"
// would otherwise look the same as leaving the flag out.
func emptyFlag(fs *flag.FlagSet, names ...string) string {
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	for _, name := range names {
		if set[name] && strings.TrimSpace(fs.Lookup(name).Value.String()) == "" {
			if len(name) == 1 {
				return "-" + name
			}
			return "--" + name
		}
	}
	return ""
}

// writeKeyFile writes data to path. Without force it refuses to replace an
// existing file (O_EXCL), so a key is never clobbered by accident. With
// force it writes a sibling temp file and renames it into place, so a
// failed write leaves the old file intact. The mode is applied explicitly
// because the process umask can only lower the mode passed at creation,
// and an overwritten file keeps its old mode otherwise.
func writeKeyFile(path string, data []byte, perm os.FileMode, force bool) error {
	if !force {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				return fmt.Errorf("%s already exists (pass --force to overwrite)", path)
			}
			return err
		}
		if _, err := f.Write(data); err != nil {
			_ = f.Close()
			_ = os.Remove(path)
			return err
		}
		if err := f.Chmod(perm); err != nil {
			_ = f.Close()
			_ = os.Remove(path)
			return err
		}
		return f.Close()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	fail := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		return fail(err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := renameReplace(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// readPrivateKeyFile loads an Ed25519 private key in the form written by
// trajir keygen. Errors never include key material.
func readPrivateKeyFile(path string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read signing key: %w", err)
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return nil, fmt.Errorf("signing key %s is empty", path)
	}
	hexKey, ok := strings.CutPrefix(text, privateKeyPrefix)
	if !ok {
		return nil, fmt.Errorf("signing key %s is not a trajir private key (want %s<hex>, as written by trajir keygen; a .pub file cannot sign)", path, privateKeyPrefix)
	}
	decoded, err := hex.DecodeString(hexKey)
	if err != nil {
		return nil, fmt.Errorf("signing key %s is not hex (want the %d-byte Ed25519 private key as %d hex chars, as written by trajir keygen)", path, ed25519.PrivateKeySize, 2*ed25519.PrivateKeySize)
	}
	if len(decoded) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("signing key %s decodes to %d bytes, want %d (private key)", path, len(decoded), ed25519.PrivateKeySize)
	}
	// Reject a key whose embedded public half does not match its seed,
	// which would otherwise sign with a public key verify cannot match.
	derived := ed25519.NewKeyFromSeed(decoded[:ed25519.SeedSize])
	if !equalBytes(derived, decoded) {
		return nil, fmt.Errorf("signing key %s is not a valid Ed25519 private key", path)
	}
	return ed25519.PrivateKey(decoded), nil
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := range a {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}

// checkKeyID compares an optional --key-id with the id derived from pub.
// signer.key_id in a package is always tir.KeyID(pub); verification rejects
// any other value, so a mismatched --key-id is refused before signing.
func checkKeyID(want string, pub ed25519.PublicKey) error {
	got := tir.KeyID(pub)
	if want != "" && !strings.EqualFold(strings.TrimSpace(want), got) {
		return fmt.Errorf("--key-id %q does not match this key (its key id is %s)", want, got)
	}
	return nil
}

// checkReplaceable returns an error unless dest is missing or a regular
// file. Directories, symlinks and special files are never replaced.
func checkReplaceable(dest string) error {
	st, err := os.Lstat(dest)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file; refusing to replace it", dest)
	}
	return nil
}

// renameReplace renames src onto dest, replacing dest. On Windows a rename
// cannot replace an existing file, so dest is moved aside first and put
// back if the second rename fails.
func renameReplace(src, dest string) error {
	if err := checkReplaceable(dest); err != nil {
		return err
	}
	err := os.Rename(src, dest)
	if err == nil {
		return nil
	}
	if _, statErr := os.Lstat(dest); statErr != nil {
		return err
	}
	bak := dest + ".trajir-replace-bak"
	_ = os.Remove(bak)
	if mvErr := os.Rename(dest, bak); mvErr != nil {
		return err
	}
	if err := os.Rename(src, dest); err != nil {
		_ = os.Rename(bak, dest)
		return err
	}
	_ = os.Remove(bak)
	return nil
}
