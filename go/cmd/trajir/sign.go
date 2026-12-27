package main

import (
	"crypto/ed25519"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/tir"
)

const signUsage = "usage: trajir sign --sign-key FILE [--key-id ID] [--signer-id ID] [-o out.tir] <pack.tir>"

// cmdSign adds or replaces the SIGNATURE member of an existing .tir package.
// Without -o the package is signed in place. tir.Sign rewrites through a
// temp file in the same directory and keeps the package's permission bits.
func cmdSign(args []string, c cliIO) int {
	fs := flag.NewFlagSet("sign", flag.ContinueOnError)
	fs.SetOutput(c.stderr)
	keyPath := fs.String("sign-key", "", "file holding the hex Ed25519 private key (from trajir keygen)")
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

	target := path
	if *out != "" && !sameFile(*out, path) {
		if err := copyFile(path, *out); err != nil {
			fmt.Fprintf(c.stderr, "trajir sign: %v\n", err)
			return 1
		}
		target = *out
	}
	if err := tir.Sign(target, priv, tir.SignerMeta{ID: *signerID}); err != nil {
		if target != path {
			_ = os.Remove(target)
		}
		fmt.Fprintf(c.stderr, "trajir sign: %v\n", err)
		return 1
	}
	fmt.Fprintf(c.stdout, "signed %s (key id %s)\n", target, tir.KeyID(pub))
	return 0
}

// sameFile reports whether a and b name the same existing file.
func sameFile(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	sa, errA := os.Stat(a)
	sb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(sa, sb)
}

// copyFile copies src to dst through a temp file in dst's directory, so a
// failed copy does not leave a partial dst. dst keeps src's permission bits.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	if st.IsDir() {
		return fmt.Errorf("%s is a directory", src)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".tir-sign-copy-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	fail := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := io.Copy(tmp, in); err != nil {
		return fail(err)
	}
	if err := tmp.Chmod(st.Mode().Perm()); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := renameReplace(tmpName, dst); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
