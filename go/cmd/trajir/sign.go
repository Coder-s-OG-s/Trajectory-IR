package main

import (
	"crypto/ed25519"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/tir"
)

const signUsage = "usage: trajir sign --sign-key FILE [--key-id ID] [--signer-id ID] [-o out.tir] <pack.tir>"

// cmdSign adds or replaces the SIGNATURE member of an existing .tir package.
// Without -o, or when -o names the input, the package is signed in place.
// Symlinks in the input path are resolved first, so the real file is signed.
func cmdSign(args []string, c cliIO) int {
	fs := flag.NewFlagSet("sign", flag.ContinueOnError)
	fs.SetOutput(c.stderr)
	keyPath := fs.String("sign-key", "", "file holding the Ed25519 private key (from trajir keygen)")
	keyID := fs.String("key-id", "", "expected key id of --sign-key; fails if it does not match")
	signerID := fs.String("signer-id", "", "optional signer identity written to SIGNATURE signer.id")
	out := fs.String("o", "", "write the signed package here instead of signing in place")
	if err := parseFlagsAnywhere(fs, args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		if fs.NArg() > 1 {
			fmt.Fprintf(c.stderr, "trajir sign: unexpected argument %q\n", fs.Arg(1))
		}
		fmt.Fprintln(c.stderr, signUsage)
		return 2
	}
	if name := emptyFlag(fs, "sign-key", "key-id", "signer-id", "o"); name != "" {
		fmt.Fprintf(c.stderr, "trajir sign: %s was passed with an empty value\n%s\n", name, signUsage)
		return 2
	}
	if *keyPath == "" {
		fmt.Fprintf(c.stderr, "trajir sign: --sign-key is required\n%s\n", signUsage)
		return 2
	}
	path := fs.Arg(0)
	priv, err := readPrivateKeyFile(*keyPath)
	if err != nil {
		fmt.Fprintf(c.stderr, "trajir sign: %v\n", err)
		return 1
	}
	pub := priv.Public().(ed25519.PublicKey)
	if err := checkKeyID(*keyID, pub); err != nil {
		fmt.Fprintf(c.stderr, "trajir sign: %v\n", err)
		return 2
	}
	if *out != "" && sameFile(*out, *keyPath) {
		fmt.Fprintf(c.stderr, "trajir sign: -o %s is the --sign-key file; refusing to overwrite it\n", *out)
		return 2
	}

	src, err := filepath.EvalSymlinks(path)
	if err != nil {
		fmt.Fprintf(c.stderr, "trajir sign: %v\n", err)
		return 1
	}
	dest, shown := src, path
	if *out != "" && !sameFile(*out, src) {
		dest, shown = *out, *out
	}
	if err := signPackage(src, dest, priv, tir.SignerMeta{ID: *signerID}, tir.Sign); err != nil {
		fmt.Fprintf(c.stderr, "trajir sign: %s: %v\n", path, err)
		return 1
	}
	fmt.Fprintf(c.stdout, "signed %s (key id %s)\n", shown, tir.KeyID(pub))
	return 0
}

// sameFile reports whether a and b name the same file. Existing files are
// compared by identity, which covers symlinks and hard links.
func sameFile(a, b string) bool {
	sa, errA := os.Stat(a)
	sb, errB := os.Stat(b)
	if errA == nil && errB == nil {
		return os.SameFile(sa, sb)
	}
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	return errA == nil && errB == nil && absA == absB
}

type signFunc func(path string, key ed25519.PrivateKey, meta tir.SignerMeta) error

// signPackage copies src to a temp file in dest's directory, checks and
// signs that copy, and only then renames it onto dest. On any failure the
// temp file is removed and dest is left as it was. dest keeps src's
// permission bits.
func signPackage(src, dest string, key ed25519.PrivateKey, meta tir.SignerMeta, sign signFunc) error {
	if err := checkReplaceable(dest); err != nil {
		return err
	}
	tmpName, err := copyToTemp(src, filepath.Dir(dest))
	if err != nil {
		return err
	}
	defer func() {
		// Windows cannot remove a read-only file.
		if _, err := os.Lstat(tmpName); err == nil {
			_ = os.Chmod(tmpName, 0o600)
			_ = os.Remove(tmpName)
		}
	}()
	// tir.Sign signs any zip. tir.Load rejects broken packages and ones
	// whose existing SIGNATURE no longer matches their contents. It checks
	// that signature against the key embedded in it, with no trust list, so
	// a valid signature from another key can still be replaced.
	if _, err := tir.Load(tmpName); err != nil {
		if errors.Is(err, tir.ErrSignature) {
			return fmt.Errorf("refusing to re-sign a package whose existing signature is invalid: %w", err)
		}
		return fmt.Errorf("refusing to sign an invalid package: %w", err)
	}
	if err := sign(tmpName, key, meta); err != nil {
		return err
	}
	return renameReplace(tmpName, dest)
}

// copyToTemp copies src to a new temp file in dir and returns its name.
func copyToTemp(src, dir string) (string, error) {
	st, err := os.Stat(src)
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() {
		return "", errors.New("not a regular file")
	}
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(dir, ".tir-sign-copy-*.tmp")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	fail := func(err error) (string, error) {
		_ = tmp.Close()
		_ = os.Chmod(tmpName, 0o600)
		_ = os.Remove(tmpName)
		return "", err
	}
	if _, err := io.Copy(tmp, in); err != nil {
		return fail(err)
	}
	if err := tmp.Chmod(st.Mode().Perm()); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		return fail(err)
	}
	return tmpName, nil
}
