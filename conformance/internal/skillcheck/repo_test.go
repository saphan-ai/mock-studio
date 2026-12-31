package skillcheck

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// repoRootDir is the root of this repository, from this package's directory.
func repoRootDir(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// skillsPass runs the check over every SKILL.md under root, end to end, the way `mocks-skillcheck --all`
// does. It is true only on ExitPass: a refused rule, a failing example and an example that was not run are
// all a failure. A skill that declares no marked example has no unrun example, so it still passes: the
// check's own exit code (3 only when an example exists and did not run) tells the two apart.
func skillsPass(root string) (bool, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var stdout, stderr bytes.Buffer
	code := Main(ctx, []string{"--root", root, "--all"}, &stdout, &stderr)
	return code == ExitPass, fmt.Sprintf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s", code, ExitPass, stdout.String(), stderr.String())
}

// TestRepositorySkillsPassTheirCheck runs the check over every SKILL.md of this repository. A skill that
// regresses (a refused rule, an example that fails, an example that is not run) turns this test red.
func TestRepositorySkillsPassTheirCheck(t *testing.T) {
	if testing.Short() {
		t.Skip("runs every skill's worked examples")
	}
	if ok, report := skillsPass(repoRootDir(t)); !ok {
		t.Errorf("the repository's own skills fail their check: %s", report)
	}
}

// TestRepositorySkillMadeEntirelyUnrunFails copies the dns skill into a scratch root and makes every one of
// its marked examples require a tool that does not exist, so none of them runs. That skill must fail.
func TestRepositorySkillMadeEntirelyUnrunFails(t *testing.T) {
	root := repoRootDir(t)
	scratch := t.TempDir()
	for _, f := range []string{"spec/MOCK_ADAPTER_V1.md", "mocks/dns/mocks.manifest.json"} {
		b, err := os.ReadFile(filepath.Join(root, f))
		must(t, err)
		must(t, os.MkdirAll(filepath.Dir(filepath.Join(scratch, f)), 0o755))
		must(t, os.WriteFile(filepath.Join(scratch, f), b, 0o644))
	}
	b, err := os.ReadFile(filepath.Join(root, "mocks/dns/SKILL.md"))
	must(t, err)
	skill := string(b)
	marked := strings.Count(skill, "<!-- example ")
	if marked == 0 {
		t.Fatal("the dns skill declares no marked example; the row has nothing to make unrun")
	}
	skill = strings.ReplaceAll(skill, " from=skill", " from=skill requires=no-such-tool-here")
	if strings.Count(skill, "requires=no-such-tool-here") != marked {
		t.Fatalf("not every one of the %d marked examples was made to require the missing tool", marked)
	}
	must(t, os.WriteFile(filepath.Join(scratch, "mocks/dns/SKILL.md"), []byte(skill), 0o644))
	ok, report := skillsPass(scratch)
	if ok {
		t.Fatalf("a skill whose every example was not run passed its check: %s", report)
	}
	if !strings.Contains(report, "unrun=") || strings.Contains(report, "unrun=0") {
		t.Errorf("the failure is not the unrun count: %s", report)
	}
}
