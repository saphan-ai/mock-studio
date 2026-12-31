package skillcheck

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saphan-ai/mock-studio/conformance/testdata/nullmock"
)

// nullmockBin is the conformance suite's null mock, built once. It is the mock the fixture skills serve.
var nullmockBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "skillcheck-test")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	nullmockBin = filepath.Join(dir, "nullmock")
	if out, err := exec.Command("go", "build", "-o", nullmockBin, "../../testdata/nullmock/cmd/nullmock").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "building the null mock failed: %v\n%s", err, out)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

const secretValue = "s3cr3t-Value-4711"

// goodSkill is a skill the check accepts: it serves the null mock, opens a scope, makes a call whose
// shown output is what the null mock prints, and sends a bearer token and a password on the way.
func goodSkill() string {
	return strings.NewReplacer("BIN", nullmockBin, "SECRET", secretValue).Replace(`---
name: null-mock
description: A fixture skill for the check's own tests.
license: Apache-2.0
metadata:
  saphan.origin: mock-studio/conformance/testdata
  saphan.contract: mocks.adapter/v1
---

# null mock

<!-- example serve -->
` + "```sh" + `
BIN -mode http -control 127.0.0.1:9100
` + "```" + `

<!-- example open ports=18080 -->
` + "```sh" + `
curl -s -X POST http://127.0.0.1:9100/_mock/v1/scopes -d '{"run_id":"demo-run","listener":{"protocol":"http","host":"127.0.0.1","port":18080}}'
` + "```" + `

<!-- example call -->
` + "```sh" + `
curl -s -H 'Authorization: Bearer SECRET' http://127.0.0.1:18080/hello
` + "```" + `

` + "```output" + `
ok
` + "```" + `

<!-- example login -->
` + "```sh" + `
curl -s -u agent:SECRET http://127.0.0.1:18080/hello
` + "```" + `

| setting | meaning |
|---|---|
| ` + "`status_code`" + ` | the status every call answers with |
`)
}

// fixture writes the skill and the null mock's manifest into a directory and returns it.
func fixture(t *testing.T, skill string) string {
	t.Helper()
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(skill), 0o600))
	must(t, os.WriteFile(filepath.Join(dir, "mocks.manifest.json"), nullmock.ManifestBytes(nullmock.ModeHTTP, "", "http://127.0.0.1:9100"), 0o600))
	return dir
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func check(t *testing.T, skill string) *Result {
	t.Helper()
	dir := fixture(t, skill)
	res, err := Check(context.Background(), Options{Root: dir, Dir: dir, ServeWait: 60 * time.Second, ExampleWait: 30 * time.Second})
	must(t, err)
	return res
}

// refusedWith asserts that exactly the codes want were refused, each naming subject.
func refusedWith(t *testing.T, res *Result, code, subject string) {
	t.Helper()
	for _, f := range res.Findings {
		if f.Code == code && f.Subject == subject && !f.Unrun {
			if !strings.Contains(f.Message, subject) && subject != "" {
				t.Errorf("the refusal %s does not name %q in its message: %s", code, subject, f.Message)
			}
			return
		}
	}
	t.Fatalf("no refusal %s naming %q; findings: %+v", code, subject, res.Findings)
}

func TestGoodSkillPasses(t *testing.T) {
	res := check(t, goodSkill())
	if len(res.Findings) != 0 {
		t.Fatalf("a good skill was refused: %+v", res.Findings)
	}
	if len(res.Examples) != 3 {
		t.Fatalf("ran %d examples, want 3: %+v", len(res.Examples), res.Examples)
	}
	for _, e := range res.Examples {
		if e.Status != "PASS" {
			t.Errorf("example %s: %s", e.Name, e.Status)
		}
	}
}

// Negative controls (law #27): each mutates exactly one thing of the good skill.

func TestControlSkillNamingAnOperationTheManifestLacks(t *testing.T) {
	skill := goodSkill() + "\n| operation | method |\n|---|---|\n| `deleteEverything` | DELETE |\n"
	refusedWith(t, check(t, skill), CodeOperationNotDecl, "deleteEverything")
}

func TestControlSkillNamingASettingTheManifestLacks(t *testing.T) {
	skill := strings.Replace(goodSkill(), "| `status_code` |", "| `status_code` | ok |\n| `fail_rate` |", 1)
	refusedWith(t, check(t, skill), CodeSettingNotDecl, "fail_rate")
}

func TestControlSettingTheManifestDeclaresAndTheSkillOmits(t *testing.T) {
	skill := strings.Replace(goodSkill(), "| `status_code` | the status every call answers with |\n", "", 1)
	refusedWith(t, check(t, skill), CodeSettingUndoc, "status_code")
}

func TestControlWorkedExampleWhoseExpectedOutputIsChanged(t *testing.T) {
	skill := strings.Replace(goodSkill(), "```output\nok\n```", "```output\nokay\n```", 1)
	res := check(t, skill)
	refusedWith(t, res, CodeOutputMismatch, "call")
	for _, f := range res.Findings {
		if f.Code == CodeOutputMismatch && !strings.Contains(f.Message, `"call"`) {
			t.Errorf("the refusal does not name the block: %s", f.Message)
		}
	}
}

func TestControlExampleThatExitsNonZero(t *testing.T) {
	skill := strings.Replace(goodSkill(), "curl -s -u agent:"+secretValue+" http://127.0.0.1:18080/hello", "exit 7", 1)
	refusedWith(t, check(t, skill), CodeExampleFailed, "login")
}

// A marked shell block writes ${TMPDIR:-<default>}, because an ordinary login may not set TMPDIR. The rows
// call the rule on the parsed text, so their answer does not depend on the environment of the test.
func TestExampleTmpdirNeedsADefault(t *testing.T) {
	login := "curl -s -u agent:" + secretValue + " http://127.0.0.1:18080/hello"
	serve := "-mode http -control 127.0.0.1:9100"
	inLogin := func(command string) string { return strings.Replace(goodSkill(), login, command, 1) }
	for _, row := range []struct {
		name    string
		skill   string
		refused string // the example the refusal names; empty when the skill is accepted
	}{
		{"bare", inLogin(`cat "$TMPDIR/x"`), "login"},
		{"braced", inLogin(`cat "${TMPDIR}/x"`), "login"},
		{"default only when unset", inLogin(`cat "${TMPDIR-x}/x"`), "login"},
		{"suffix removed", inLogin(`cat "${TMPDIR%/}/x"`), "login"},
		{"length", inLogin(`echo "${#TMPDIR}"`), "login"},
		{"empty default", inLogin(`cat "${TMPDIR:-}/x"`), "login"},
		{"a second use without one", inLogin(`cp "${TMPDIR:-/tmp}/x" "$TMPDIR/y"`), "login"},
		{"serve block", strings.Replace(goodSkill(), serve, serve+` >"$TMPDIR/serve.log"`, 1), "serve"},
		{"with a default", inLogin(`cat "${TMPDIR:-/tmp}/x"`), ""},
		{"another variable", inLogin(`echo "$TMPDIRS ${TMPDIRS} $TMPDIR_A"`), ""},
		{"unmarked block", goodSkill() + "\n```sh\ncat \"$TMPDIR/x\"\n```\n", ""},
	} {
		t.Run(row.name, func(t *testing.T) {
			s := Parse("SKILL.md", row.skill)
			got := tmpdirFindings(s)
			if row.refused == "" {
				if len(got) != 0 {
					t.Fatalf("refused: %+v", got)
				}
				return
			}
			line := 0
			for _, b := range s.Blocks {
				if b.Marker != nil && (b.Marker.Name == row.refused || b.Marker.Serve && row.refused == "serve") {
					line = b.Line
				}
			}
			if len(got) != 1 || got[0].Code != CodeTmpdirWithoutDefault || got[0].Subject != row.refused || got[0].Line != line || line == 0 {
				t.Fatalf("want one %s naming %q at line %d, got %+v", CodeTmpdirWithoutDefault, row.refused, line, got)
			}
			if !strings.Contains(got[0].Message, row.refused) || !strings.Contains(got[0].Message, fmt.Sprintf("line %d", line)) {
				t.Errorf("the message does not name the example and the line: %s", got[0].Message)
			}
		})
	}
	t.Run("through Check", func(t *testing.T) {
		refusedWith(t, check(t, inLogin(`echo "$TMPDIR"`)), CodeTmpdirWithoutDefault, "login")
	})
}

func TestControlFrontMatterFieldRemoved(t *testing.T) {
	for _, field := range []string{"name", "description", "license", "metadata"} {
		t.Run(field, func(t *testing.T) {
			skill := goodSkill()
			lines := strings.Split(skill, "\n")
			var kept []string
			skipping := false
			for i, l := range lines {
				if i > 0 && l == "---" {
					skipping = false
				}
				if strings.HasPrefix(l, field+":") {
					skipping = true
					continue
				}
				if skipping && strings.HasPrefix(l, "  ") {
					continue
				}
				kept = append(kept, l)
			}
			refusedWith(t, check(t, strings.Join(kept, "\n")), CodeFrontMissing, field)
		})
	}
}

func TestControlFrontMatterFieldWrong(t *testing.T) {
	refusedWith(t, check(t, strings.Replace(goodSkill(), "license: Apache-2.0", "license: MIT", 1)), CodeFrontWrong, "license")
	refusedWith(t, check(t, strings.Replace(goodSkill(), "name: null-mock", "name: Null_Mock", 1)), CodeFrontWrong, "name")
	refusedWith(t, check(t, strings.Replace(goodSkill(), "saphan.contract: mocks.adapter/v1", "saphan.contract: mocks.adapter/v9", 1)), CodeFrontWrong, "metadata.saphan.contract")
}

func TestSkillWithoutServeBlockIsRefused(t *testing.T) {
	skill := strings.Replace(goodSkill(), "<!-- example serve -->", "", 1)
	refusedWith(t, check(t, skill), CodeServeMissing, "")
}

func TestExampleRequiringAMissingToolIsUnrunNotPassed(t *testing.T) {
	skill := strings.Replace(goodSkill(), "<!-- example login -->", "<!-- example login requires=no-such-tool-4711 -->", 1)
	res := check(t, skill)
	if res.Refused() != 0 || res.Unrun() != 4 {
		t.Fatalf("want every block UNRUN (serve, open, call, login) and no refusal, got %+v", res.Findings)
	}
}

func TestMalformedMarkerIsNamed(t *testing.T) {
	skill := strings.Replace(goodSkill(), "<!-- example login -->", "<!-- example login speed=fast -->", 1)
	res := check(t, skill)
	found := false
	for _, f := range res.Findings {
		found = found || (f.Code == CodeMarkerInvalid && strings.Contains(f.Message, "speed"))
	}
	if !found {
		t.Fatalf("no marker refusal naming the attribute: %+v", res.Findings)
	}
}

// No secret in a log (law #56): a credential the examples send is named, never printed.

func TestNoSecretInTheCheckOutput(t *testing.T) {
	leakyStderr := strings.Replace(goodSkill(), "curl -s -u agent:"+secretValue+" http://127.0.0.1:18080/hello",
		`echo "retrying with Authorization: Bearer `+secretValue+` and password=`+secretValue+`" >&2; exit 7 # raw-command-marker-4711`, 1)
	leakyOutput := strings.Replace(goodSkill(), "```output\nok\n```", "```output\nok\n```\n", 1)
	leakyOutput = strings.Replace(leakyOutput, "curl -s -u agent:"+secretValue+" http://127.0.0.1:18080/hello",
		`echo "password: `+secretValue+`"`, 1) + "\n<!-- example shown -->\n```sh\necho \"token=" + secretValue + "\"\n```\n\n```output\ntoken=other\n```\n"
	for name, skill := range map[string]string{"passing": goodSkill(), "failing-stderr": leakyStderr, "failing-output": leakyOutput} {
		t.Run(name, func(t *testing.T) {
			dir := fixture(t, skill)
			var stdout, stderr bytes.Buffer
			code := Main(context.Background(), []string{"--dir", dir, "--root", dir, "-v"}, &stdout, &stderr)
			all := stdout.String() + stderr.String()
			if strings.Contains(all, secretValue) {
				t.Fatalf("the credential value is in the check's output (exit %d):\n%s", code, all)
			}
			if strings.Contains(all, "curl") || strings.Contains(all, "raw-command-marker-4711") {
				t.Errorf("the text of an example command is in the check's output:\n%s", all)
			}
			if name == "passing" {
				if code != ExitPass {
					t.Fatalf("exit %d:\n%s", code, all)
				}
				for _, want := range []string{"authorization", "bearer token", "password"} {
					if !strings.Contains(all, want) {
						t.Errorf("the output does not name the credential %q:\n%s", want, all)
					}
				}
				return
			}
			if code != ExitRefused {
				t.Fatalf("exit %d, want %d:\n%s", code, ExitRefused, all)
			}
		})
	}
}

func TestRedactorFindsTheShapesOfACredential(t *testing.T) {
	cases := map[string]string{
		`curl -H 'Authorization: Bearer abc123def456' http://x`:                 `abc123def456`,
		`curl -u agent:hunter2pw http://x`:                                      `hunter2pw`,
		`-d '{"password":"pa55w0rd-x","user":"a"}'`:                             `pa55w0rd-x`,
		`-d '{\"password\":\"pa55w0rd-x\"}'`:                                    `pa55w0rd-x`,
		`--data-urlencode 'api_key=k3y-value-9'`:                                `k3y-value-9`,
		`smtp.login("agent@acme-example.test", "fictional-password-for-tests")`: `fictional-password-for-tests`,
		`http://user:pw-in-url@host/`:                                           `pw-in-url`,
		`token = "abcdef123"`:                                                   `abcdef123`,
	}
	for in, value := range cases {
		var r Redactor
		r.Learn(in)
		if out := r.Apply(in); strings.Contains(out, value) {
			t.Errorf("%q: the value %q survives as %q", in, value, out)
		}
	}
	if names := SecretNames(`curl -H 'Authorization: Bearer abc123def456'`); len(names) == 0 {
		t.Error("no credential name found for a bearer header")
	}
}

func TestOutputMatching(t *testing.T) {
	cases := []struct {
		name, want, got string
		ok              bool
	}{
		{"equal", "a\nb", "a\nb\n", true},
		{"trailing space ignored", "a  \nb", "a\nb", true},
		{"different", "a\nb", "a\nc", false},
		{"missing line", "a\nb", "a", false},
		{"extra line", "a", "a\nb", false},
		{"json formatting ignored", "{\n  \"a\": 1,\n  \"b\": [1, 2]\n}", `{"b":[1,2],"a":1}`, true},
		{"json value differs", `{"a":1}`, `{"a":2}`, false},
		{"wildcard in the middle", "a\n...\nz", "a\nb\nc\nz", true},
		{"wildcard leading", "...\nz", "a\nb\nz", true},
		{"wildcard trailing", "a\n...", "a\nb\nc", true},
		{"wildcard cannot move the start", "b\n...", "a\nb", false},
		{"wildcard cannot move the end", "...\nb", "b\nc", false},
		{"two segments in order", "a\n...\nc\n...\ne", "a\nb\nc\nd\ne", true},
		{"two segments out of order", "c\n...\na", "a\nb\nc", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if ok, why := outputMatches(c.want, c.got, plain); ok != c.ok {
				t.Fatalf("outputMatches(%q, %q) = %v (%s), want %v", c.want, c.got, ok, why, c.ok)
			}
		})
	}
}

func TestParseFindsBlocksMarkersAndTables(t *testing.T) {
	s := Parse("SKILL.md", goodSkill())
	if s.FrontErr != "" || s.Front["name"] != "null-mock" {
		t.Fatalf("front matter: %q %v", s.FrontErr, s.Front)
	}
	var marked, outputs int
	for _, b := range s.Blocks {
		if b.Marker != nil {
			marked++
			if b.Marker.Name == "call" && b.Marker.Output == nil {
				t.Error("the call example lost its output block")
			}
		}
		if b.Info == "output" {
			outputs++
		}
	}
	if marked != 4 || outputs != 1 {
		t.Errorf("marked=%d outputs=%d, want 4 and 1", marked, outputs)
	}
	if len(s.Tables) != 1 || s.Tables[0].Rows[0].Cells[0] != "`status_code`" {
		t.Errorf("tables: %+v", s.Tables)
	}
	if len(s.markerProbs) != 0 {
		t.Errorf("marker problems in a good skill: %+v", s.markerProbs)
	}
}

func TestOutputBlockWithoutAnExampleIsRefused(t *testing.T) {
	s := Parse("SKILL.md", "---\nname: a-b\n---\n```output\nx\n```\n")
	if len(s.markerProbs) != 1 {
		t.Fatalf("want one marker problem, got %+v", s.markerProbs)
	}
}

func TestSnake(t *testing.T) {
	for in, want := range map[string]string{"listOrders": "list_orders", "getOrder": "get_order", "GetHTTPThing": "get_httpthing", "a-b": "a_b"} {
		if got := Snake(in); got != want {
			t.Errorf("Snake(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStepsStreamThatEndsRightAfterItsLastLineStillDeliversIt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, `{"type":"ADDED","object":{"metadata":{"name":"a"}}}`)
	}))
	defer srv.Close()
	for i := 0; i < 300; i++ { // the line and the end are both ready: the line must win every time
		if err := runSteps(context.Background(), stepsEnv{Control: srv.URL, Port: 1, Wait: 5 * time.Second}, "WATCH "+srv.URL+"/w\nEXPECT ADDED a\nEXPECT END"); err != nil {
			t.Fatalf("round %d: %v", i, err)
		}
	}
	if err := runSteps(context.Background(), stepsEnv{Control: srv.URL, Port: 1, Wait: 5 * time.Second}, "WATCH "+srv.URL+"/w\nEXPECT ADDED b"); err == nil || !strings.Contains(err.Error(), `"a", not ADDED "b"`) {
		t.Fatalf("a wrong name was accepted or not named: %v", err)
	}
}

func TestAStreamLineBeatsTheEndWhenBothAreReady(t *testing.T) {
	for i := 0; i < 2000; i++ {
		w := &watch{lines: make(chan string, 1), ended: make(chan struct{})}
		w.lines <- "line"
		close(w.ended)
		if l, state := w.next(time.Second); state != streamLine || l != "line" {
			t.Fatalf("round %d: next returned %q, state %d; a line the stream delivered before it ended is a line", i, l, state)
		}
		if _, state := w.next(time.Second); state != streamEnded {
			t.Fatalf("round %d: after the line, state %d, want the end", i, state)
		}
	}
}
