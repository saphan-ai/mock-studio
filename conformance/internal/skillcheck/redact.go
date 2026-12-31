package skillcheck

import (
	"bytes"
	"io"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// A worked example may send a credential (a bearer token, a password). The check names such a
// credential by its name and never prints its value: not in a verdict line, not in a mismatch, not in
// the tail of the mock's log. Two layers hold that:
//
//  1. the check never prints the text of an example command, only its name and line;
//  2. every byte the check writes goes through a Redactor that replaces each credential value it has
//     found in the skill (and the standing shapes of a credential in a line) by <secret NAME>.

// secretKey names the keys whose value is a credential.
const secretKey = `(?:password|passwd|passphrase|secret(?:_access_key|_key)?|client_secret|token|access_token|refresh_token|api[_-]?key|credential|authorization)`

// strPrefix is the prefix a string literal may carry before its opening quote (r"x", b'x', rb"""x""", f"x"):
// without it a value written so is no known shape and prints whenever its line is captured.
const strPrefix = `[rRbBuUfF]{0,2}`

var (
	// "password": "x"   password = "x"   \"password\":\"x\"   password: x
	quotedPair = regexp.MustCompile(`(?i)\\?["']?(` + secretKey + `)\\?["']?\s*[:=]\s*\\?` + strPrefix + `["']([^"'\\\s][^"'\\]*)\\?["']`)
	// password=x in a query or form (stops at & ' " whitespace)
	// (no \b before the name: `_` is a word character, and GITHUB_TOKEN=x must match as token=x does)
	formPair = regexp.MustCompile(`(?i)(` + secretKey + `)=([^&'"\s\\]+)`)
	// X-Api-Key: x   X-Auth-Token: x   Client-Secret: x   any unquoted `<name>: <value>` whose name ends in
	// key, token, secret, password or passwd (Authorization has its own shape)
	namedHeader = regexp.MustCompile(`(?i)([a-z0-9_-]*(?:key|token|secret|password|passwd)s?):[ \t]*([^\s'"\\]+)`)
	// A header the skill sends is learnt only where the text says it is a request header (a flag, a headers
	// mapping, a whole `Name: value` line), never from any `<x>key: v` in the text.
	headerName = `[a-z0-9_-]*(?:key|token|secret|password|passwd)s?`
	// curl -H 'X-Api-Key: x'   --header "Client-Secret: x"   -H X-Auth-Token:x
	flagHeaderQuoted = regexp.MustCompile(`(?:\s-H|\s--header)(?:[ \t]+|=)?(?:'(?i:(` + headerName + `)):[ \t]*([^'\\]+)'|"(?i:(` + headerName + `)):[ \t]*([^"\\]+)")`)
	flagHeaderBare   = regexp.MustCompile(`(?:\s-H|\s--header)(?:[ \t]+|=)(?i:(` + headerName + `)):[ \t]*([^\s'"\\]+)`)
	// headers={"X-Api-Key": "x"}   headers: {'Client-Secret': 'x'}
	headersMapping = regexp.MustCompile(`(?i)\bheaders\s*[=:]\s*\{([^}]*)\}`)
	mappingPair    = regexp.MustCompile(`(?i)["'](` + headerName + `)["']\s*:\s*["']([^"']+)["']`)
	// a whole line `X-Api-Key: x` (a hyphenated name, so a key of the skill's own like sort_key is not one)
	wholeLineHeader = regexp.MustCompile(`(?mi)^[ \t]*([a-z0-9]+(?:-[a-z0-9]+)*-(?:key|token|secret|password|passwd)s?):[ \t]*([^\s'"\\]+)[ \t]*$`)
	// Authorization: Bearer x   Authorization: Basic x   Authorization: x
	authHeader = regexp.MustCompile(`(?i)\bauthorization:\s*(?:(?:bearer|basic|token)\s+)?([^\s'"\\]+)`)
	// Bearer x
	bearer = regexp.MustCompile(`(?i)\bbearer\s+([A-Za-z0-9._~+/=-]{6,})`)
	// curl -u user:pass   --user user:pass
	userPass = regexp.MustCompile(`(?:\s-u|\s--user)\s+['"]?([^:'"\s]+):([^'"\s]+)`)
	// https://user:pass@host
	urlUserinfo = regexp.MustCompile(`://[^/\s:@]+:([^/\s@]+)@`)
	// smtp.login("user", "pass")  .login('user','pass')
	// the opening of the two shapes above that quote a value, without the value or the closing quote
	// (a triple quote opens a value that runs over lines and only the same triple closes it)
	openQuotedPair = regexp.MustCompile(`(?i)\\?["']?` + secretKey + `\\?["']?\s*[:=]\s*\\?` + strPrefix + `("""|'''|["'])`)
	// password = """x\ny"""   password = '''x\ny'''  (the lines of the value are learnt one by one)
	tripleDoublePair = regexp.MustCompile(`(?is)\\?["']?(` + secretKey + `)\\?["']?\s*[:=]\s*` + strPrefix + `"""(.*?)"""`)
	tripleSinglePair = regexp.MustCompile(`(?is)\\?["']?(` + secretKey + `)\\?["']?\s*[:=]\s*` + strPrefix + `'''(.*?)'''`)
	openLoginCall    = regexp.MustCompile(`\.login\(\s*["'][^"']*["']\s*,\s*(["'])`)
	loginCall        = regexp.MustCompile(`\.login\(\s*["'][^"']*["']\s*,\s*["']([^"']+)["']`)
)

// keyWords name a well-known key that opens nothing.
var keyWords = []string{"idempotency", "cache", "shard", "partition", "sort", "primary", "foreign", "routing", "dedup", "correlation"}

// credentialHeader says whether a header name that matched headerName is a credential. A name ending in
// token, secret or password is; one ending in key is too unless the word directly before `key` (or the
// whole name) is a well-known key that opens nothing (see keyWords): `Idempotency-Key`, `X-Cache-Key`. A
// word further back does not count, so `X-Primary-Api-Key` is learnt. Learning a non-credential would redact
// its value from every report and name a credential nothing sends. The list is short on purpose: a name it
// does not hold is learnt, which costs a redaction and leaks nothing.
func credentialHeader(name string) bool {
	n := strings.TrimSuffix(strings.ToLower(name), "s")
	if !strings.HasSuffix(n, "key") {
		return true
	}
	segs := strings.FieldsFunc(n, func(r rune) bool { return r == '-' || r == '_' })
	last := segs[len(segs)-1]
	word := strings.TrimSuffix(last, "key")
	if word == "" && len(segs) > 1 {
		word = segs[len(segs)-2]
	}
	for _, w := range keyWords {
		if word == w {
			return false
		}
	}
	return true
}

// openQuotedShape returns the index at which the first line starts that opens a quoted credential shape
// (`password: "`, `{'client_secret': '`, `.login("u", "`) whose quote is not closed in s, or len(s) when
// none is. A value that spans a newline and is cut at the cap has no closing quote, so no redaction
// recognises it: the text from that line on is not printed.
func openQuotedShape(s string) int {
	for _, re := range []*regexp.Regexp{openQuotedPair, openLoginCall} {
		for _, m := range re.FindAllStringSubmatchIndex(s, -1) {
			quote := s[m[len(m)-2]:m[len(m)-1]]
			if !strings.Contains(s[m[1]:], quote) {
				return strings.LastIndexByte(s[:m[0]], '\n') + 1
			}
		}
	}
	return len(s)
}

// Secret is a credential value found in a skill, with the name it is reported by.
type Secret struct {
	Name  string
	Value string
}

// FindSecrets returns the credential values in the text of a skill. The result is deterministic. The loose
// `<name>key: value` shape is learnt only in a request-header context (see headerName): anywhere else in a
// skill it names keys that are not credentials (`sort_key: name`), and learning one would redact its value
// from every report and name a credential the skill does not send. Apply redacts the loose shape anywhere
// in what a process prints.
func FindSecrets(text string) []Secret { return findSecrets(text, false) }

func findSecrets(text string, loose bool) []Secret {
	var found []Secret
	add := func(name, value string) {
		value = strings.TrimSpace(value)
		if len(value) >= 3 {
			found = append(found, Secret{Name: strings.ToLower(name), Value: value})
		}
	}
	addHeader := func(name, value string) {
		if credentialHeader(name) {
			add(name, value)
		}
	}
	for _, m := range quotedPair.FindAllStringSubmatch(text, -1) {
		add(m[1], m[2])
	}
	for _, re := range []*regexp.Regexp{tripleDoublePair, tripleSinglePair} {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			for _, l := range strings.Split(m[2], "\n") {
				add(m[1], l)
			}
		}
	}
	for _, m := range formPair.FindAllStringSubmatch(text, -1) {
		add(m[1], m[2])
	}
	if loose {
		for _, m := range namedHeader.FindAllStringSubmatch(text, -1) {
			add(m[1], m[2])
		}
	}
	for _, m := range flagHeaderQuoted.FindAllStringSubmatch(text, -1) {
		addHeader(m[1]+m[3], m[2]+m[4])
	}
	for _, m := range flagHeaderBare.FindAllStringSubmatch(text, -1) {
		addHeader(m[1], m[2])
	}
	for _, m := range headersMapping.FindAllStringSubmatch(text, -1) {
		for _, p := range mappingPair.FindAllStringSubmatch(m[1], -1) {
			addHeader(p[1], p[2])
		}
	}
	for _, m := range wholeLineHeader.FindAllStringSubmatch(text, -1) {
		addHeader(m[1], m[2])
	}
	for _, m := range authHeader.FindAllStringSubmatch(text, -1) {
		add("authorization", m[1])
	}
	for _, m := range bearer.FindAllStringSubmatch(text, -1) {
		add("bearer token", m[1])
	}
	for _, m := range userPass.FindAllStringSubmatch(text, -1) {
		add("password", m[2])
	}
	for _, m := range urlUserinfo.FindAllStringSubmatch(text, -1) {
		add("password", m[1])
	}
	for _, m := range loginCall.FindAllStringSubmatch(text, -1) {
		add("password", m[1])
	}
	sort.SliceStable(found, func(i, j int) bool {
		if found[i].Name != found[j].Name {
			return found[i].Name < found[j].Name
		}
		return found[i].Value < found[j].Value
	})
	return found
}

// SecretNames returns the distinct names of the credentials in text, sorted: what the check may say.
func SecretNames(text string) []string {
	seen := map[string]bool{}
	var names []string
	for _, s := range FindSecrets(text) {
		if !seen[s.Name] {
			seen[s.Name] = true
			names = append(names, s.Name)
		}
	}
	return names
}

// Redactor replaces credential values by <secret NAME>. Safe for concurrent use.
type Redactor struct {
	mu      sync.Mutex
	secrets []Secret // longest value first, so a value that contains another is replaced whole
	// unplugged makes Apply return its input. It exists so a test can show that the redaction, and not
	// the absence of a credential, is what keeps a value out of the output (law #41).
	unplugged bool
}

// maxLen is the length of the longest credential value learnt, 0 when none.
func (r *Redactor) maxLen() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.secrets) == 0 {
		return 0
	}
	return len(r.secrets[0].Value) // longest first
}

// Learn adds the credentials found in text.
func (r *Redactor) Learn(text string) {
	found := FindSecrets(text)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.secrets = append(r.secrets, found...)
	sort.SliceStable(r.secrets, func(i, j int) bool { return len(r.secrets[i].Value) > len(r.secrets[j].Value) })
}

// Apply returns s with every known credential value, and every credential-shaped pair, replaced.
func (r *Redactor) Apply(s string) string {
	if r.unplugged {
		return s
	}
	r.mu.Lock()
	secrets := append([]Secret(nil), r.secrets...)
	r.mu.Unlock()
	for _, sec := range secrets {
		s = strings.ReplaceAll(s, sec.Value, "<secret "+sec.Name+">")
		// the same value as it is written inside a JSON string in a shell line
		if esc := strings.ReplaceAll(sec.Value, `"`, `\"`); esc != sec.Value {
			s = strings.ReplaceAll(s, esc, "<secret "+sec.Name+">")
		}
	}
	for _, f := range findSecrets(s, true) { // shapes not learnt: a server's reply echoing a credential
		s = strings.ReplaceAll(s, f.Value, "<secret "+f.Name+">")
	}
	return s
}

// Writer returns a writer that passes every complete line through Apply. Close flushes a last
// unterminated line.
func (r *Redactor) Writer(w io.Writer) io.WriteCloser {
	return &redactWriter{r: r, w: w}
}

type redactWriter struct {
	r   *Redactor
	w   io.Writer
	buf bytes.Buffer
}

func (rw *redactWriter) Write(p []byte) (int, error) {
	rw.buf.Write(p)
	for {
		line, err := rw.buf.ReadString('\n')
		if err != nil { // no newline yet: keep the partial line
			rw.buf.Reset()
			rw.buf.WriteString(line)
			return len(p), nil
		}
		if _, werr := io.WriteString(rw.w, rw.r.Apply(line)); werr != nil {
			return 0, werr
		}
	}
}

func (rw *redactWriter) Close() error {
	if rest := rw.buf.String(); rest != "" {
		rw.buf.Reset()
		_, err := io.WriteString(rw.w, rw.r.Apply(rest))
		return err
	}
	return nil
}
