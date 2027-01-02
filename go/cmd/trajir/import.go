package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/audit"
	nodelog "github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/log"
	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/tir"
)

const importUsage = "usage: trajir import --work-dir DIR [--require-signature] [--trust-key hex] [--trust-key-id id] <pack.tir>"

// cmdImport adds the nodes of a .tir package to nodes.sqlite in --work-dir.
// The package has to pass the same checks as trajir verify first. Until then
// nothing is written, not even an empty work dir.
func cmdImport(args []string, c cliIO) int {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(c.stderr)
	workDir := fs.String("work-dir", "", "run directory for nodes.sqlite; created if missing")
	sig := addSignatureFlags(fs)
	if err := parseFlagsAnywhere(fs, args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(c.stderr, importUsage)
		return 2
	}
	if *workDir == "" {
		fmt.Fprintf(c.stderr, "trajir import: --work-dir is required\n%s\n", importUsage)
		return 2
	}
	path := fs.Arg(0)
	opts := sig.options()
	res, err := audit.VerifyFile(path, opts)
	if err != nil {
		fmt.Fprintf(c.stderr, "trajir import: %v\n", err)
		return 2
	}
	if !res.OK {
		printFindings(c.stderr, path, res)
		return 1
	}

	if err := os.MkdirAll(*workDir, 0o700); err != nil {
		fmt.Fprintf(c.stderr, "trajir import: %v\n", err)
		return 1
	}
	logPath := filepath.Join(*workDir, "nodes.sqlite")
	nl, err := nodelog.Open(logPath)
	if err != nil {
		fmt.Fprintf(c.stderr, "trajir import: %s: %v\n", logPath, err)
		return 1
	}
	defer nl.Close()
	pkg, err := tir.ImportWithOptions(path, nl, tir.ImportOptions{Verify: tir.VerifyOptions{
		RequireSignature: opts.RequireSignature,
		TrustedKeys:      opts.TrustedKeys,
		TrustedKeyIDs:    opts.TrustedKeyIDs,
	}})
	if errors.Is(err, nodelog.ErrSlotConflict) {
		fmt.Fprintf(c.stderr, "trajir import: %s already has a different node in the same place, nothing was imported: %v\n", logPath, err)
		return 1
	}
	if err != nil {
		fmt.Fprintf(c.stderr, "trajir import: %v\n", err)
		return 1
	}

	// Count by the ids on the nodes. Those are stored, and the trajectory_id
	// in the manifest is not checked against them.
	counts := map[string]int{}
	for _, n := range pkg.Nodes {
		id, _ := n["trajectory_id"].(string)
		counts[id]++
	}
	ids := make([]string, 0, len(counts))
	for id := range counts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		fmt.Fprintf(c.stdout, "OK trajectory %q, %d nodes\n", id, counts[id])
	}
	return 0
}
