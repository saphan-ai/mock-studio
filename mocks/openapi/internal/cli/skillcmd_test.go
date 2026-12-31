package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const skillCmdSpec = `openapi: 3.0.3
info: {title: Tiny, version: "1"}
paths:
  /ping:
    get:
      operationId: ping
      responses:
        "200": {description: ok}
`

// runCLI runs one command line and returns its exit code and both outputs.
func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errw bytes.Buffer
	code := Run(context.Background(), args, &out, &errw)
	return code, out.String(), errw.String()
}

// tree makes a repository root with one module and one document in it, and writes the manifest.
func tree(t *testing.T) (root, spec, manifest, skill string) {
	t.Helper()
	root = t.TempDir()
	mod := filepath.Join(root, "mocks", "openapi")
	dir := filepath.Join(mod, "examples", "tiny")
	for path, text := range map[string]string{
		filepath.Join(root, "spec", "MOCK_ADAPTER_V1.md"): "spec\n",
		filepath.Join(mod, "go.mod"):                      "module example\n",
		filepath.Join(dir, "openapi.yaml"):                skillCmdSpec,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	spec, manifest, skill = filepath.Join(dir, "openapi.yaml"), filepath.Join(dir, "mocks.manifest.json"), filepath.Join(dir, "SKILL.md")
	if code, _, e := runCLI(t, "manifest", "--spec", spec, "--name", "tiny-mock", "--control-url", "http://127.0.0.1:9100", "--out", manifest); code != ExitOK {
		t.Fatalf("manifest exited %d: %s", code, e)
	}
	return root, spec, manifest, skill
}

func TestSkillCommandWritesChecksAndLeavesAnUnchangedFileAlone(t *testing.T) {
	_, spec, manifest, skill := tree(t)
	args := []string{"skill", "--spec", spec, "--manifest", manifest, "--out", skill}

	if code, _, e := runCLI(t, append(args, "--check")...); code != ExitFailed || !strings.Contains(e, "stale") {
		t.Fatalf("--check on a missing skill exited %d, want %d naming it stale: %s", code, ExitFailed, e)
	}
	if _, err := os.Stat(skill); err == nil {
		t.Fatal("--check wrote the file")
	}
	if code, out, e := runCLI(t, args...); code != ExitOK || !strings.Contains(out, "wrote") {
		t.Fatalf("skill exited %d: %s %s", code, out, e)
	}
	first, err := os.ReadFile(skill)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(first), "serve --spec examples/tiny/openapi.yaml") || !strings.Contains(string(first), "go -C mocks/openapi run") {
		t.Fatalf("the commands in the skill do not name the module and the document relative to their roots:\n%s", first)
	}
	if !strings.Contains(string(first), "saphan.generated-digest: sha256:") {
		t.Fatalf("the written skill carries no digest:\n%s", first)
	}
	before, _ := os.Stat(skill)
	if code, out, _ := runCLI(t, args...); code != ExitOK || !strings.Contains(out, "is current") {
		t.Fatalf("a second run exited %d: %s", code, out)
	}
	after, _ := os.Stat(skill)
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("an unchanged skill was rewritten")
	}
	if code, _, _ := runCLI(t, append(args, "--check")...); code != ExitOK {
		t.Fatalf("--check on a current skill exited %d", code)
	}
}

// A hand marker spelt almost right is refused by file and line, in write mode and with --check, and the
// file is left as it was.
func TestSkillCommandRefusesANearMissHandMarkerAndLeavesTheFile(t *testing.T) {
	_, spec, manifest, skill := tree(t)
	args := []string{"skill", "--spec", spec, "--manifest", manifest, "--out", skill}
	if code, _, e := runCLI(t, args...); code != ExitOK {
		t.Fatalf("skill exited %d: %s", code, e)
	}
	text, _ := os.ReadFile(skill)
	broken := strings.Replace(string(text), "<!-- hand:begin flows -->", "<!-- hand:begin Flows -->", 1)
	if broken == string(text) {
		t.Fatal("the marker was not found to break")
	}
	if err := os.WriteFile(skill, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, extra := range [][]string{nil, {"--check"}} {
		code, _, e := runCLI(t, append(append([]string{}, args...), extra...)...)
		if code == ExitOK || !strings.Contains(e, skill) || !strings.Contains(e, "line ") || !strings.Contains(e, "flows") {
			t.Fatalf("%v exited %d without naming the file and the line: %s", extra, code, e)
		}
		if after, _ := os.ReadFile(skill); string(after) != broken {
			t.Fatalf("%v changed the file", extra)
		}
	}
}

// A person's edit of the generated part is refused by name: the file and the line, what to do, and the
// file is left as it was (write mode and --check alike).
func TestSkillCommandRefusesATamperedGeneratedPart(t *testing.T) {
	_, spec, manifest, skill := tree(t)
	args := []string{"skill", "--spec", spec, "--manifest", manifest, "--out", skill}
	if code, _, e := runCLI(t, args...); code != ExitOK {
		t.Fatalf("skill exited %d: %s", code, e)
	}
	text, _ := os.ReadFile(skill)
	tampered := strings.Replace(string(text), "## Operations", "## Operations (edited)", 1)
	if err := os.WriteFile(skill, []byte(tampered), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, extra := range [][]string{nil, {"--check"}} {
		code, _, e := runCLI(t, append(append([]string{}, args...), extra...)...)
		if code == ExitOK || !strings.Contains(e, skill) || !strings.Contains(e, "would be lost") || !strings.Contains(e, "digest") {
			t.Fatalf("%v exited %d without the by-name refusal: %s", extra, code, e)
		}
		if after, _ := os.ReadFile(skill); !bytes.Equal(after, []byte(tampered)) {
			t.Fatalf("%v changed the file", extra)
		}
	}
}

// A skill that predates the digest guard is refused with a migration message naming the stamp command,
// and --digest stamps it: afterwards generation proceeds.
func TestSkillCommandDigestsAPredecessorSkill(t *testing.T) {
	_, spec, manifest, skill := tree(t)
	args := []string{"skill", "--spec", spec, "--manifest", manifest, "--out", skill}
	if code, _, e := runCLI(t, args...); code != ExitOK {
		t.Fatalf("skill exited %d: %s", code, e)
	}
	text, _ := os.ReadFile(skill)
	// strip the digest field: a file from before this change
	lines := strings.Split(string(text), "\n")
	kept := make([]string, 0, len(lines))
	for _, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "saphan.generated-digest:") {
			continue
		}
		kept = append(kept, l)
	}
	if err := os.WriteFile(skill, []byte(strings.Join(kept, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, e := runCLI(t, args...); code == ExitOK || !strings.Contains(e, "--digest") {
		t.Fatalf("write on an unstamped skill exited %d without the migration message: %s", code, e)
	}
	if code, out, e := runCLI(t, append(args, "--digest")...); code != ExitOK || !strings.Contains(out, "stamped") {
		t.Fatalf("skill --digest exited %d: %s %s", code, out, e)
	}
	stamped, _ := os.ReadFile(skill)
	if !strings.Contains(string(stamped), "saphan.generated-digest: sha256:") {
		t.Fatalf("--digest did not stamp the digest:\n%s", stamped)
	}
	if code, out, e := runCLI(t, args...); code != ExitOK || !strings.Contains(out, "is current") {
		t.Fatalf("generation after stamping exited %d: %s %s", code, out, e)
	}
}

// the document gains an operation and the manifest is not regenerated: refused, not guessed
func TestSkillCommandRefusesAStaleManifest(t *testing.T) {
	_, spec, manifest, skill := tree(t)
	args := []string{"skill", "--spec", spec, "--manifest", manifest, "--out", skill}
	if code, _, e := runCLI(t, args...); code != ExitOK {
		t.Fatalf("skill exited %d: %s", code, e)
	}
	changed := strings.Replace(skillCmdSpec, "paths:\n", "paths:\n  /pong:\n    get:\n      operationId: pong\n      responses:\n        \"200\": {description: ok}\n", 1)
	if err := os.WriteFile(spec, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, e := runCLI(t, args...); code != ExitRefused || !strings.Contains(e, "not the one this document produces") {
		t.Fatalf("a stale manifest exited %d: %s", code, e)
	}
}
