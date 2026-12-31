package mcpmock

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// protocolLatest is the one MCP revision this server implements. `initialize` answers it
// to every client (the specification lets a server reply with the version it supports),
// because the older revisions carry semantics the mock does not serve: 2025-03-26 batches
// and 2024-11-05 the HTTP+SSE transport.
const protocolLatest = "2025-06-18"

var supportedVersions = []string{protocolLatest}

// JSON-RPC 2.0 and MCP error codes.
const (
	codeParseError       = -32700
	codeInvalidRequest   = -32600
	codeMethodNotFound   = -32601
	codeInvalidParams    = -32602
	codeInternal         = -32603
	codeResourceNotFound = -32002
	codeToolDefault      = -32000
)

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// inbound is one client message, classified.
type inbound struct {
	kind   string // request, notification, response, invalid
	id     json.RawMessage
	method string
	params json.RawMessage
	err    *rpcError // set when kind is invalid
}

const (
	kindRequest      = "request"
	kindNotification = "notification"
	kindResponse     = "response"
	kindInvalid      = "invalid"
)

// parseMessage classifies one POST body. Only the first JSON value is read: the
// conformance suite appends "\nmarker=<text>" to its probe, and a server that rejected
// the trailing text would answer the probe with an error.
func parseMessage(body []byte) inbound {
	var raw json.RawMessage
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&raw); err != nil {
		return inbound{kind: kindInvalid, id: json.RawMessage("null"), err: &rpcError{Code: codeParseError, Message: "Parse error: the body does not start with a JSON value"}}
	}
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && trimmed[0] == '[' {
		return inbound{kind: kindInvalid, id: json.RawMessage("null"), err: &rpcError{Code: codeInvalidRequest, Message: "Invalid Request: JSON-RPC batches are not part of MCP revision " + protocolLatest}}
	}
	// Members are read by their exact keys: a struct decode would match "METHOD" to "method".
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil || members == nil {
		return inbound{kind: kindInvalid, id: json.RawMessage("null"), err: &rpcError{Code: codeInvalidRequest, Message: "Invalid Request: the message is not a JSON object"}}
	}
	var m struct {
		JSONRPC string
		ID      json.RawMessage
		Method  *string
		Params  json.RawMessage
		Result  json.RawMessage
		Error   json.RawMessage
	}
	m.ID, m.Params, m.Result, m.Error = members["id"], members["params"], members["result"], members["error"]
	if v, ok := members["jsonrpc"]; ok {
		_ = json.Unmarshal(v, &m.JSONRPC) // a non-string stays empty and fails the "2.0" check
	}
	if v, ok := members["method"]; ok {
		var s string
		if json.Unmarshal(v, &s) == nil {
			m.Method = &s
		}
	}
	id := json.RawMessage("null")
	if validID(m.ID) {
		id = m.ID
	}
	if m.JSONRPC != "2.0" {
		return inbound{kind: kindInvalid, id: id, err: &rpcError{Code: codeInvalidRequest, Message: `Invalid Request: "jsonrpc" must be "2.0"`}}
	}
	switch {
	case m.Method == nil && (len(m.Result) > 0 || len(m.Error) > 0):
		return inbound{kind: kindResponse}
	case m.Method == nil:
		return inbound{kind: kindInvalid, id: id, err: &rpcError{Code: codeInvalidRequest, Message: `Invalid Request: the message has no "method"`}}
	case len(m.ID) == 0:
		return inbound{kind: kindNotification, method: *m.Method, params: m.Params}
	case !validID(m.ID):
		return inbound{kind: kindInvalid, id: json.RawMessage("null"), err: &rpcError{Code: codeInvalidRequest, Message: `Invalid Request: "id" must be a string or a number`}}
	}
	return inbound{kind: kindRequest, id: m.ID, method: *m.Method, params: m.Params}
}

func validID(id json.RawMessage) bool {
	t := bytes.TrimSpace(id)
	if len(t) == 0 {
		return false
	}
	return t[0] == '"' || t[0] == '-' || (t[0] >= '0' && t[0] <= '9')
}

// A name a caller wrote reaches a log line or an event only when the mock itself
// declares it; a bearer token has the shape of a name, so shape decides nothing.
const (
	undeclared = "(undeclared)"
	unknown    = "(unknown)"
)

// servedMethods are the requests dispatch answers; notificationMethods are the
// notifications MCP defines, which the mock accepts and ignores.
var (
	servedMethods = map[string]bool{
		"initialize": true, "ping": true, "tools/list": true, "tools/call": true,
		"resources/list": true, "resources/templates/list": true, "resources/read": true,
		"prompts/list": true, "prompts/get": true,
	}
	notificationMethods = map[string]bool{
		"notifications/initialized": true, "notifications/cancelled": true,
		"notifications/progress": true, "notifications/roots/list_changed": true,
	}
	httpMethods = map[string]bool{"GET": true, "POST": true, "PUT": true, "DELETE": true, "PATCH": true, "HEAD": true, "OPTIONS": true, "CONNECT": true, "TRACE": true}
)

// methodForLog names a JSON-RPC method only if the mock serves it (or accepts it as a
// notification), else a fixed word.
func methodForLog(m string, kind string) string {
	if (kind == kindRequest && servedMethods[m]) || (kind == kindNotification && notificationMethods[m]) {
		return m
	}
	return unknown
}

// httpMethodForLog names an HTTP verb only if it is a standard one.
func httpMethodForLog(m string) string {
	if httpMethods[m] {
		return m
	}
	return unknown
}

// toolForLog names a tool only if the scope declares it.
func toolForLog(cfg config, name string) string {
	if declaredTool(cfg, name) != nil {
		return name
	}
	return undeclared
}

func declaredTool(cfg config, name string) *toolDecl {
	for i := range cfg.tools {
		if cfg.tools[i].Name == name {
			return &cfg.tools[i]
		}
	}
	return nil
}

// callParams are the params of tools/call that the events and the log may name.
type callParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

// argNames splits the arguments a call carried: the names the tool's inputSchema
// declares (sorted), and a count of every other one. Values are never read.
func (p callParams) argNames(tool *toolDecl) (declared []string, other int) {
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if tool != nil {
		_ = json.Unmarshal(tool.InputSchema, &schema) // buildConfig already checked it is an object
	}
	declared = make([]string, 0, len(p.Arguments))
	for k := range p.Arguments {
		if _, ok := schema.Properties[k]; ok {
			declared = append(declared, k)
		} else {
			other++
		}
	}
	sort.Strings(declared)
	return declared, other
}

// injected is one fault a response carries: the setting that caused it.
type injected struct{ setting, summary string }

// outcome is what dispatch decided for one request.
type outcome struct {
	result any
	rerr   *rpcError
	faults []injected
	delay  time.Duration
}

func rpcErr(code int, format string, args ...any) outcome {
	return outcome{rerr: &rpcError{Code: code, Message: fmt.Sprintf(format, args...)}}
}

type textContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolResult struct {
	Content           []textContent   `json:"content"`
	StructuredContent json.RawMessage `json:"structuredContent,omitempty"`
	IsError           bool            `json:"isError"`
}

func decodeParams(raw json.RawMessage, v any) bool {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	return json.Unmarshal(raw, v) == nil
}

// dispatch answers one request from the scope's settings.
func dispatch(ctx context.Context, cfg config, in inbound) outcome {
	switch in.method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if !decodeParams(in.params, &p) {
			return rpcErr(codeInvalidParams, "Invalid params: initialize takes an object with protocolVersion, capabilities and clientInfo")
		}
		return outcome{result: map[string]any{
			"protocolVersion": protocolLatest,
			"capabilities": map[string]any{
				"tools":     map[string]any{"listChanged": false},
				"resources": map[string]any{"subscribe": false, "listChanged": false},
				"prompts":   map[string]any{"listChanged": false},
			},
			"serverInfo":   map[string]any{"name": MockName, "version": MockVersion},
			"instructions": "A mock MCP server for testing agents: its tools, resources and prompts are scenario settings.",
		}}
	case "ping":
		return outcome{result: map[string]any{}}
	case "tools/list":
		tools := make([]map[string]any, 0, len(cfg.tools))
		for _, t := range cfg.tools {
			w := map[string]any{"name": t.Name, "inputSchema": t.InputSchema}
			if t.Description != "" {
				w["description"] = t.Description
			}
			tools = append(tools, w)
		}
		return outcome{result: map[string]any{"tools": tools}}
	case "tools/call":
		return callTool(ctx, cfg, in.params)
	case "resources/list":
		list := make([]map[string]any, 0, len(cfg.resources))
		for _, r := range cfg.resources {
			w := map[string]any{"uri": r.URI, "name": r.Name}
			if r.Description != "" {
				w["description"] = r.Description
			}
			if r.MimeType != "" {
				w["mimeType"] = r.MimeType
			}
			list = append(list, w)
		}
		return outcome{result: map[string]any{"resources": list}}
	case "resources/templates/list":
		return outcome{result: map[string]any{"resourceTemplates": []any{}}}
	case "resources/read":
		var p struct {
			URI string `json:"uri"`
		}
		if !decodeParams(in.params, &p) || p.URI == "" {
			return rpcErr(codeInvalidParams, "Invalid params: resources/read takes an object with uri")
		}
		for _, r := range cfg.resources {
			if r.URI == p.URI {
				c := map[string]any{"uri": r.URI, "text": r.Text}
				if r.MimeType != "" {
					c["mimeType"] = r.MimeType
				}
				return outcome{result: map[string]any{"contents": []any{c}}}
			}
		}
		return outcome{rerr: &rpcError{Code: codeResourceNotFound, Message: "Resource not found", Data: map[string]any{"uri": p.URI}}}
	case "prompts/list":
		list := make([]map[string]any, 0, len(cfg.prompts))
		for _, p := range cfg.prompts {
			w := map[string]any{"name": p.Name}
			if p.Description != "" {
				w["description"] = p.Description
			}
			if len(p.Arguments) > 0 {
				w["arguments"] = p.Arguments
			}
			list = append(list, w)
		}
		return outcome{result: map[string]any{"prompts": list}}
	case "prompts/get":
		return getPrompt(cfg, in.params)
	}
	return rpcErr(codeMethodNotFound, "Method not found: %s", in.method)
}

func getPrompt(cfg config, raw json.RawMessage) outcome {
	var p struct {
		Name      string            `json:"name"`
		Arguments map[string]string `json:"arguments"`
	}
	if !decodeParams(raw, &p) || p.Name == "" {
		return rpcErr(codeInvalidParams, "Invalid params: prompts/get takes an object with name and string arguments")
	}
	for _, d := range cfg.prompts {
		if d.Name != p.Name {
			continue
		}
		pairs := make([]string, 0, 2*len(d.Arguments))
		for _, a := range d.Arguments {
			v, given := p.Arguments[a.Name]
			if a.Required && !given {
				return rpcErr(codeInvalidParams, "Invalid params: missing required argument %q of prompt %q", a.Name, d.Name)
			}
			pairs = append(pairs, "{{"+a.Name+"}}", v)
		}
		replacer := strings.NewReplacer(pairs...)
		messages := make([]map[string]any, 0, len(d.Messages))
		for _, m := range d.Messages {
			messages = append(messages, map[string]any{"role": m.Role, "content": textContent{Type: "text", Text: replacer.Replace(m.Text)}})
		}
		res := map[string]any{"messages": messages}
		if d.Description != "" {
			res["description"] = d.Description
		}
		return outcome{result: res}
	}
	return rpcErr(codeInvalidParams, "Invalid params: unknown prompt %q", p.Name)
}

// callTool answers tools/call: the declared result, or the failure the settings force.
func callTool(ctx context.Context, cfg config, raw json.RawMessage) outcome {
	var p callParams
	if !decodeParams(raw, &p) || p.Name == "" {
		return rpcErr(codeInvalidParams, "Invalid params: tools/call takes an object with name and arguments")
	}
	var tool *toolDecl
	for i := range cfg.tools {
		if cfg.tools[i].Name == p.Name {
			tool = &cfg.tools[i]
		}
	}
	if tool == nil {
		return rpcErr(codeInvalidParams, "Unknown tool: %s", p.Name)
	}
	var out outcome
	delay := time.Duration(tool.LatencyMS) * time.Millisecond
	from := settingTools
	if cfg.toolLatency > 0 {
		delay, from = time.Duration(cfg.toolLatency)*time.Millisecond, settingToolLatency
	}
	if delay > 0 {
		out.faults = append(out.faults, injected{from, fmt.Sprintf("tool %s delayed %d ms", p.Name, delay.Milliseconds())})
		out.delay = delay
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
		}
	}
	failure, source := tool.Error, settingTools
	if cfg.toolError != toolErrorNone {
		failure = &toolErrorDecl{Kind: cfg.toolError, Message: "The mock was told to fail every tool call (setting tool_error=" + cfg.toolError + ")."}
		source = settingToolError
	}
	if failure != nil {
		out.faults = append(out.faults, injected{source, fmt.Sprintf("tool %s failed as %s", p.Name, failure.Kind)})
		if failure.Kind == toolErrorRPC {
			code := codeToolDefault
			if failure.Code != nil {
				code = *failure.Code
			}
			out.rerr = &rpcError{Code: code, Message: failure.Message}
			return out
		}
		out.result = toolResult{Content: []textContent{{Type: "text", Text: failure.Message}}, IsError: true}
		return out
	}
	out.result = toolResult{Content: []textContent{{Type: "text", Text: tool.Result}}, StructuredContent: tool.Structured}
	return out
}

func marshalResponse(id json.RawMessage, o outcome) []byte {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	r := rpcResponse{JSONRPC: "2.0", ID: id, Result: o.result, Error: o.rerr}
	b, err := json.Marshal(r)
	if err != nil {
		b, _ = json.Marshal(rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: codeInternal, Message: "Internal error: the result could not be encoded"}})
	}
	return b
}
