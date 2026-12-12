package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/hosthook"
)

func cmdRecord(args []string, c cliIO) int {
	if len(args) < 1 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(c.stderr, "usage: trajir record <start|stop|status> [--target DIR] [--force]")
		return 2
	}
	sub := args[0]
	fs := flag.NewFlagSet("record", flag.ContinueOnError)
	fs.SetOutput(c.stderr)
	target := fs.String("target", "", "project directory (default: user-wide ~/.trajir/recording.json)")
	force := fs.Bool("force", false, "allow stopping even if a session has a pending tool call")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(c.stderr, "trajir record %s: unexpected argument %q\nusage: trajir record <start|stop|status> [--target DIR] [--force]\n", sub, fs.Arg(0))
		return 2
	}
	if *force && sub != "stop" {
		fmt.Fprintf(c.stderr, "trajir record %s: --force is only valid with stop\n", sub)
		return 2
	}

	cwd, _ := os.Getwd()
	switch sub {
	case "start", "stop":
		enabled := sub == "start"
		st, err := hosthook.SetRecording(enabled, hosthook.RecordOptions{
			ProjectDir: *target,
			WorkDir:    c.getenv("TRAJIR_WORK_DIR"),
			Cwd:        cwd,
			Getenv:     c.getenv,
			Force:      *force,
		})
		if err != nil {
			fmt.Fprintf(c.stderr, "trajir record %s: %v\n", sub, err)
			return 1
		}
		state := "ON"
		if !st.Enabled {
			state = "OFF"
		}
		fmt.Fprintf(c.stdout, "trajir: recording is %s (%s: %s) for new sessions\n", state, st.Scope, st.Path)
		if *target == "" && cwd != "" {
			if eff, err := hosthook.IsRecordingEnabled(cwd, c.getenv); err == nil && eff.Scope == "project" && eff.Enabled != st.Enabled {
				effState := "ON"
				if !eff.Enabled {
					effState = "OFF"
				}
				fmt.Fprintf(c.stderr, "note: current directory project config (%s) overrides this and keeps recording %s here\n", eff.Path, effState)
			}
		}
		return 0
	case "status":
		proj := *target
		if proj == "" {
			proj = cwd
		}
		st, err := hosthook.IsRecordingEnabled(proj, c.getenv)
		if err != nil {
			fmt.Fprintf(c.stderr, "trajir record status: %v\n", err)
			return 1
		}
		state := "ON"
		if !st.Enabled {
			state = "OFF"
		}
		fmt.Fprintf(c.stdout, "recording: %s (source=%s path=%s)\n", state, st.Scope, st.Path)
		return 0
	default:
		fmt.Fprintf(c.stderr, "trajir record: unknown subcommand %q (want start, stop, status)\n", sub)
		return 2
	}
}
