package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/tir"
)

const keygenUsage = "usage: trajir keygen [-o prefix] [--force] [--json]"

// cmdKeygen writes a new Ed25519 signing keypair:
//
//	<prefix>.key  trajir-private-key:<hex> private key, mode 0600
//	<prefix>.pub  hex public key, mode 0644, ready for trajir verify --trust-key
//
// The private key is only written to its file, never printed.
func cmdKeygen(args []string, c cliIO) int {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	fs.SetOutput(c.stderr)
	prefix := fs.String("o", "trajir-signing", "output prefix; writes <prefix>.key and <prefix>.pub")
	force := fs.Bool("force", false, "overwrite existing key files")
	asJSON := fs.Bool("json", false, "print the key paths, public key and key id as JSON")
	if err := parseFlagsAnywhere(fs, args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(c.stderr, "trajir keygen: unexpected argument %q\n%s\n", fs.Arg(0), keygenUsage)
		return 2
	}
	if *prefix == "" {
		fmt.Fprintf(c.stderr, "trajir keygen: -o prefix is empty\n%s\n", keygenUsage)
		return 2
	}
	privPath := *prefix + ".key"
	pubPath := *prefix + ".pub"
	// Check both paths before writing either, so a directory at <prefix>.pub
	// does not leave <prefix>.key already replaced.
	for _, p := range []string{privPath, pubPath} {
		if err := checkReplaceable(p); err != nil {
			fmt.Fprintf(c.stderr, "trajir keygen: %v\n", err)
			return 1
		}
	}
	if !*force {
		for _, p := range []string{privPath, pubPath} {
			if _, err := os.Lstat(p); err == nil {
				fmt.Fprintf(c.stderr, "trajir keygen: %s already exists (pass --force to overwrite)\n", p)
				return 1
			}
		}
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		fmt.Fprintf(c.stderr, "trajir keygen: generate key: %v\n", err)
		return 1
	}
	if err := writeKeyFile(privPath, []byte(privateKeyPrefix+hex.EncodeToString(priv)+"\n"), 0o600, *force); err != nil {
		fmt.Fprintf(c.stderr, "trajir keygen: %v\n", err)
		return 1
	}
	pubHex := hex.EncodeToString(pub)
	if err := writeKeyFile(pubPath, []byte(pubHex+"\n"), 0o644, *force); err != nil {
		// Do not leave a private key whose public half was not written.
		if !*force {
			_ = os.Remove(privPath)
		}
		fmt.Fprintf(c.stderr, "trajir keygen: %v\n", err)
		return 1
	}
	keyID := tir.KeyID(pub)
	if *asJSON {
		enc := json.NewEncoder(c.stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]string{
			"private_key_file": privPath,
			"public_key_file":  pubPath,
			"public_key":       pubHex,
			"key_id":           keyID,
		})
		return 0
	}
	fmt.Fprintf(c.stdout, "private key: %s\npublic key:  %s\npublic key (hex): %s\nkey id: %s\n", privPath, pubPath, pubHex, keyID)
	return 0
}
