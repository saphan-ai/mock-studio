// Package skillgen writes the SKILL.md of a mock that is built from an OpenAPI document.
//
// The generated part comes from two inputs and nothing else: the document, read through the same
// loader the mock uses, and the manifest the mock serves. The hand-written parts (flows, pitfalls)
// stay between markers the generator copies and never edits. The same inputs give the same bytes.
//
// On every generation the generator stamps, in the front matter under the saphan.* metadata, a
// digest of the generated text outside the hand sections. On regenerate it recomputes that digest
// over the existing file: equal means nothing outside the hand sections was written by a person and
// any document change regenerates freely; different (or a missing digest, a file from before this
// change) means a person edited generated text and the regenerate is refused by name, before
// anything is written. The marker/comment line classifiers were removed — the digest guard settles
// "did a person write this?" from what the generator wrote, not from the shape of a line.
package skillgen

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/saphan-ai/mock-studio/mocks/openapi/internal/engine"
	"github.com/saphan-ai/mock-studio/mocks/openapi/internal/oas"
)

// Input is everything a skill is generated from.
type Input struct {
	Doc          *oas.Document
	ManifestJSON []byte // the manifest file the mock serves
	SpecRel      string // the document's path relative to the module root, with forward slashes
	ModuleRel    string // the module root relative to the repository root, with forward slashes
	Existing     []byte // the SKILL.md now on disk, or nil: its hand-written parts are kept
}

// The values the generated commands use; the check rewrites each port to a free one when it runs them.
const (
	runID        = "demo-run"
	listenerPort = 18080
	maxOutput    = 700 // the longest answer shown as an output block
)

type manifest struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Contract string `json:"contract"`
	Control  struct {
		URL string `json:"url"`
	} `json:"control"`
	SafeFields []string `json:"safe_fields"`
	Settings   []struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Type        string   `json:"type"`
		Default     any      `json:"default"`
		Minimum     *float64 `json:"minimum"`
		Maximum     *float64 `json:"maximum"`
	} `json:"settings"`
}

type gen struct {
	in    Input
	doc   *oas.Document
	m     manifest
	names map[string]string // operationId -> setting name
	b     strings.Builder
	calls map[string]*call  // operationId -> the call an example makes, when one can be derived
	why   map[string]string // operationId -> why no call can be derived
}

// call is one curl request an example makes.
type call struct {
	Method  string
	URL     string // path and query, after the listener address
	Headers []string
	Body    string
}

// Generate returns the bytes of the skill: render from the inputs, then refuse when the existing
// file holds person-written generated text, then stamp the digest.
func Generate(in Input) ([]byte, error) {
	text, err := generatedText(in)
	if err != nil {
		return nil, err
	}
	if err := guardDigest(in.Existing, text); err != nil {
		return nil, err
	}
	digest := digestOf(text)
	final, err := stampDigest(text, digest)
	if err != nil {
		return nil, err
	}
	return final, nil
}

// generatedText renders the skill from the inputs: the document and the manifest, the hand-written
// parts kept from an existing file, and a placeholder digest field. It classifies no line. Generate
// guards the result before stamping it; DigestStamp compares generated lines instead.
func generatedText(in Input) ([]byte, error) {
	g := &gen{in: in, doc: in.Doc, calls: map[string]*call{}, why: map[string]string{}}
	if err := json.Unmarshal(in.ManifestJSON, &g.m); err != nil {
		return nil, fmt.Errorf("the manifest is not JSON: %w", err)
	}
	if err := g.crossCheck(); err != nil {
		return nil, err
	}
	hand, err := extractHand(in.Existing)
	if err != nil {
		return nil, err
	}
	return []byte(g.write(hand)), nil
}

// crossCheck refuses a manifest that is not the one the document and the manifest's own name, control URL
// and safe fields produce: a skill built on a stale manifest would name settings the mock no longer has.
func (g *gen) crossCheck() error {
	want, names, _, err := engine.BuildManifest(g.doc, engine.Config{Name: g.m.Name, ControlURL: g.m.Control.URL, SafeFields: g.m.SafeFields})
	if err != nil {
		return fmt.Errorf("the manifest's name, control URL or safe fields are refused: %w", err)
	}
	var have, expect any
	if err := json.Unmarshal(g.in.ManifestJSON, &have); err != nil {
		return err
	}
	if err := json.Unmarshal(want.JSON(), &expect); err != nil {
		return err
	}
	if !reflect.DeepEqual(have, expect) {
		return errors.New("the manifest is not the one this document produces (the document or the engine changed since the manifest was written); regenerate it with `openapi-mock manifest`, then generate the skill again")
	}
	g.names = names
	return nil
}

// p writes formatted text. Every string argument is document text, so a marker mention in it is neutralised:
// the one way a marker reaches the output is handSection.
func (g *gen) p(format string, a ...any) {
	args := make([]any, len(a))
	for i, v := range a {
		if s, ok := v.(string); ok {
			v = neutral(s)
		}
		args[i] = v
	}
	fmt.Fprintf(&g.b, format, args...)
}

// raw writes text as it is: it is executed or compared, so it must not be rewritten.
func (g *gen) raw(s string) { g.b.WriteString(s) }

func (g *gen) controlAddr() string {
	return strings.TrimPrefix(strings.TrimPrefix(g.m.Control.URL, "http://"), "https://")
}

func (g *gen) listener() string { return "http://127.0.0.1:" + strconv.Itoa(listenerPort) }

// write renders the skill into the builder and returns the text, with a placeholder digest field in
// the front matter; Generate stamps the real digest over the generated text before returning.
func (g *gen) write(hand map[string]string) string {
	g.frontMatter()
	g.p("\n# %s (mock)\n\n", g.doc.Title)
	g.p("A mock of the %s API, version %s, served from its OpenAPI document by `openapi-mock`: it validates every request\n", g.doc.Title, g.doc.Version)
	g.p("against the document, answers from the document's examples or schemas, records every call as an event and takes\n")
	g.p("scenario settings that force failures. It is not the real system. This file is generated from the document and the\n")
	g.p("manifest (`%s`); the Flows and Pitfalls sections are written by hand and kept.\n", g.in.SpecRel)
	g.collectCalls()
	g.serve()
	g.operations()
	g.handSection("flows", hand)
	g.errors()
	g.pagination()
	g.rateLimits()
	g.settings()
	g.check()
	g.handSection("pitfalls", hand)
	return g.b.String()
}

func (g *gen) handSection(name string, hand map[string]string) {
	inner, ok := hand[name]
	if !ok {
		inner = defaultHand(name)
	}
	fmt.Fprintf(&g.b, "\n<!-- hand:begin %s -->\n%s<!-- hand:end %s -->\n", name, inner, name)
}

func (g *gen) frontMatter() {
	var ids []string
	for _, op := range g.doc.Ops {
		ids = append(ids, op.ID)
	}
	list := strings.Join(ids, ", ")
	if len(ids) > 8 {
		list = strings.Join(ids[:8], ", ") + fmt.Sprintf(" and %d more", len(ids)-8)
	}
	desc := fmt.Sprintf("Use when code under test calls the %s API (operations: %s) and you need a stand-in that answers from the API's own OpenAPI document, "+
		"fails on demand (a forced status, a delay, a failure rate) and records what it was sent. A mock, not the real system.", g.doc.Title, list)
	if len(desc) > 1024 {
		desc = desc[:1021] + "..."
	}
	g.p("---\nname: %s\ndescription: %s\nlicense: Apache-2.0\nmetadata:\n", g.m.Name, jsonString(desc))
	g.p("  saphan.origin: mock-studio/mocks/openapi\n  saphan.contract: %s\n  saphan.mock: %s\n  saphan.generated-from: %s\n  saphan.generated-digest: sha256:\n---\n", g.m.Contract, g.m.Name, g.in.SpecRel)
}

func jsonString(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s) // a string always encodes
	return strings.TrimRight(buf.String(), "\n")
}

func (g *gen) serve() {
	g.p("\n## Serve it\n\nFrom the repository root. The first command stays in the foreground; the second opens a run whose API is then on\n`%s`:\n\n", g.listener())
	g.p("<!-- example serve -->\n```\ngo -C %s run ./cmd/openapi-mock serve --spec %s --name %s --control %s\n```\n\n", g.in.ModuleRel, g.in.SpecRel, g.m.Name, g.controlAddr())
	g.p("<!-- example open-a-run ports=%d -->\n```\ncurl -s -X POST %s/_mock/v1/scopes -H 'Content-Type: application/json' -d '{\"run_id\":\"%s\",\"listener\":{\"protocol\":\"http\",\"host\":\"127.0.0.1\",\"port\":%d}}'\n```\n\n",
		listenerPort, g.m.Control.URL, runID, listenerPort)
	g.p("```output\n{\"listener\":{\"protocol\":\"http\",\"host\":\"127.0.0.1\",\"port\":%d},\"run_id\":\"%s\"}\n```\n\n", listenerPort, runID)
	g.p("Close it with `DELETE %s/_mock/v1/scopes/%s`.", g.m.Control.URL, runID)
	if g.doc.BasePath != "" {
		g.p(" The document's first server has the base path `%s`; every path below is served under it.", g.doc.BasePath)
	}
	g.p("\n")
}

// rawOperation is the operation as the document wrote it.
func (g *gen) rawOperation(op *oas.Operation) map[string]any {
	root, _ := g.doc.Root().(map[string]any)
	paths, _ := root["paths"].(map[string]any)
	item, _ := g.doc.Deref(paths[strings.TrimPrefix(op.Template, g.doc.BasePath)]).(map[string]any)
	raw, _ := item[strings.ToLower(op.Method)].(map[string]any)
	return raw
}

func firstSentence(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if i := strings.Index(s, ". "); i >= 0 {
		return s[:i+1]
	}
	return s
}

func (g *gen) summary(op *oas.Operation) string {
	raw := g.rawOperation(op)
	if s, ok := raw["summary"].(string); ok && strings.TrimSpace(s) != "" {
		return strings.Join(strings.Fields(s), " ")
	}
	if s, ok := raw["description"].(string); ok {
		return firstSentence(s)
	}
	return ""
}

func (g *gen) operations() {
	g.p("\n## Operations\n\n| operation | method and path | what it does | answers |\n|---|---|---|---|\n")
	for _, op := range g.doc.Ops {
		ans := op.SuccessAnswer()
		g.p("| `%s` | `%s %s` | %s | %d |\n", op.ID, op.Method, op.Template, cell(g.summary(op)), ans.Status)
	}
	for _, op := range g.doc.Ops {
		g.operation(op)
	}
}

func cell(s string) string { return strings.ReplaceAll(s, "|", "\\|") }

func (g *gen) operation(op *oas.Operation) {
	g.p("\n### `%s`\n\n`%s %s`", op.ID, op.Method, op.Template)
	if s := g.summary(op); s != "" {
		g.p(" — %s", s)
	}
	g.p("\n")
	if len(op.Params) > 0 {
		g.p("\n| parameter | in | required | rules |\n|---|---|---|---|\n")
		for _, p := range op.Params {
			req := "no"
			if p.Required {
				req = "yes"
			}
			rules := "any value"
			if p.Node != nil {
				rules = describe(g.doc, p.Node)
			}
			g.p("| `%s` | %s | %s | %s |\n", p.Name, p.In, req, cell(rules))
		}
	}
	if op.Body != nil {
		req := "optional"
		if op.Body.Required {
			req = "required"
		}
		var types []string
		for _, m := range op.Body.Media {
			types = append(types, "`"+m.Type+"`")
		}
		g.p("\nRequest body (%s): %s.", req, strings.Join(types, ", "))
		if m := jsonMedia(op.Body.Media); m != nil {
			props, extra := properties(g.doc, m.Node)
			if len(props) > 0 {
				g.p(" A request that breaks a rule below is refused `400` `request-invalid`, naming the field.\n\n| field | required | rules |\n|---|---|---|\n")
				for _, pr := range props {
					r := "no"
					if pr.Required {
						r = "yes"
					}
					g.p("| `%s` | %s | %s |\n", pr.Name, r, cell(pr.Text))
				}
				if !extra {
					g.p("\nFields not listed are refused (`additionalProperties: false`).\n")
				}
			} else {
				g.p("\n")
			}
		} else {
			g.p(" Only its presence and `Content-Type` are checked.\n")
		}
	}
	ans := op.SuccessAnswer()
	switch {
	case ans.ContentType == "":
		g.p("\nAnswers `%d` with no body.\n", ans.Status)
	default:
		src := "generated from its schema (the same bytes every time)"
		for _, r := range op.Responses {
			if r.Code == ans.Status {
				for _, m := range r.Media {
					if m.Type == ans.ContentType && m.HasExample {
						src = "from the document's example"
					}
				}
			}
		}
		g.p("\nAnswers `%d` `%s`, %s.\n", ans.Status, ans.ContentType, src)
	}
	g.p("`%s` forces another status for this operation only.\n", g.names[op.ID])
	g.errorsOf(op)
	g.example(op)
}

func jsonMedia(list []*oas.Media) *oas.Media {
	for _, m := range list {
		if strings.Contains(m.Type, "json") {
			return m
		}
	}
	return nil
}

// declared lists the statuses an operation declares beyond 2xx, with the document's words.
type declared struct {
	Status      string
	Description string
	Headers     []string
}

func (g *gen) declaredResponses(op *oas.Operation) []declared {
	raw := g.rawOperation(op)
	resp, _ := raw["responses"].(map[string]any)
	var statuses []string
	for s := range resp {
		statuses = append(statuses, s)
	}
	sort.Slice(statuses, func(i, j int) bool {
		if (statuses[i] == "default") != (statuses[j] == "default") {
			return statuses[j] == "default"
		}
		return statuses[i] < statuses[j]
	})
	var out []declared
	for _, s := range statuses {
		node, _ := g.doc.Deref(resp[s]).(map[string]any)
		d := declared{Status: s}
		d.Description, _ = node["description"].(string)
		d.Description = strings.Join(strings.Fields(d.Description), " ")
		hs, _ := node["headers"].(map[string]any)
		for h := range hs {
			d.Headers = append(d.Headers, h)
		}
		sort.Strings(d.Headers)
		out = append(out, d)
	}
	return out
}

func isSuccess(status string) bool { return strings.HasPrefix(status, "2") }

func (g *gen) errorsOf(op *oas.Operation) {
	var errs []declared
	for _, d := range g.declaredResponses(op) {
		if !isSuccess(d.Status) {
			errs = append(errs, d)
		}
	}
	if len(errs) == 0 {
		g.p("The document declares no error response for it; the errors every operation can give are under \"Errors and what to do\".\n")
		return
	}
	g.p("\nErrors the document declares for it:\n\n| status | the document says | what to do |\n|---|---|---|\n")
	for _, d := range errs {
		g.p("| `%s` | %s | %s |\n", d.Status, cell(orDash(d.Description)), cell(advice(d.Status)))
	}
}

func orDash(s string) string {
	if s == "" {
		return "(no description)"
	}
	return s
}

// advice is what a client does about a status, by its class.
func advice(status string) string {
	code, err := strconv.Atoi(status)
	if err != nil {
		if strings.EqualFold(status, "default") {
			return "treat any status the document does not list as a failure of unknown kind; do not retry blindly"
		}
		code = int(status[0]-'0') * 100
	}
	switch {
	case code == 400 || code == 422:
		return "the request is invalid: change what the answer names and send it again; the same request gets the same answer"
	case code == 401:
		return "the credential is missing or wrong: refresh it and retry once; the mock enforces no security scheme, so you see this only by forcing it"
	case code == 403:
		return "the caller may not do this: do not retry; change the caller or the grant"
	case code == 404:
		return "the thing asked for does not exist: do not retry; check the identifier"
	case code == 409:
		return "the request conflicts with the current state: read the current state again, then decide; do not retry unchanged"
	case code == 429:
		return "rate limited: wait for the `Retry-After` seconds when the answer carries it, else back off 1 s, 2 s, 4 s with jitter, then retry"
	case code >= 500:
		return "the server failed: retry with exponential backoff (1 s, 2 s, 4 s with jitter) and give up after a few tries"
	case code >= 400:
		return "the request was refused: read the answer's body before deciding whether to retry"
	}
	return "see the document"
}

// collectCalls derives, for every operation, the curl request an example makes.
func (g *gen) collectCalls() {
	for _, op := range g.doc.Ops {
		c, why := g.deriveCall(op)
		if c != nil {
			g.calls[op.ID] = c
		} else {
			g.why[op.ID] = why
		}
	}
}

// deriveCall builds a request from the values the engine itself generates for each parameter and for the body.
func (g *gen) deriveCall(op *oas.Operation) (*call, string) {
	path := strings.ReplaceAll(strings.ReplaceAll(op.Template, "%", "%25"), " ", "%20")
	var query []string
	c := &call{Method: op.Method}
	for _, p := range op.Params {
		if !p.Required {
			continue
		}
		if p.Node != nil && hasPattern(g.doc, p.Node, 0) {
			return nil, "the parameter " + p.Name + " has a pattern, and the mock never generates a value from a pattern"
		}
		var v any = "x"
		if p.Node != nil {
			v = g.doc.Generate(p.Node)
		}
		text, ok := scalar(v)
		if !ok {
			return nil, "the parameter " + p.Name + " is not a scalar"
		}
		switch p.In {
		case "path":
			path = strings.ReplaceAll(path, "{"+p.Name+"}", url.PathEscape(text))
		case "query":
			query = append(query, url.QueryEscape(p.Name)+"="+url.QueryEscape(text))
		case "header":
			if strings.ContainsAny(text, "\r\n") {
				return nil, "the parameter " + p.Name + " has a generated value that holds a line break, which is not a valid header"
			}
			c.Headers = append(c.Headers, p.Name+": "+text)
		default:
			return nil, "the parameter " + p.Name + " is a cookie"
		}
	}
	c.URL = path
	if len(query) > 0 {
		c.URL += "?" + strings.Join(query, "&")
	}
	if op.Body != nil && op.Body.Required {
		m := jsonMedia(op.Body.Media)
		if m == nil {
			return nil, "the request body is not JSON"
		}
		if hasPattern(g.doc, m.Node, 0) {
			return nil, "the request body has a pattern, and the mock never generates a value from a pattern"
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(g.doc.Generate(m.Node)); err != nil {
			return nil, "the request body cannot be generated"
		}
		c.Body = strings.TrimRight(buf.String(), "\n")
		if strings.Contains(c.Body, "'") {
			return nil, "the generated request body holds a quote"
		}
		c.Headers = append(c.Headers, "Content-Type: "+m.Type)
	}
	return c, ""
}

func scalar(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case float64:
		return fmtNum(x), true
	case bool:
		return strconv.FormatBool(x), true
	}
	return "", false
}

// curl renders a call as one command line. flags go right after curl.
func (g *gen) curl(c *call, flags string) string {
	var b strings.Builder
	b.WriteString("curl " + flags)
	if c.Method != "GET" {
		b.WriteString(" -X " + c.Method)
	}
	for _, h := range c.Headers {
		b.WriteString(" -H '" + h + "'")
	}
	if c.Body != "" {
		b.WriteString(" -d '" + c.Body + "'")
	}
	target := g.listener() + c.URL
	if strings.ContainsAny(target, "?&") {
		target = "'" + target + "'"
	}
	b.WriteString(" " + target)
	return b.String()
}

func (g *gen) example(op *oas.Operation) {
	c := g.calls[op.ID]
	if c == nil {
		g.p("\nNo worked call is generated for it: %s.\n", g.why[op.ID])
		return
	}
	name := strings.ReplaceAll(strings.TrimPrefix(g.names[op.ID], engine.OperationStatusPrefix), "_", "-")
	// the call is what the skill runs and the output is what it is compared with: both are written raw
	g.p("\nWorked call (exits 0 only when the mock answers 2xx):\n\n<!-- example call-%s -->\n```\n", name)
	g.raw(g.curl(c, "-sf"))
	g.p("\n```\n")
	ans := op.SuccessAnswer()
	if ans.Status/100 == 2 && len(ans.Body) > 0 && len(ans.Body) <= maxOutput && strings.Contains(ans.ContentType, "json") {
		g.p("\n```output\n")
		g.raw(string(ans.Body))
		g.p("\n```\n")
	}
}

func (g *gen) errors() {
	g.p("\n## Errors and what to do\n\nThe mock itself answers these, whatever the document declares:\n\n| status | `reason_code` | what to do |\n|---|---|---|\n")
	g.p("| 404 | `route-unknown` | the path matches no operation of the document: fix the path |\n")
	g.p("| 405 | `method-not-allowed` | the path exists, the method does not: use one in the `Allow` header |\n")
	g.p("| 400 | `request-invalid` | the body names the field's JSON `pointer` (`/path/…`, `/query/…`, `/header/…`, `/body/…`) and the `rule` it broke: fix that field; the value is never echoed |\n")
	g.p("| the forced status | `fault-injected` | a setting forced it (see the settings below); it is the scenario, not a defect |\n")
	g.p("\nWhat a client does about a status it meets, by its class:\n\n| status | what to do |\n|---|---|\n")
	for _, s := range []string{"400", "401", "403", "404", "409", "429", "500"} {
		g.p("| `%s` | %s |\n", s, cell(advice(s)))
	}
	g.p("\nA forced status is answered with the operation's declared response for it when there is one, else with the refusal document.\n")
	g.p("The mock sends no response header the document declares (it sets `Content-Type`, and `Allow` on a 405), so a client\nthat needs `Retry-After` or a rate-limit header from the mock will not see one.\n")
}

var pageParams = map[string]bool{
	"limit": true, "offset": true, "page": true, "page_size": true, "pagesize": true, "per_page": true, "cursor": true, "after": true,
	"before": true, "page_token": true, "pagetoken": true, "next_token": true, "starting_after": true, "ending_before": true, "skip": true,
	"top": true, "take": true, "continuation-token": true, "marker": true, "max-keys": true,
}

var pageHeaders = map[string]bool{"link": true, "x-next-page": true, "x-total-count": true, "x-next-cursor": true}

func (g *gen) pagination() {
	g.p("\n## Pagination\n\n")
	found := false
	for _, op := range g.doc.Ops {
		var params, headers []string
		for _, p := range op.Params {
			if pageParams[strings.ToLower(p.Name)] {
				params = append(params, "`"+p.Name+"`")
			}
		}
		for _, d := range g.declaredResponses(op) {
			for _, h := range d.Headers {
				if pageHeaders[strings.ToLower(h)] {
					headers = append(headers, "`"+h+"`")
				}
			}
		}
		if len(params) == 0 && len(headers) == 0 {
			continue
		}
		found = true
		g.p("- `%s` declares", op.ID)
		if len(params) > 0 {
			g.p(" the paging parameters %s", strings.Join(params, ", "))
		}
		if len(headers) > 0 {
			if len(params) > 0 {
				g.p(" and")
			}
			g.p(" the paging headers %s", strings.Join(headers, ", "))
		}
		g.p(".\n")
	}
	if !found {
		g.p("The document declares no pagination: no operation takes a paging parameter and no response declares a paging header.\n")
		return
	}
	g.p("\nThe mock checks a paging parameter against its rules and does not page: every call to an operation gets the same answer, and it sends no paging header.\n")
	g.p("A client loop that stops on an empty page or a missing cursor needs a document example that ends the list.\n")
}

var rateHeader = func(h string) bool {
	l := strings.ToLower(h)
	return l == "retry-after" || strings.HasPrefix(l, "x-ratelimit-") || strings.HasPrefix(l, "ratelimit-")
}

func (g *gen) rateLimits() {
	g.p("\n## Rate limits and backoff\n\n")
	found := false
	for _, op := range g.doc.Ops {
		for _, d := range g.declaredResponses(op) {
			var hs []string
			for _, h := range d.Headers {
				if rateHeader(h) {
					hs = append(hs, "`"+h+"`")
				}
			}
			if d.Status != "429" && len(hs) == 0 {
				continue
			}
			found = true
			g.p("- `%s` declares the status `%s`", op.ID, d.Status)
			if len(hs) > 0 {
				g.p(" with the headers %s", strings.Join(hs, ", "))
			}
			g.p(".\n")
		}
	}
	if !found {
		g.p("The document declares no rate limit.\n")
	}
	g.p("\nTo see how a client copes with one, force `429` with `status_code` (or `%s` for one operation): the mock answers with the\n", g.firstSetting())
	g.p("operation's declared `429` response when there is one, else the refusal document, and no `Retry-After` header either way.\n")
	g.p("A client backs off by waiting `Retry-After` seconds when the answer carries the header, else 1 s, 2 s, 4 s with jitter, and stops after a few tries.\n")
}

func (g *gen) firstSetting() string {
	if len(g.doc.Ops) == 0 {
		return "operation_status.<id>"
	}
	return g.names[g.doc.Ops[0].ID]
}

func (g *gen) settings() {
	g.p("\n## Scenario settings and how to assert them\n\nSet them per run with `PUT %s/_mock/v1/scopes/%s/settings` and a JSON object; the request is all-or-nothing.\n", g.m.Control.URL, runID)
	g.p("`POST %s/_mock/v1/scopes/%s/reset` returns every setting to its default.\n\n| setting | type, default | range | effect |\n|---|---|---|---|\n", g.m.Control.URL, runID)
	for _, s := range g.m.Settings {
		rng := ""
		if s.Minimum != nil && s.Maximum != nil {
			rng = fmtNum(*s.Minimum) + " to " + fmtNum(*s.Maximum)
		}
		g.p("| `%s` | %s, %v | %s | %s |\n", s.Name, s.Type, s.Default, rng, cell(s.Description))
	}
	g.p("\nA call whose answer a setting changed has `outcome: fault` and `fault: <setting name>` on its `response.sent` event, and one `fault.injected` event.\n")
	g.p("Read the events with `GET %s/_mock/v1/events?run_id=%s`: a live server-sent stream, one `mocks.event/v1` object per `data:` line, so connect before the call.\n", g.m.Control.URL, runID)
	var first *oas.Operation
	for _, op := range g.doc.Ops {
		if g.calls[op.ID] != nil {
			first = op
			break
		}
	}
	if first == nil {
		g.p("\nNo operation has a derivable call, so no fault example is generated.\n")
		return
	}
	c := g.calls[first.ID]
	set := g.names[first.ID]
	put := fmt.Sprintf("curl -s -X PUT %s/_mock/v1/scopes/%s/settings -H 'Content-Type: application/json' -d '{\"%s\":503}'", g.m.Control.URL, runID, set)
	reset := fmt.Sprintf("curl -s -X POST %s/_mock/v1/scopes/%s/reset", g.m.Control.URL, runID)
	g.p("\nForce `503` on `%s`, see it, and undo it:\n\n<!-- example force-a-status -->\n```\n%s > /dev/null\n%s\n%s\n```\n\n```output\n503\n```\n", first.ID, put, g.curl(c, "-s -o /dev/null -w '%{http_code}\\n'"), reset)
	g.p("\nAssert it from the event stream. This block exits 0 only if the `fault.injected` event arrives within five seconds (`grep -m1` stops at the first match, and `wait $!` returns the status of that `grep`, 1 when no event matched):\n\n")
	g.p("<!-- example assert-the-fault-event -->\n```\ncurl -s -N -m 5 '%s/_mock/v1/events?run_id=%s' | grep -m1 '\"kind\":\"fault.injected\"' > /dev/null &\nsleep 1\n%s > /dev/null\n%s -o /dev/null\n%s\nwait $!\n```\n",
		g.m.Control.URL, runID, put, g.curl(c, "-s"), reset)
}

func (g *gen) check() {
	g.p("\n## Check the mock\n\nWith the mock serving on `%s`; it exits 0 when every check passes:\n\n<!-- example conformance -->\n```\ngo -C conformance run ./cmd/mocks-conformance --control %s\n```\n", g.controlAddr(), g.m.Control.URL)
}
