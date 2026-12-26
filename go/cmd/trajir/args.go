package main

import (
	"flag"
	"strings"
)

// parseFlagsAnywhere parses args like fs.Parse, except that flags may come
// after positional arguments: "verify pack.tir --json" parses the same as
// "verify --json pack.tir". The standard library stops looking for flags at
// the first positional argument, so a trailing flag was left as an extra
// positional and rejected.
//
// "--" still ends the flags. Everything after it is positional, even when it
// looks like a flag, so "verify -- --json" treats "--json" as the path.
// A lone "-" is positional, as in fs.Parse.
func parseFlagsAnywhere(fs *flag.FlagSet, args []string) error {
	flags := make([]string, 0, len(args)+1)
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if len(a) < 2 || a[0] != '-' {
			positional = append(positional, a)
			continue
		}
		flags = append(flags, a)
		name, inlineValue, ok := flagName(a)
		if !ok || inlineValue || name == "h" || name == "help" {
			// Malformed, "-name=value", or a help request: fs.Parse decides.
			continue
		}
		f := fs.Lookup(name)
		if f == nil || isBoolFlag(f.Value) {
			// Unknown flags are reported by fs.Parse, and a bool flag takes
			// no separate value.
			continue
		}
		if i+1 < len(args) {
			// The next argument is this flag's value, even if it looks like
			// a flag or is "--".
			i++
			flags = append(flags, args[i])
		}
	}
	if err := fs.Parse(flags); err != nil {
		return err
	}
	// Hand the positional arguments back through a second parse. Joining
	// them to the flags after a "--" would let a value flag at the end,
	// such as "verify pack.tir --trust-key", swallow the "--" as its value.
	// Parsing again keeps the flags already set and replaces the leftovers.
	if len(positional) == 0 {
		return nil
	}
	return fs.Parse(append([]string{"--"}, positional...))
}

// flagName returns the flag name in a, whether the value was given inline
// with "=", and whether a has valid flag syntax. It follows parseOne in the
// flag package.
func flagName(a string) (name string, inlineValue bool, ok bool) {
	s := strings.TrimPrefix(a, "-")
	s = strings.TrimPrefix(s, "-")
	if s == "" || s[0] == '-' || s[0] == '=' {
		return "", false, false
	}
	if i := strings.IndexByte(s, '='); i > 0 {
		return s[:i], true, true
	}
	return s, false, true
}

func isBoolFlag(v flag.Value) bool {
	bf, ok := v.(interface{ IsBoolFlag() bool })
	return ok && bf.IsBoolFlag()
}
