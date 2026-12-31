package skillcheck

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Probes of the skill check: each one is a reading of the check's behaviour written as a test, failing on
// code that lacks the property and passing on code that holds it.

// withLogin replaces the login example's command of goodSkill.
func withLogin(command string) string {
	return strings.Replace(goodSkill(), "curl -s -u agent:"+secretValue+" http://127.0.0.1:18080/hello", command, 1)
}

// plain is the redaction of a test that tests the matching and not the redaction.
func plain(s string) string { return s }

// messages is every finding message of a result, joined: what the check would print about the skill.
func messages(res *Result) string {
	var b strings.Builder
	for _, f := range res.Findings {
		b.WriteString(f.Message + "\n")
	}
	return b.String()
}

// noPartOf fails when text holds a prefix or a suffix of value that is four bytes or longer.
func noPartOf(t *testing.T, text, value string) {
	t.Helper()
	for n := 4; n < len(value); n++ {
		if strings.Contains(text, value[:n]) {
			t.Errorf("the first %d bytes of a credential are in the output: %q\n%s", n, value[:n], text)
			return
		}
		if strings.Contains(text, value[len(value)-n:]) {
			t.Errorf("the last %d bytes of a credential are in the output: %q\n%s", n, value[len(value)-n:], text)
			return
		}
	}
}

var eventGrep = regexp.MustCompile(`grep -m1 '[^']*'`)

// The event-assertion examples shipped in three skills say the block "exits 0 only if the event arrives".
// With the grep pattern changed to one no event matches, the check must refuse the example.
func TestProbeBackgroundedFailureIsRefused(t *testing.T) {
	if testing.Short() {
		t.Skip("starts the real mocks")
	}
	root, err := repoRoot("")
	must(t, err)
	for _, c := range []struct{ dir, example string }{
		{"mocks/scim", "see-the-request-event"},
		{"mocks/mcp", "assert-the-call"},
		{"mocks/openapi/examples/acme-example-orders", "assert-the-fault-event"},
	} {
		t.Run(c.example, func(t *testing.T) {
			dir := filepath.Join(root, c.dir)
			if c.dir == "mocks/mcp" {
				if _, err := os.Stat(dir); os.IsNotExist(err) {
					t.Skip("mcp: deferred — mocks/mcp is not on main")
				}
			}
			raw, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
			must(t, err)
			mutated := eventGrep.ReplaceAllString(string(raw), "grep -m1 '\"kind\":\"no.such.event.kind\"'")
			if mutated == string(raw) {
				t.Fatalf("%s holds no `grep -m1 '…'` assertion any more, so this probe measures nothing", c.dir)
			}
			path := filepath.Join(t.TempDir(), "SKILL.md")
			must(t, os.WriteFile(path, []byte(mutated), 0o600))
			res, err := Check(context.Background(), Options{Root: root, Dir: dir, SkillPath: path, ServeWait: 120 * time.Second, ExampleWait: 60 * time.Second})
			must(t, err)
			refusedWith(t, res, CodeExampleFailed, c.example)
		})
	}
}

// Only the last command's status counted: an earlier line that failed passed the example.
func TestProbeEarlierLineFailingIsRefused(t *testing.T) {
	refusedWith(t, check(t, withLogin("false\ntrue")), CodeExampleFailed, "login")
}

// A credential that straddles the cut of a mismatch message is printed as its prefix.
func TestProbeMismatchClipDoesNotLeakAPrefix(t *testing.T) {
	skill := withLogin(": curl -s -u agent:" + secretValue + "\nprintf '%0140d%s\\n' 0 " + secretValue)
	skill = strings.Replace(skill, "\n```\n\n| setting", "\n```\n\n```output\ndifferent\n```\n\n| setting", 1)
	res := check(t, skill)
	refusedWith(t, res, CodeOutputMismatch, "login")
	noPartOf(t, messages(res), secretValue)
}

// A credential that straddles the start of the kept tail of a process's output is printed as its suffix.
func TestProbeTailDoesNotLeakASuffix(t *testing.T) {
	res := check(t, withLogin(": curl -s -u agent:"+secretValue+"\nprintf 'x%s%0692d\\n' "+secretValue+" 0 >&2\nexit 7"))
	refusedWith(t, res, CodeExampleFailed, "login")
	noPartOf(t, messages(res), secretValue)
}

// An API-key header is a credential in a request and in a server's echo of it, learnt or not.
func TestProbeAPIKeyHeaderIsNotEchoed(t *testing.T) {
	for _, header := range []string{"X-Api-Key: k3yvalue-90210", "X-Auth-Token: t0kenvalue-90210", "Idempotency-Key: 1dempvalue-90210", "Client-Secret: c1ientvalue-90210"} {
		value := header[strings.Index(header, ": ")+2:]
		var r Redactor
		r.Learn("curl -H '" + header + "' http://x")
		if out := r.Apply("rejected " + header); strings.Contains(out, value) {
			t.Errorf("%s: learnt from the skill, the value survives: %q", header, out)
		}
		var fresh Redactor
		if out := fresh.Apply("rejected " + header); strings.Contains(out, value) {
			t.Errorf("%s: not learnt, the value survives the standing shape: %q", header, out)
		}
	}
}

// A variable named like a credential, with a prefix, is a credential: `_` is a word character and hid it.
func TestProbeUnderscoreTokenNameIsRedacted(t *testing.T) {
	for _, in := range []string{"GITHUB_TOKEN=ghp-v4lue-90210", "MY_API_KEY=ap1-v4lue-90210", "AWS_SECRET_ACCESS_KEY=aws-v4lue-90210"} {
		value := in[strings.Index(in, "=")+1:]
		var fresh Redactor
		if out := fresh.Apply(in); strings.Contains(out, value) {
			t.Errorf("%s: the value survives: %q", in, out)
		}
	}
}

func TestProbeEmptyNameAndLicenceAreRefused(t *testing.T) {
	refusedWith(t, check(t, strings.Replace(goodSkill(), "name: null-mock", `name: ""`, 1)), CodeFrontWrong, "name")
	refusedWith(t, check(t, strings.Replace(goodSkill(), "license: Apache-2.0", `license: ""`, 1)), CodeFrontWrong, "license")
}

func TestProbeEmptyOutputBlockMatchesOnlyEmpty(t *testing.T) {
	if ok, _ := outputMatches("", "ok\n", plain); ok {
		t.Error("an empty output block matched an example that printed ok")
	}
	if ok, why := outputMatches("", "", plain); !ok {
		t.Errorf("an empty output block did not match an example that printed nothing: %s", why)
	}
	skill := strings.Replace(goodSkill(), "```output\nok\n```", "```output\n```", 1)
	refusedWith(t, check(t, skill), CodeOutputMismatch, "call")
}

func TestProbeTemplateRowDoesNotDocumentEverySetting(t *testing.T) {
	for _, row := range []string{"`<anything>`", "`s<x>`", "`status<x>`"} {
		skill := strings.Replace(goodSkill(), "| `status_code` |", "| "+row+" |", 1)
		res := check(t, skill)
		refusedWith(t, res, CodeSettingNotDecl, strings.Trim(row, "`"))
		refusedWith(t, res, CodeSettingUndoc, "status_code")
	}
}

// A tool the host lacks stops every example, so every example is UNRUN and counted.
func TestProbeEveryExampleNotRunIsCountedUnrun(t *testing.T) {
	res := check(t, strings.Replace(goodSkill(), "<!-- example login -->", "<!-- example login requires=no-such-tool-4711 -->", 1))
	if res.Refused() != 0 || res.Unrun() != 4 {
		t.Fatalf("want 4 UNRUN (serve, open, call, login) and no refusal, got refused=%d unrun=%d: %+v", res.Refused(), res.Unrun(), res.Findings)
	}
}

// An example sees PATH, HOME, TMPDIR, LANG and nothing else the checker was started with.
func TestProbeExampleSeesAReducedEnvironment(t *testing.T) {
	t.Setenv("SKILLCHECK_LEAK_PROBE", "zz-4711")
	skill := withLogin(`[ -z "$SKILLCHECK_LEAK_PROBE" ] && [ -n "$PATH" ] && [ -n "$HOME" ]`)
	res := check(t, skill)
	if len(res.Findings) != 0 {
		t.Fatalf("the example saw the checker's environment: %+v", res.Findings)
	}
}

// The redaction, and not the absence of a credential, keeps a value out of the report: with the
// redactor unplugged the same failing skill prints it (law #41), with it plugged in nothing does.
func TestOptionsRedactIsWhatKeepsACredentialOut(t *testing.T) {
	skill := withLogin(`echo "retrying with Authorization: Bearer ` + secretValue + `" >&2; exit 7`)
	dir := fixture(t, skill)
	run := func(red *Redactor) string {
		res, err := Check(context.Background(), Options{Root: dir, Dir: dir, ServeWait: 60 * time.Second, ExampleWait: 30 * time.Second, Redact: red})
		must(t, err)
		return messages(res)
	}
	if out := run(&Redactor{unplugged: true}); !strings.Contains(out, secretValue) {
		t.Fatalf("with the redactor unplugged the credential is not in the report, so this test cannot tell the redaction from its absence:\n%s", out)
	}
	if out := run(&Redactor{}); strings.Contains(out, secretValue) {
		t.Fatalf("the credential is in the report with the redactor plugged in:\n%s", out)
	}
}

// A credential that straddles the cap on what is captured of a process's output is a prefix at the
// end of the capture: the captured text withholds the last bytes the longest credential could fill.
func TestACredentialStraddlingTheCaptureCapIsWithheld(t *testing.T) {
	var red Redactor
	red.Learn("curl -u agent:" + secretValue)
	c := &capped{max: 40}
	line := strings.Repeat("a", 30) + secretValue + "\n" // the cap falls inside the credential
	if n, err := c.Write([]byte(line)); n != len(line) || err != nil {
		t.Fatalf("Write returned %d, %v", n, err)
	}
	noPartOf(t, c.text(&red), secretValue)
}

// A key of the skill's own text that merely ends in `key` is not a credential: learning it would redact its
// value from every report and name a credential the skill does not send.
func TestLearnIgnoresANonCredentialKeyOfTheSkill(t *testing.T) {
	text := "sort_key: ordinary\n"
	var r Redactor
	r.Learn(text)
	if out := r.Apply("sorted by ordinary"); strings.Contains(out, "<secret") {
		t.Errorf("a non-credential value was learnt: %q", out)
	}
	if names := SecretNames(text); len(names) != 0 {
		t.Errorf("the skill is said to send credentials %v", names)
	}
}

// mintedValue is a credential no skill ever held: a mock mints it at run time.
const mintedValue = "mintedTOKEN-a1B2c3D4e5F6g7H8i9J0k1L2m3N4"

// A credential shape the skill never held, cut by the capture cap, is printed as its prefix unless the
// partial last line is dropped: its closing quote is gone and no shape recognises it.
func TestCaptureCapSweepDropsAnUnlearntShapeCutInsideTheValue(t *testing.T) {
	shapes := map[string]string{
		"json":   `{"access_token":"` + mintedValue + `"}`,
		"form":   `token=` + mintedValue + `&x=1`,
		"bearer": `Authorization: Bearer ` + mintedValue,
	}
	var red Redactor
	red.Learn("curl -u agent:" + secretValue)
	for name, shape := range shapes {
		start := strings.Index(shape, mintedValue)
		for kept := 1; kept < len(mintedValue); kept++ {
			c := &capped{max: len("pad\n") + start + kept}
			_, _ = c.Write([]byte("pad\n" + shape + "\n"))
			if !c.cut {
				t.Fatalf("%s/%d: the cap did not cut", name, kept)
			}
			noPartOf(t, red.Apply(c.text(&red)), mintedValue)
			if t.Failed() {
				t.Fatalf("%s: leaked with %d value bytes kept", name, kept)
			}
		}
	}
}

// End to end: a failing example writes a pad and then a token its own text never holds, so the stderr
// cap falls inside the token.
func TestMintedTokenAtStderrCapIsNotPrinted(t *testing.T) {
	cmd := ": curl -s -u agent:" + secretValue + "\n" +
		"printf '%065488d\\n' 0 >&2\n" +
		"printf '{\"%s\":\"%s\"}\\n' access_token " + mintedValue + " >&2\n" +
		"exit 7"
	res := check(t, withLogin(cmd))
	refusedWith(t, res, CodeExampleFailed, "login")
	noPartOf(t, messages(res), mintedValue)
}
