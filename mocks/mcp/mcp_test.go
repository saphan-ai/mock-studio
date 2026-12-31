package mcpmock

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// text is the first text content of a tools/call result.
func text(t *testing.T, res map[string]any) string {
	t.Helper()
	content, _ := res["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("result has no content: %v", res)
	}
	first, _ := content[0].(map[string]any)
	s, _ := first["text"].(string)
	return s
}

func TestInitializeNegotiatesTheRevision(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-init")
	for _, tc := range []struct{ name, asked, want string }{
		{"latest", protocolLatest, protocolLatest},
		{"older revision answers the latest", "2024-11-05", protocolLatest},
		{"unknown answers the latest", "1999-01-01", protocolLatest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rep := s.call("initialize", map[string]any{"protocolVersion": tc.asked, "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "t", "version": "1"}})
			if rep.Error != nil {
				t.Fatalf("initialize refused: %+v", rep.Error)
			}
			if got := rep.Result["protocolVersion"]; got != tc.want {
				t.Errorf("protocolVersion = %v, want %s", got, tc.want)
			}
			info, _ := rep.Result["serverInfo"].(map[string]any)
			if info["name"] != MockName {
				t.Errorf("serverInfo.name = %v, want %s", info["name"], MockName)
			}
			caps, _ := rep.Result["capabilities"].(map[string]any)
			for _, c := range []string{"tools", "resources", "prompts"} {
				if _, ok := caps[c]; !ok {
					t.Errorf("capabilities lacks %s: %v", c, caps)
				}
			}
		})
	}
}

func TestNotificationIsAcceptedWithoutBody(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-notify")
	status, _, body := s.post(`{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil)
	if status != http.StatusAccepted || len(body) != 0 {
		t.Fatalf("notification: HTTP %d body %q, want 202 and no body", status, body)
	}
}

func TestToolsListShowsTheDeclaredTools(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-list")
	s.set(map[string]any{settingTools: toolsDoc(t,
		map[string]any{"name": "alpha_tool", "description": "First.", "result": "a"},
		map[string]any{"name": "beta_tool", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"n": map[string]any{"type": "integer"}}}, "result": "b"},
	)})
	rep := s.call("tools/list", nil)
	tools, _ := rep.Result["tools"].([]any)
	if len(tools) != 2 {
		t.Fatalf("tools/list returned %d tools, want 2: %v", len(tools), rep.Result)
	}
	alpha := tools[0].(map[string]any)
	if alpha["name"] != "alpha_tool" || alpha["description"] != "First." {
		t.Errorf("first tool = %v", alpha)
	}
	if schema, _ := alpha["inputSchema"].(map[string]any); schema["type"] != "object" {
		t.Errorf("a tool with no declared inputSchema must still show an object schema, got %v", alpha["inputSchema"])
	}
	beta := tools[1].(map[string]any)
	if props, _ := beta["inputSchema"].(map[string]any)["properties"].(map[string]any); props["n"] == nil {
		t.Errorf("declared inputSchema was not served: %v", beta["inputSchema"])
	}
	for _, leaked := range []string{"result", "error", "structured", "latency_ms"} {
		if _, ok := alpha[leaked]; ok {
			t.Errorf("tools/list leaks the scenario field %q to the caller", leaked)
		}
	}
}

func TestToolCallReturnsTheDeclaredResult(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-result")
	s.set(map[string]any{settingTools: toolsDoc(t, map[string]any{
		"name": "lookup_gadget", "result": "Gadget g-9 is on backorder.",
		"structured": map[string]any{"id": "g-9", "stock": 0},
	})})
	rep := s.callTool("lookup_gadget", map[string]any{"id": "g-9"})
	if rep.Error != nil {
		t.Fatalf("declared tool answered an error: %+v", rep.Error)
	}
	if rep.Result["isError"] != false {
		t.Errorf("isError = %v, want false", rep.Result["isError"])
	}
	if got := text(t, rep.Result); got != "Gadget g-9 is on backorder." {
		t.Errorf("result text = %q", got)
	}
	if structured, _ := rep.Result["structuredContent"].(map[string]any); structured["stock"] != float64(0) {
		t.Errorf("structuredContent = %v", rep.Result["structuredContent"])
	}
}

func TestDeclaredToolErrorReachesCallerAsIsError(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-iserror")
	s.set(map[string]any{settingTools: toolsDoc(t,
		map[string]any{"name": "fails_softly", "result": "never shown", "error": map[string]any{"kind": "result", "message": "Gadget service is down."}},
		map[string]any{"name": "works_fine", "result": "fine"},
	)})
	failed := s.callTool("fails_softly", nil)
	if failed.Error != nil {
		t.Fatalf("an isError failure must be a tool result, not a JSON-RPC error: %+v", failed.Error)
	}
	if failed.Result["isError"] != true || text(t, failed.Result) != "Gadget service is down." {
		t.Errorf("declared failure reached the caller as %v, want isError true with the declared message", failed.Result)
	}
	h.await("fault.injected naming the tools setting", func(ev map[string]any) bool {
		return ev["kind"] == "fault.injected" && ev["fault"] == settingTools && ev["run_id"] == "run-iserror"
	})
	if ok := s.callTool("works_fine", nil); ok.Result["isError"] != false {
		t.Errorf("a tool with no declared error answered %v", ok.Result)
	}
}

func TestDeclaredToolErrorAsJSONRPCErrorKeepsItsCode(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-rpcerr")
	s.set(map[string]any{settingTools: toolsDoc(t,
		map[string]any{"name": "fails_loudly", "error": map[string]any{"kind": "rpc", "message": "Gadget backend refused.", "code": -32011}},
		map[string]any{"name": "fails_default", "error": map[string]any{"kind": "rpc", "message": "Backend refused."}},
	)})
	rep := s.callTool("fails_loudly", nil)
	if rep.Result != nil || rep.Error == nil || rep.Error.Code != -32011 || rep.Error.Message != "Gadget backend refused." {
		t.Fatalf("declared rpc failure reached the caller as result=%v error=%+v, want error -32011", rep.Result, rep.Error)
	}
	if def := s.callTool("fails_default", nil); def.Error == nil || def.Error.Code != codeToolDefault {
		t.Errorf("an rpc failure with no code must use %d, got %+v", codeToolDefault, def.Error)
	}
}

func TestForcedToolErrorSettingFailsEveryTool(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-forced")
	if rep := s.callTool("lookup_widget", map[string]any{"id": "x"}); rep.Result["isError"] != false {
		t.Fatalf("with tool_error none the default tool must succeed, got %v", rep)
	}
	s.set(map[string]any{settingToolError: toolErrorResult})
	rep := s.callTool("lookup_widget", map[string]any{"id": "x"})
	if rep.Error != nil || rep.Result["isError"] != true {
		t.Fatalf("tool_error=result answered %+v %v, want an isError result", rep.Error, rep.Result)
	}
	h.await("fault.injected naming tool_error", func(ev map[string]any) bool {
		return ev["kind"] == "fault.injected" && ev["fault"] == settingToolError
	})
	s.set(map[string]any{settingToolError: toolErrorRPC})
	if rep := s.callTool("lookup_widget", map[string]any{"id": "x"}); rep.Error == nil || rep.Error.Code != codeToolDefault {
		t.Fatalf("tool_error=rpc answered %+v, want a JSON-RPC error %d", rep.Error, codeToolDefault)
	}
	if status, _ := h.control("POST", "/scopes/run-forced/reset", nil); status != http.StatusNoContent {
		t.Fatalf("reset: %d", status)
	}
	if rep := s.callTool("lookup_widget", map[string]any{"id": "x"}); rep.Result["isError"] != false {
		t.Errorf("reset must return tool_error to none, got %v", rep)
	}
}

func TestToolLatencyDelaysTheAnswerAndIsRecorded(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-latency")
	s.set(map[string]any{settingToolLatency: 80})
	start := time.Now()
	s.callTool("lookup_widget", map[string]any{"id": "x"})
	if elapsed := time.Since(start); elapsed < 80*time.Millisecond {
		t.Errorf("tool_latency_ms=80 answered after %s", elapsed)
	}
	h.await("fault.injected naming tool_latency_ms", func(ev map[string]any) bool {
		return ev["kind"] == "fault.injected" && ev["fault"] == settingToolLatency
	})
	sent := h.await("response.sent with latency", func(ev map[string]any) bool {
		return ev["kind"] == "response.sent" && ev["run_id"] == "run-latency" && ev["outcome"] == "fault"
	})
	if ms, _ := sent["latency_ms"].(float64); ms < 80 {
		t.Errorf("response.sent latency_ms = %v, want at least 80", sent["latency_ms"])
	}
}

func TestPerToolLatencyIsADeclaredSetting(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-toollat")
	s.set(map[string]any{settingTools: toolsDoc(t, map[string]any{"name": "slow_tool", "result": "late", "latency_ms": 60})})
	start := time.Now()
	s.callTool("slow_tool", nil)
	if elapsed := time.Since(start); elapsed < 60*time.Millisecond {
		t.Errorf("latency_ms=60 answered after %s", elapsed)
	}
}

func TestHTTPStatusSettingIsATransportFault(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-status")
	s.set(map[string]any{settingHTTPStatus: 503})
	status, rep := s.callStatus("ping", nil)
	if status != http.StatusServiceUnavailable || rep.Error == nil {
		t.Fatalf("http_status=503 answered HTTP %d error %+v", status, rep.Error)
	}
	h.await("fault.injected naming http_status", func(ev map[string]any) bool {
		return ev["kind"] == "fault.injected" && ev["fault"] == settingHTTPStatus
	})
	if status, _, _ := s.post(`{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil); status != http.StatusServiceUnavailable {
		t.Errorf("a notification must also meet the forced status, got %d", status)
	}
	h.control("POST", "/scopes/run-status/reset", nil)
	if status, _ := s.callStatus("ping", nil); status != http.StatusOK {
		t.Errorf("after reset the status must be 200, got %d", status)
	}
}

// TestEachProtocolErrorIsTheOneTheSpecificationNames breaks exactly one field of a valid
// tools/call per case and checks the one error that field earns.
func TestEachProtocolErrorIsTheOneTheSpecificationNames(t *testing.T) {
	valid := func() map[string]any {
		return map[string]any{"jsonrpc": "2.0", "id": 7, "method": "tools/call",
			"params": map[string]any{"name": "lookup_widget", "arguments": map[string]any{"id": "w-1"}}}
	}
	h := newHarness(t)
	s := h.open("run-errors")
	good, _, raw := s.post(mustJSON(t, valid()), nil)
	if good != http.StatusOK || !strings.Contains(string(raw), `"isError":false`) {
		t.Fatalf("the unbroken request must succeed: %d %s", good, raw)
	}
	tests := []struct {
		field  string
		break_ func(m map[string]any)
		status int
		code   int
	}{
		{"params.name is an unknown tool", func(m map[string]any) { m["params"].(map[string]any)["name"] = "no_such_tool" }, 200, codeInvalidParams},
		{"params.name is missing", func(m map[string]any) { delete(m["params"].(map[string]any), "name") }, 200, codeInvalidParams},
		{"params is not an object", func(m map[string]any) { m["params"] = "oops" }, 200, codeInvalidParams},
		{"method is unknown", func(m map[string]any) { m["method"] = "tools/nope" }, 200, codeMethodNotFound},
		{"jsonrpc is not 2.0", func(m map[string]any) { m["jsonrpc"] = "1.0" }, 400, codeInvalidRequest},
		{"id is null", func(m map[string]any) { m["id"] = nil }, 400, codeInvalidRequest},
		{"id is an object", func(m map[string]any) { m["id"] = map[string]any{} }, 400, codeInvalidRequest},
	}
	for _, tc := range tests {
		t.Run(tc.field, func(t *testing.T) {
			m := valid()
			tc.break_(m)
			status, _, body := s.post(mustJSON(t, m), nil)
			var rep rpcReply
			if err := json.Unmarshal(body, &rep); err != nil || rep.Error == nil {
				t.Fatalf("HTTP %d body %q: want a JSON-RPC error", status, body)
			}
			if status != tc.status || rep.Error.Code != tc.code {
				t.Errorf("HTTP %d code %d, want HTTP %d code %d (%s)", status, rep.Error.Code, tc.status, tc.code, rep.Error.Message)
			}
		})
	}
	t.Run("body is not JSON", func(t *testing.T) {
		status, _, body := s.post(`{"jsonrpc":"2.0","id":7,"method":"tools/call"`, nil)
		var rep rpcReply
		_ = json.Unmarshal(body, &rep)
		if status != 400 || rep.Error == nil || rep.Error.Code != codeParseError || string(rep.ID) != "null" {
			t.Errorf("HTTP %d %s, want 400 parse error with a null id", status, body)
		}
	})
	t.Run("body is a batch", func(t *testing.T) {
		status, _, body := s.post(`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, nil)
		var rep rpcReply
		_ = json.Unmarshal(body, &rep)
		if status != 400 || rep.Error == nil || rep.Error.Code != codeInvalidRequest {
			t.Errorf("HTTP %d %s, want 400 invalid request", status, body)
		}
	})
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestUnknownToolErrorNamesTheTool(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-unknown")
	rep := s.callTool("no_such_tool", nil)
	if rep.Error == nil || rep.Error.Code != codeInvalidParams || rep.Error.Message != "Unknown tool: no_such_tool" {
		t.Fatalf("unknown tool answered %+v, want -32602 'Unknown tool: no_such_tool'", rep.Error)
	}
}

func TestResourcesListAndRead(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-resources")
	list := s.call("resources/list", nil)
	resources, _ := list.Result["resources"].([]any)
	if len(resources) != 1 || resources[0].(map[string]any)["uri"] != "mock://docs/handbook" {
		t.Fatalf("resources/list = %v", list.Result)
	}
	read := s.call("resources/read", map[string]any{"uri": "mock://docs/handbook"})
	contents, _ := read.Result["contents"].([]any)
	if len(contents) != 1 || contents[0].(map[string]any)["text"] != "Welcome to the fictional handbook." {
		t.Fatalf("resources/read = %v", read.Result)
	}
	t.Run("uri is unknown", func(t *testing.T) {
		rep := s.call("resources/read", map[string]any{"uri": "mock://docs/missing"})
		if rep.Error == nil || rep.Error.Code != codeResourceNotFound {
			t.Errorf("unknown resource answered %+v, want %d", rep.Error, codeResourceNotFound)
		}
	})
	t.Run("uri is missing", func(t *testing.T) {
		rep := s.call("resources/read", map[string]any{})
		if rep.Error == nil || rep.Error.Code != codeInvalidParams {
			t.Errorf("resources/read without uri answered %+v, want %d", rep.Error, codeInvalidParams)
		}
	})
}

func TestPromptsListAndGet(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-prompts")
	list := s.call("prompts/list", nil)
	prompts, _ := list.Result["prompts"].([]any)
	if len(prompts) != 1 || prompts[0].(map[string]any)["name"] != "greet" {
		t.Fatalf("prompts/list = %v", list.Result)
	}
	got := s.call("prompts/get", map[string]any{"name": "greet", "arguments": map[string]any{"who": "Ada"}})
	messages, _ := got.Result["messages"].([]any)
	if len(messages) != 1 {
		t.Fatalf("prompts/get = %v", got)
	}
	content := messages[0].(map[string]any)["content"].(map[string]any)
	if content["text"] != "Say hello to Ada." {
		t.Errorf("prompt text = %v, want the argument substituted", content["text"])
	}
	t.Run("name is unknown", func(t *testing.T) {
		if rep := s.call("prompts/get", map[string]any{"name": "nope"}); rep.Error == nil || rep.Error.Code != codeInvalidParams {
			t.Errorf("unknown prompt answered %+v", rep.Error)
		}
	})
	t.Run("required argument is missing", func(t *testing.T) {
		if rep := s.call("prompts/get", map[string]any{"name": "greet", "arguments": map[string]any{}}); rep.Error == nil || rep.Error.Code != codeInvalidParams {
			t.Errorf("missing argument answered %+v", rep.Error)
		}
	})
}

func TestTransportRefusalsNeverReachJSONRPC(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-transport")
	base := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	if status, _, _ := s.post(base, nil); status != 200 {
		t.Fatalf("the unbroken request must succeed, got %d", status)
	}
	t.Run("origin is not loopback", func(t *testing.T) {
		if status, _, _ := s.post(base, map[string]string{"Origin": "https://example.invalid"}); status != http.StatusForbidden {
			t.Errorf("foreign Origin: HTTP %d, want 403", status)
		}
	})
	t.Run("protocol version header is unsupported", func(t *testing.T) {
		if status, _, _ := s.post(base, map[string]string{"MCP-Protocol-Version": "1999-01-01"}); status != http.StatusBadRequest {
			t.Errorf("unsupported MCP-Protocol-Version: HTTP %d, want 400", status)
		}
	})
	t.Run("loopback origin and supported version are accepted", func(t *testing.T) {
		if status, _, _ := s.post(base, map[string]string{"Origin": "http://localhost:3000", "MCP-Protocol-Version": protocolLatest}); status != 200 {
			t.Errorf("HTTP %d, want 200", status)
		}
	})
	t.Run("method is GET", func(t *testing.T) {
		resp, err := http.Get("http://" + s.addr + endpointPath)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != "POST" {
			t.Errorf("GET: HTTP %d Allow %q, want 405 POST", resp.StatusCode, resp.Header.Get("Allow"))
		}
	})
	t.Run("path is not the endpoint", func(t *testing.T) {
		resp, err := http.Post("http://"+s.addr+"/other", "application/json", strings.NewReader(base))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("other path: HTTP %d, want 404", resp.StatusCode)
		}
	})
}

// TestTheSuitesProbeShapeIsServed pins the master's claim from the other side: the
// conformance suite appends "\nmarker=<text>" to its probe body and sends neither
// Accept nor Content-Type. A server that read the whole body as JSON would answer 400.
func TestTheSuitesProbeShapeIsServed(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-probe")
	status, _, body := s.post(probeBody+"\nmarker=abc123", nil)
	var rep rpcReply
	if err := json.Unmarshal(body, &rep); err != nil || status != 200 || rep.Error != nil {
		t.Fatalf("probe with a trailing marker: HTTP %d %s, want a 200 JSON-RPC result", status, body)
	}
	if strings.Contains(h.allRaw(), "abc123") {
		t.Errorf("the probe's marker text reached an event")
	}
}

func TestEventsNameTheCallAndCorrelate(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-events")
	const trace = "0af7651916cd43dd8448eb211c80319c"
	body := mustJSON(t, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "lookup_widget", "arguments": map[string]any{"id": "w-1"}}})
	if status, _, _ := s.post(body, map[string]string{"traceparent": "00-" + trace + "-b7ad6b7169203331-01"}); status != 200 {
		t.Fatalf("call: HTTP %d", status)
	}
	rcv := h.await("request.received for tools/call", func(ev map[string]any) bool {
		return ev["kind"] == "request.received" && ev["run_id"] == "run-events"
	})
	fields := rcv["payload"].(map[string]any)["fields"].(map[string]any)
	if fields["method"] != "tools/call" || fields["tool"] != "lookup_widget" {
		t.Errorf("payload fields = %v, want method tools/call and tool lookup_widget", fields)
	}
	if _, leaked := fields["arguments"]; leaked || len(fields) != 3 {
		t.Errorf("payload carries more than the safe fields: %v", fields)
	}
	if rcv["correlation_id"] != trace || rcv["correlation_source"] != "traceparent" {
		t.Errorf("correlation = %v %v, want the traceparent's trace-id", rcv["correlation_id"], rcv["correlation_source"])
	}
	sent := h.await("response.sent", func(ev map[string]any) bool {
		return ev["kind"] == "response.sent" && ev["run_id"] == "run-events" && ev["correlation_id"] == trace
	})
	if sent["outcome"] != "ok" {
		t.Errorf("response.sent outcome = %v, want ok", sent["outcome"])
	}
	s.post(probeBody, nil)
	gen := h.await("a generated correlation", func(ev map[string]any) bool {
		return ev["kind"] == "request.received" && ev["run_id"] == "run-events" && ev["correlation_source"] == "generated"
	})
	if id, _ := gen["correlation_id"].(string); len(id) != 32 || id == trace {
		t.Errorf("generated correlation_id = %q", id)
	}
}

func TestBaggageForAnotherRunIsServedAndRecorded(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-baggage")
	if status, _, _ := s.post(probeBody, map[string]string{"baggage": "mocks.run=run-other"}); status != 200 {
		t.Fatalf("HTTP %d, want the call served", status)
	}
	ev := h.await("scope.mismatch", kindOf("scope.mismatch"))
	if ev["run_id"] != "run-baggage" || !strings.Contains(ev["summary"].(string), "run-other") {
		t.Errorf("scope.mismatch = %v", ev)
	}
}

func TestInvalidMethodNamesNeverEnterAnEvent(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-names")
	s.post(`{"jsonrpc":"2.0","id":1,"method":"s3cret value with spaces"}`, nil)
	ev := h.await("request.received", func(ev map[string]any) bool {
		return ev["kind"] == "request.received" && ev["run_id"] == "run-names"
	})
	if fields := ev["payload"].(map[string]any)["fields"].(map[string]any); fields["method"] != unknown {
		t.Errorf("method field = %v, want (unknown)", fields["method"])
	}
	if strings.Contains(h.allRaw(), "s3cret") || strings.Contains(h.logs.String(), "s3cret") {
		t.Error("a caller-chosen method name reached an event or the log")
	}
}
