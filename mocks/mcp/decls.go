// Package mcpmock is a free mock Model Context Protocol server. It speaks
// mocks.adapter/v1 on its control surface (spec/MOCK_ADAPTER_V1.md) and, for every
// scope the core opens, serves one MCP endpoint over Streamable HTTP whose tools,
// resources, prompts, tool failures and latency are settings of that scope.
//
// It is written from the two public documents alone (the adapter specification and the
// MCP specification) and imports only the standard library.
package mcpmock

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// Identity of this mock, repeated in every event's `mock` and in the manifest.
const (
	ContractV1  = "mocks.adapter/v1"
	MockName    = "mcp-mock"
	MockVersion = "0.1.0"
)

// Setting names, as the manifest declares them.
const (
	settingHTTPStatus  = "http_status"
	settingToolError   = "tool_error"
	settingToolLatency = "tool_latency_ms"
	settingTools       = "tools"
	settingResources   = "resources"
	settingPrompts     = "prompts"
)

const (
	toolErrorNone   = "none"
	toolErrorResult = "result"
	toolErrorRPC    = "rpc"

	maxLatencyMS = 10000
)

var (
	toolNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	uriPattern      = regexp.MustCompile(`^[^\s]{1,512}$`)
)

// toolDecl is one declared tool: what tools/list shows, and what tools/call answers.
type toolDecl struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
	Result      string          `json:"result,omitempty"`     // text of the successful result
	Structured  json.RawMessage `json:"structured,omitempty"` // optional structuredContent of the result
	Error       *toolErrorDecl  `json:"error,omitempty"`      // when present the tool always fails
	LatencyMS   int             `json:"latency_ms,omitempty"`
}

// toolErrorDecl is a declared failure. Kind "result" reaches the caller as an MCP tool
// result with isError true; kind "rpc" as a JSON-RPC error object.
type toolErrorDecl struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
	Code    *int   `json:"code,omitempty"` // rpc only; default -32000
}

type resourceDecl struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	MimeType    string `json:"mimeType,omitempty"`
	Text        string `json:"text"`
}

type promptArgDecl struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

type promptMessageDecl struct {
	Role string `json:"role"` // user or assistant
	Text string `json:"text"` // {{argument}} is replaced by the caller's value
}

type promptDecl struct {
	Name        string              `json:"name"`
	Description string              `json:"description,omitempty"`
	Arguments   []promptArgDecl     `json:"arguments,omitempty"`
	Messages    []promptMessageDecl `json:"messages"`
}

// config is the parsed, validated state of one scope's settings.
type config struct {
	httpStatus  int
	toolError   string
	toolLatency int
	tools       []toolDecl
	resources   []resourceDecl
	prompts     []promptDecl
}

func decodeStrict(doc string, v any) error {
	dec := json.NewDecoder(strings.NewReader(doc))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("text follows the JSON document")
	}
	return nil
}

func parseTools(doc string) ([]toolDecl, error) {
	var tools []toolDecl
	if err := decodeStrict(doc, &tools); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for i := range tools {
		t := &tools[i]
		if !toolNamePattern.MatchString(t.Name) {
			return nil, fmt.Errorf("tool %d: name %q does not match %s", i, t.Name, toolNamePattern)
		}
		if seen[t.Name] {
			return nil, fmt.Errorf("tool name %q is declared twice", t.Name)
		}
		seen[t.Name] = true
		if len(t.InputSchema) == 0 {
			t.InputSchema = json.RawMessage(`{"type":"object"}`)
		}
		var schema map[string]any
		if err := json.Unmarshal(t.InputSchema, &schema); err != nil || schema == nil {
			return nil, fmt.Errorf("tool %q: inputSchema must be a JSON object", t.Name)
		}
		if len(t.Structured) > 0 {
			var structured map[string]any
			if err := json.Unmarshal(t.Structured, &structured); err != nil || structured == nil {
				return nil, fmt.Errorf("tool %q: structured must be a JSON object", t.Name)
			}
		}
		if t.LatencyMS < 0 || t.LatencyMS > maxLatencyMS {
			return nil, fmt.Errorf("tool %q: latency_ms %d is outside 0..%d", t.Name, t.LatencyMS, maxLatencyMS)
		}
		if e := t.Error; e != nil {
			if e.Kind != toolErrorResult && e.Kind != toolErrorRPC {
				return nil, fmt.Errorf("tool %q: error.kind %q is neither %q nor %q", t.Name, e.Kind, toolErrorResult, toolErrorRPC)
			}
			if e.Message == "" {
				return nil, fmt.Errorf("tool %q: error.message is empty", t.Name)
			}
			if e.Code != nil && e.Kind != toolErrorRPC {
				return nil, fmt.Errorf("tool %q: error.code applies to kind %q only", t.Name, toolErrorRPC)
			}
		}
	}
	return tools, nil
}

func parseResources(doc string) ([]resourceDecl, error) {
	var resources []resourceDecl
	if err := decodeStrict(doc, &resources); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for i, r := range resources {
		if !uriPattern.MatchString(r.URI) {
			return nil, fmt.Errorf("resource %d: uri %q is empty, too long or holds white space", i, r.URI)
		}
		if seen[r.URI] {
			return nil, fmt.Errorf("resource uri %q is declared twice", r.URI)
		}
		seen[r.URI] = true
		if r.Name == "" {
			return nil, fmt.Errorf("resource %q: name is empty", r.URI)
		}
	}
	return resources, nil
}

func parsePrompts(doc string) ([]promptDecl, error) {
	var prompts []promptDecl
	if err := decodeStrict(doc, &prompts); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for i, p := range prompts {
		if !toolNamePattern.MatchString(p.Name) {
			return nil, fmt.Errorf("prompt %d: name %q does not match %s", i, p.Name, toolNamePattern)
		}
		if seen[p.Name] {
			return nil, fmt.Errorf("prompt name %q is declared twice", p.Name)
		}
		seen[p.Name] = true
		if len(p.Messages) == 0 {
			return nil, fmt.Errorf("prompt %q declares no message", p.Name)
		}
		for _, m := range p.Messages {
			if m.Role != "user" && m.Role != "assistant" {
				return nil, fmt.Errorf("prompt %q: message role %q is neither user nor assistant", p.Name, m.Role)
			}
		}
		for _, a := range p.Arguments {
			if a.Name == "" {
				return nil, fmt.Errorf("prompt %q declares an argument with no name", p.Name)
			}
		}
	}
	return prompts, nil
}

func docChecker[T any](parse func(string) ([]T, error)) func(string) error {
	return func(doc string) error { _, err := parse(doc); return err }
}

// settingDef is one declared setting. The json form is the manifest's; the same value
// validates what the control surface accepts, so the manifest cannot declare one thing
// and the mock enforce another.
type settingDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Type        string         `json:"type"`
	Default     any            `json:"default"`
	Allowed     []any          `json:"allowed,omitempty"`
	Minimum     *float64       `json:"minimum,omitempty"`
	Maximum     *float64       `json:"maximum,omitempty"`
	Scope       string         `json:"scope"`
	Effect      map[string]any `json:"effect,omitempty"`
	docCheck    func(string) error
}

const (
	defaultTools     = `[{"name":"lookup_widget","description":"Look up a fictional widget by id.","inputSchema":{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]},"result":"Widget w-100 is in stock (12 units)."}]`
	defaultResources = `[{"uri":"mock://docs/handbook","name":"handbook","description":"A fictional handbook page.","mimeType":"text/plain","text":"Welcome to the fictional handbook."}]`
	defaultPrompts   = `[{"name":"greet","description":"Greets a person.","arguments":[{"name":"who","description":"Who to greet.","required":true}],"messages":[{"role":"user","text":"Say hello to {{who}}."}]}]`
)

func fptr(f float64) *float64 { return &f }

// settingDefs lists the settings in manifest order. The first one carries the
// conformance effect (a transport-level status the suite can observe on one POST).
func settingDefs() []settingDef {
	return []settingDef{
		{Name: settingHTTPStatus, Type: "integer", Default: 200, Minimum: fptr(200), Maximum: fptr(599), Scope: "run",
			Description: "HTTP status every call to the MCP endpoint is answered with; anything but 200 is a transport fault and no JSON-RPC result is produced.",
			Effect:      map[string]any{"protocol": "http", "value": 503, "expect": map[string]any{"http_status": 503}}},
		{Name: settingToolError, Type: "string", Default: toolErrorNone, Allowed: []any{toolErrorNone, toolErrorResult, toolErrorRPC}, Scope: "run",
			Description: "Forces every tools/call to fail: 'result' answers a tool result with isError true, 'rpc' answers a JSON-RPC error, 'none' leaves each tool as declared."},
		{Name: settingToolLatency, Type: "integer", Default: 0, Minimum: fptr(0), Maximum: fptr(maxLatencyMS), Scope: "run",
			Description: "Milliseconds every tools/call waits before it answers; 0 leaves each tool's own latency_ms."},
		{Name: settingTools, Type: "string", Default: defaultTools, Scope: "run", docCheck: docChecker(parseTools),
			Description: "JSON array of the tools this scope serves: name, description, inputSchema, result (text), structured, error {kind result|rpc, message, code}, latency_ms."},
		{Name: settingResources, Type: "string", Default: defaultResources, Scope: "run", docCheck: docChecker(parseResources),
			Description: "JSON array of the resources this scope serves: uri, name, description, mimeType, text."},
		{Name: settingPrompts, Type: "string", Default: defaultPrompts, Scope: "run", docCheck: docChecker(parsePrompts),
			Description: "JSON array of the prompts this scope serves: name, description, arguments [{name, description, required}], messages [{role, text}]; {{argument}} in a text is replaced."},
	}
}

func typeMatches(typ string, v any) bool {
	switch typ {
	case "integer":
		f, ok := v.(float64)
		return ok && f == float64(int64(f))
	case "number":
		_, ok := v.(float64)
		return ok
	case "string":
		_, ok := v.(string)
		return ok
	}
	_, ok := v.(bool)
	return ok
}

// check says why a value is refused, in the vocabulary of §4.5, or returns an empty code.
func (d settingDef) check(v any) (code, msg string, allowed []string) {
	if !typeMatches(d.Type, v) {
		return "setting-type-invalid", fmt.Sprintf("The value of %q is not of type %s and the request was refused; send a %s.", d.Name, d.Type, d.Type), nil
	}
	if f, ok := v.(float64); ok && d.Minimum != nil && d.Maximum != nil && (f < *d.Minimum || f > *d.Maximum) {
		return "setting-out-of-range", fmt.Sprintf("The value %v of %q is outside %v..%v and the request was refused; send a value inside the range.", f, d.Name, *d.Minimum, *d.Maximum), nil
	}
	if len(d.Allowed) > 0 {
		list := make([]string, len(d.Allowed))
		hit := false
		for i, a := range d.Allowed {
			list[i] = fmt.Sprint(a)
			hit = hit || a == v
		}
		if !hit {
			return "setting-out-of-range", fmt.Sprintf("The value %v of %q is not an allowed value and the request was refused; use one of the allowed values.", v, d.Name), list
		}
	}
	if s, ok := v.(string); ok && d.docCheck != nil {
		if err := d.docCheck(s); err != nil {
			return "setting-type-invalid", fmt.Sprintf("The value of %q is not a valid declaration document (%v) and the request was refused; send a corrected JSON array.", d.Name, err), nil
		}
	}
	return "", "", nil
}

// defaultValues is every per-run setting at its default, as decoded JSON would hold it.
func defaultValues() map[string]any {
	out := map[string]any{}
	for _, d := range settingDefs() {
		if i, ok := d.Default.(int); ok {
			out[d.Name] = float64(i)
			continue
		}
		out[d.Name] = d.Default
	}
	return out
}

// buildConfig parses validated setting values into a config.
func buildConfig(values map[string]any) (config, error) {
	var c config
	var err error
	c.httpStatus = int(values[settingHTTPStatus].(float64))
	c.toolError = values[settingToolError].(string)
	c.toolLatency = int(values[settingToolLatency].(float64))
	if c.tools, err = parseTools(values[settingTools].(string)); err != nil {
		return c, err
	}
	if c.resources, err = parseResources(values[settingResources].(string)); err != nil {
		return c, err
	}
	c.prompts, err = parsePrompts(values[settingPrompts].(string))
	return c, err
}

type manifestDoc struct {
	Contract    string            `json:"contract"`
	Name        string            `json:"name"`
	Version     string            `json:"version"`
	Description string            `json:"description"`
	Protocols   []string          `json:"protocols"`
	Control     map[string]string `json:"control"`
	Settings    []settingDef      `json:"settings"`
	SafeFields  []string          `json:"safe_fields"`
	Conformance map[string]any    `json:"conformance"`
}

// probeBody is the one POST the suite sends to a listener: a JSON-RPC ping. The suite
// may append "\nmarker=<text>" to it, so the server reads the first JSON value only.
const probeBody = `{"jsonrpc":"2.0","id":1,"method":"ping"}`

// Manifest renders mocks.manifest.json for a control URL.
func Manifest(controlURL string) []byte {
	doc := manifestDoc{
		Contract:    ContractV1,
		Name:        MockName,
		Version:     MockVersion,
		Description: "A free mock MCP server: tools, resources and prompts over Streamable HTTP, with tool results, failures and latency as scenario settings.",
		Protocols:   []string{"http"},
		Control:     map[string]string{"url": controlURL},
		Settings:    settingDefs(),
		SafeFields:  []string{"method", "tool", "http_method"},
		Conformance: map[string]any{"probe": map[string]any{"http": map[string]any{"method": "POST", "path": endpointPath, "body": probeBody}}},
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		panic(err) // plain values only; a failure is a bug in this file
	}
	return buf.Bytes()
}
