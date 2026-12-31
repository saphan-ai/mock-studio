package skillcheck

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Exit codes of the command.
const (
	ExitPass    = 0 // every skill passed every rule and every example ran
	ExitRefused = 1 // a skill is refused
	ExitUsage   = 2 // the command line, or a file it names, could not be read
	ExitUnrun   = 3 // nothing is refused, but an example could not run on this host: that is not a pass
)

const usageText = `mocks-skillcheck refuses a mock's SKILL.md that tells an agent something its mock does not do.
The rules are in spec/SKILL_RULES_V1.md. Per skill it prints:

  REFUSED <code> [<name>] SKILL.md:<line> - <what was measured, what is refused, what to do next>
  UNRUN   <code> [<name>] SKILL.md:<line> - <why an example could not run: not a pass>
  PASS    example <name> SKILL.md:<line>        (with -v; names the credentials the example sends, never their value)
  skill <dir> refused=<n> unrun=<n> examples=<n>

Exit codes:
  0  every skill passed
  1  a skill is refused
  2  usage, or a file could not be read
  3  nothing is refused but an example could not run (UNRUN is not a pass)

Usage:
  mocks-skillcheck --dir <mock directory> [--manifest <path>] [flags]
  mocks-skillcheck --all [flags]            every mocks/*/SKILL.md and mocks/*/examples/*/SKILL.md under the root

Flags:
`

// Main runs the command line.
func Main(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mocks-skillcheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "the mock directory, holding SKILL.md")
	manifest := fs.String("manifest", "", "the manifest; default: <dir>/mocks.manifest.json, else the only <dir>/examples/*/mocks.manifest.json (of those beside a SKILL.md when there are several)")
	root := fs.String("root", "", "the repository root, where examples run; default: the nearest parent holding spec/MOCK_ADAPTER_V1.md")
	all := fs.Bool("all", false, "check every skill under <root>/mocks")
	verbose := fs.Bool("v", false, "also print one line per passing example")
	fs.Usage = func() {
		fmt.Fprint(stderr, usageText)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return ExitPass
		}
		return ExitUsage
	}
	if (*dir == "") == !*all {
		fmt.Fprintln(stderr, "mocks-skillcheck: give exactly one of --dir and --all")
		return ExitUsage
	}
	rt, err := repoRoot(*root)
	if err != nil {
		fmt.Fprintln(stderr, "mocks-skillcheck:", err)
		return ExitUsage
	}
	var dirs []string
	if *all {
		dirs, err = discover(rt)
		if err != nil {
			fmt.Fprintln(stderr, "mocks-skillcheck:", err)
			return ExitUsage
		}
	} else {
		abs, err := filepath.Abs(*dir)
		if err != nil {
			fmt.Fprintln(stderr, "mocks-skillcheck:", err)
			return ExitUsage
		}
		dirs = []string{abs}
	}
	red := &Redactor{}
	out := red.Writer(stdout)
	defer out.Close()
	refused, unrun := 0, 0
	for _, d := range dirs {
		res, err := Check(ctx, Options{Root: rt, Dir: d, ManifestPath: *manifest, Verbose: *verbose, Redact: red})
		if err != nil {
			fmt.Fprintf(stderr, "mocks-skillcheck: %s: %v\n", rel(rt, d), err)
			return ExitUsage
		}
		Print(out, rt, res, *verbose)
		refused += res.Refused()
		unrun += res.Unrun()
	}
	fmt.Fprintf(out, "skills=%d refused=%d unrun=%d\n", len(dirs), refused, unrun)
	switch {
	case refused > 0:
		return ExitRefused
	case unrun > 0:
		return ExitUnrun
	}
	return ExitPass
}

// Print writes one skill's verdict. Everything it prints is a code, a name, a line number or a
// sentence the check composed: never the text of an example command.
func Print(w io.Writer, root string, res *Result, verbose bool) {
	name := rel(root, res.Skill)
	fmt.Fprintf(w, "skill %s\n", rel(root, res.Dir))
	if verbose {
		for _, e := range res.Examples {
			if e.Status != "PASS" {
				continue
			}
			note := ""
			if len(e.Secrets) > 0 {
				note = " (sends credentials: " + strings.Join(e.Secrets, ", ") + "; values are never printed)"
			}
			fmt.Fprintf(w, "  PASS    example %s %s:%d%s\n", e.Name, name, e.Line, note)
		}
	}
	for _, f := range res.Findings {
		verdict := "REFUSED"
		if f.Unrun {
			verdict = "UNRUN  "
		}
		at := name
		if f.Line > 0 {
			at = fmt.Sprintf("%s:%d", name, f.Line)
		}
		subject := ""
		if f.Subject != "" {
			subject = " [" + f.Subject + "]"
		}
		fmt.Fprintf(w, "  %s %s%s %s - %s\n", verdict, f.Code, subject, at, f.Message)
	}
	fmt.Fprintf(w, "  skill %s refused=%d unrun=%d examples=%d\n", rel(root, res.Dir), res.Refused(), res.Unrun(), len(res.Examples))
}

func rel(root, p string) string {
	if r, err := filepath.Rel(root, p); err == nil && !strings.HasPrefix(r, "..") {
		return r
	}
	return p
}

// repoRoot is the given root, else the nearest parent of the working directory that holds the specification.
func repoRoot(given string) (string, error) {
	if given != "" {
		return filepath.Abs(given)
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for d := wd; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "spec", "MOCK_ADAPTER_V1.md")); err == nil {
			return d, nil
		}
		if filepath.Dir(d) == d {
			return "", fmt.Errorf("no parent of %s holds spec/MOCK_ADAPTER_V1.md; pass --root", wd)
		}
	}
}

// discover lists every directory under <root>/mocks that holds a SKILL.md, sorted.
func discover(root string) ([]string, error) {
	var dirs []string
	for _, pattern := range []string{"mocks/*/SKILL.md", "mocks/*/examples/*/SKILL.md"} {
		matches, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			return nil, err
		}
		for _, m := range matches {
			dirs = append(dirs, filepath.Dir(m))
		}
	}
	sort.Strings(dirs)
	if len(dirs) == 0 {
		return nil, fmt.Errorf("no mocks/*/SKILL.md under %s", root)
	}
	return dirs, nil
}
