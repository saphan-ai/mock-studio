package skillcheck

import (
	"strconv"
	"strings"
	"testing"
)

// Properties of the skill check's redaction: no part of a credential reaches the output (each test keeps one
// reading of the redaction as an assertion). The sweeps place a credential at EVERY cut
// point of the capture cap, because examples found the edge cases one at a time.

// sweepValue is a credential no skill ever held. It has no four-byte run that an ordinary message holds.
const sweepValue = "Zq7Xv-Kp3Rm9Wd2Lt8Hn5Bc6Js4Fg1Yu0Ea"

// longLearnt is a learnt credential as long as the minted one, so the withhold at the cap is as long as the
// value that is withheld.
const longLearnt = "learntSECRET-b2C3d4E5f6G7h8I9j0K1l2M3n4O5"

// noRunOf fails when text holds any run of value that is four bytes or longer.
func noRunOf(t *testing.T, label, text, value string) {
	t.Helper()
	for i := 0; i+4 <= len(value); i++ {
		for j := i + 4; j <= len(value); j++ {
			if strings.Contains(text, value[i:j]) {
				t.Errorf("%s: the run %q of a credential is in the output:\n%s", label, value[i:j], text)
				return
			}
		}
	}
}

type sweepShape struct {
	name string
	line string // VALUE stands for the credential
	// known is true when a redaction shape matches the whole line, so the value must never print; a shape
	// no redaction knows can only be kept out when the cap falls inside it.
	known bool
}

func sweepShapes() []sweepShape {
	return []sweepShape{
		{"json", `{"access_token":"VALUE"}`, true},
		{"json-escaped", `{\"access_token\":\"VALUE\"}`, true},
		{"json-pretty", "{\n  \"access_token\": \"VALUE\"\n}", true},
		{"json-single-quoted", `{'refresh_token': 'VALUE'}`, true},
		{"userinfo", `postgres://agent:VALUE@127.0.0.1/db`, true},
		{"form", `token=VALUE&x=1`, true},
		{"form-secret", `client_secret=VALUE`, true},
		{"bearer", `Authorization: Bearer VALUE`, true},
		{"basic", `Authorization: Basic VALUE`, true},
		{"x-api-key", `X-Api-Key: VALUE`, true},
		{"x-auth-token", `X-Auth-Token: VALUE`, true},
		{"password-yaml", `password: VALUE`, true},
		{"password-quoted", `password = "VALUE"`, true},
		{"login-call", `s.login("agent", "VALUE")`, true},
		{"curl-user", `curl -u agent:VALUE http://x`, true},
		{"password-multiline", "password: \"VALUE\nVALUE\"", true},
		{"mapping-multiline", "{'client_secret': 'VALUE\nVALUE'}", true},
		{"login-multiline", "s.login(\"agent\", \"VALUE\nVALUE\")", true},
		{"password-triple-double", "password = \"\"\"\nVALUE\nVALUE\n\"\"\"", true},
		{"password-triple-single", "password = '''\nVALUE\nVALUE\n'''", true},
		{"password-triple-inline", "password = \"\"\"VALUE\nVALUE\"\"\"", true},
		{"raw-single", `password = r"VALUE"`, true},
		{"raw-triple", "password = r\"\"\"\nVALUE\n\"\"\"", true},
		{"bare-line", `session VALUE done`, false},
		{"unknown-key", `sid=VALUE`, false},
		{"unknown-json", `{"sessionid":"VALUE"}`, false},
	}
}

func sweepRedactors() map[string]*Redactor {
	short, long, none := &Redactor{}, &Redactor{}, &Redactor{}
	short.Learn("curl -u agent:" + secretValue)
	long.Learn("curl -u agent:" + longLearnt)
	return map[string]*Redactor{"none": none, "short": short, "long": long}
}

// sweepOnce captures data under a cap of max in writes of chunk bytes (0: one write) and returns what the
// check would print: the capture, then Apply, which is what tail does.
func sweepOnce(red *Redactor, data string, max, chunk int) (out string, cut bool) {
	c := &capped{max: max}
	if chunk <= 0 {
		chunk = len(data)
	}
	for i := 0; i < len(data); i += chunk {
		_, _ = c.Write([]byte(data[i:min(i+chunk, len(data))]))
	}
	return red.Apply(c.text(red)), c.cut
}

func sweep(t *testing.T, chunk int) {
	t.Helper()
	for rname, red := range sweepRedactors() {
		for _, sh := range sweepShapes() {
			line := strings.ReplaceAll(sh.line, "VALUE", sweepValue)
			data := "pad\n" + line + "\nafter the credential\n"
			vEnd := len("pad\n") + strings.Index(line, sweepValue) + len(sweepValue)
			for max := 1; max < len(data); max++ {
				out, cut := sweepOnce(red, data, max, chunk)
				if !cut {
					t.Fatalf("%s/%s/%d: the cap did not cut", rname, sh.name, max)
				}
				// a shape no redaction knows is only kept out when the value is not wholly captured
				if !sh.known && vEnd <= max {
					continue
				}
				noRunOf(t, rname+"/"+sh.name+"/cap "+strconv.Itoa(max), out, sweepValue)
				if t.Failed() {
					return
				}
			}
		}
	}
}

// Every cut point of every shape, with a learnt credential of none, short and long length. The value of a
// recognised shape is never printed, wherever the cap falls: in the key, in the quote, in the value, in the
// closing quote, after it. A shape no redaction knows is never printed when the cap falls inside it.
func TestNoCredentialShapeSurvivesTheCapAtAnyCutPoint(t *testing.T) { sweep(t, 0) }

// The same sweep with the writes arriving in small pieces, as a pipe delivers them.
func TestNoCredentialShapeSurvivesTheCapInChunkedWrites(t *testing.T) {
	for _, chunk := range []int{1, 3, 7, 64} {
		sweep(t, chunk)
		if t.Failed() {
			t.Fatalf("leaked with writes of %d bytes", chunk)
		}
	}
}

// failingExample is a login example that prints a pad, a credential its text never holds on a COMPLETE line
// and then a short trailer, to stream (">&2" or ""), so that the capture cap falls inside the trailer.
func failingExample(t *testing.T, stream string, limit int) string {
	t.Helper()
	line := `{"access_token":"` + sweepValue + `"}` + "\n"
	trailer := "trailer-line-x\n"
	pad := limit - len(line) - 5 - 1 // the cap falls five bytes into the trailer; one byte is the pad's newline
	return ": curl -s -u agent:" + secretValue + "\n" +
		"printf '%0" + strconv.Itoa(pad) + "d\\n' 0 " + stream + "\n" +
		"printf '{\"%s\":\"%s\"}\\n' access_token " + sweepValue + " " + stream + "\n" +
		"printf '" + strings.TrimSuffix(trailer, "\n") + "\\n' " + stream + "\n" +
		"exit 7"
}

// End to end through the real Check, stderr cap of 64 KiB: the credential's line is complete and lies before
// the cap, a later line is cut. The withhold of the longest learnt value must not cut the closing quote off
// the complete line.
func TestMintedTokenOnTheLastCompleteLineIsWithheldAtTheCap(t *testing.T) {
	res := check(t, withLogin(failingExample(t, ">&2", 1<<16)))
	refusedWith(t, res, CodeExampleFailed, "login")
	noRunOf(t, "stderr", messages(res), sweepValue)
}

// The same on the stdout cap of 1 MiB.
func TestMintedTokenOnTheLastCompleteLineIsWithheldAtTheStdoutCap(t *testing.T) {
	res := check(t, withLogin(failingExample(t, "", 1<<20)))
	refusedWith(t, res, CodeExampleFailed, "login")
	noRunOf(t, "stdout", messages(res), sweepValue)
}

// A credential the skill sends in a header whose name ends in key, token or secret is learnt: a server that
// echoes it without its header shape does not get it printed, and the check names it.
func TestACredentialHeaderTheSkillSendsIsLearnt(t *testing.T) {
	const v = "k3yvalue-90210"
	for _, c := range []struct{ name, text string }{
		{"X-Api-Key", "curl -s -H 'X-Api-Key: " + v + "' http://127.0.0.1:18080/x"},
		{"X-Auth-Token", "curl -s -H 'X-Auth-Token: " + v + "' http://127.0.0.1:18080/x"},
		{"Client-Secret", "curl -s -H 'Client-Secret: " + v + "' http://127.0.0.1:18080/x"},
		{"double-quoted", `curl -s -H "X-Api-Key: ` + v + `" http://127.0.0.1:18080/x`},
		{"header-flag", "curl -s --header 'X-Api-Key: " + v + "' http://127.0.0.1:18080/x"},
		{"header-equals", "curl -s --header='X-Api-Key: " + v + "' http://127.0.0.1:18080/x"},
		{"no-space", "curl -s -H'X-Api-Key: " + v + "' http://127.0.0.1:18080/x"},
		{"unquoted", "curl -s -H X-Api-Key:" + v + " http://127.0.0.1:18080/x"},
		{"python-mapping", "requests.get(url, headers={'X-Service-Key': '" + v + "'})"},
		{"python-double", `requests.get(url, headers={"Client-Secret": "` + v + `"})`},
		{"mapping-colon", "headers: {\"X-Auth-Token\": \"" + v + "\"}"},
		{"X-Primary-Api-Key", "curl -s -H 'X-Primary-Api-Key: " + v + "' http://127.0.0.1:18080/x"},
		{"X-Partition-Access-Key", "curl -s -H 'X-Partition-Access-Key: " + v + "' http://127.0.0.1:18080/x"},
		{"X-Routing-Secret-Key", "curl -s -H 'X-Routing-Secret-Key: " + v + "' http://127.0.0.1:18080/x"},
		{"whole-line", "GET /x HTTP/1.1\nX-Api-Key: " + v + "\n\n"},
		{"yaml-mapping", "headers:\n  Client-Secret: " + v + "\n"},
	} {
		var r Redactor
		r.Learn(c.text)
		out := r.Apply("401 unknown credential " + v)
		if strings.Contains(out, v) {
			t.Errorf("%s: a header credential the skill sends was printed: %q", c.name, out)
		}
		if len(SecretNames(c.text)) == 0 {
			t.Errorf("%s: the skill sends a credential and the check does not name it", c.name)
		}
	}
}

// A header whose name ends in key but names no credential is not learnt, in any request-header context: its
// value stays in the reports and the check does not say the skill sends a credential.
func TestANonCredentialHeaderEndingInKeyIsNotLearnt(t *testing.T) {
	const v = "order-0001"
	for _, text := range []string{
		"curl -s -H 'Idempotency-Key: " + v + "' http://127.0.0.1:18080/x",
		"curl -s --header \"X-Cache-Key: " + v + "\" http://127.0.0.1:18080/x",
		"requests.get(url, headers={'X-Shard-Key': '" + v + "'})",
		"POST /x HTTP/1.1\nIdempotency-Key: " + v + "\n\n",
	} {
		if names := SecretNames(text); len(names) != 0 {
			t.Errorf("%q: the skill is said to send credentials %v", text, names)
		}
		var r Redactor
		r.Learn(text)
		if out := r.Apply("replayed " + v); !strings.Contains(out, v) {
			t.Errorf("%q: a value that is no credential was redacted: %q", text, out)
		}
	}
}

// A key of the skill's own text that merely ends in key, token or secret is no header: outside a request
// header context it is not learnt, whatever its value.
func TestANonHeaderContextIsNotLearnt(t *testing.T) {
	for _, text := range []string{
		"sort_key: ordinary\n",
		"see the monkey: banana in the text",
		"order by sort_key: ordinary and page_token: nextpage",
		"the Cache-Key: ordinary is a prose line",
		"print('primary_key: ordinary')",
		"curl -s http://127.0.0.1:18080/x?sort_key=ordinary",
	} {
		if names := SecretNames(text); len(names) != 0 {
			t.Errorf("%q: the skill is said to send credentials %v", text, names)
		}
	}
}
