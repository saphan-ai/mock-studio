package runner

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Only this package starts a process group or a shell for a documented block. The test reads every Go file of
// the conformance module outside this package and refuses one that names the Setpgid field of a
// syscall.SysProcAttr, or that gives a shell (sh, bash, zsh, dash) as the program of exec.Command or
// exec.CommandContext.
//
// What it cannot see: a shell or a process group reached through a name held in a variable or a constant (the
// check reads string literals only); a process started by syscall.ForkExec or os.StartProcess; a process that
// makes its own group with `setsid` inside a command line; the Go files outside conformance/ (the mocks have
// their own modules); and a runner written in another language. It is a census of spellings, not a proof.
func TestNoOtherFileStartsAProcessGroupOrAShell(t *testing.T) {
	root := filepath.Join("..", "..") // the conformance module
	var seen int
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if filepath.Clean(path) == filepath.Clean(filepath.Join(root, "internal", "runner")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		seen++
		for _, why := range spellings(t, path) {
			t.Errorf("%s: %s; the one runner in internal/runner does that", path, why)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen < 10 {
		t.Fatalf("read %d Go files under %s; the walk no longer reaches the module", seen, root)
	}
}

var shells = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "/bin/sh": true, "/bin/bash": true}

// spellings names what a file does that only the runner may do.
func spellings(t *testing.T, path string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Ident:
			if x.Name == "Setpgid" {
				out = append(out, "it starts a process group (Setpgid)")
			}
		case *ast.CallExpr:
			sel, ok := x.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "exec" || (sel.Sel.Name != "Command" && sel.Sel.Name != "CommandContext") {
				return true
			}
			for _, a := range x.Args {
				if lit, ok := a.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if s, err := strconv.Unquote(lit.Value); err == nil && shells[s] {
						out = append(out, "it starts a shell ("+s+")")
					}
				}
			}
		}
		return true
	})
	return out
}

// The census's own negative control: the spellings it looks for are found in a file that holds them.
func TestTheCensusSeesTheSpellingsItRefuses(t *testing.T) {
	src := "package x\nimport (\"os/exec\"; \"syscall\")\nvar _ = syscall.SysProcAttr{Setpgid: true}\nvar _ = exec.Command(\"sh\", \"-c\", \"true\")\nvar _ = exec.CommandContext(nil, \"bash\", \"-c\", \"true\")\n"
	dir := t.TempDir()
	path := filepath.Join(dir, "x.go")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := spellings(t, path); len(got) != 3 {
		t.Fatalf("the census found %v in a file with three of its spellings, want 3", got)
	}
}
