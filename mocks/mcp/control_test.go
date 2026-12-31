package mcpmock

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httputil"
	"os"
	"strings"
	"testing"
)

func TestSettingRefusalsAreTheSpecifiedOnes(t *testing.T) {
	h := newHarness(t)
	h.open("run-settings")
	tests := []struct {
		field    string // the one thing wrong with the request
		body     map[string]any
		status   int
		code     string
		hasAllow bool
	}{
		{"name is not declared", map[string]any{"no_such_setting": 1}, 422, "setting-unknown", true},
		{"http_status is a string", map[string]any{settingHTTPStatus: "503"}, 422, "setting-type-invalid", false},
		{"tool_latency_ms is fractional", map[string]any{settingToolLatency: 1.5}, 422, "setting-type-invalid", false},
		{"tools is not a JSON array", map[string]any{settingTools: "not json"}, 422, "setting-type-invalid", false},
		{"tools holds an unknown field", map[string]any{settingTools: `[{"name":"a_tool","reslt":"typo"}]`}, 422, "setting-type-invalid", false},
		{"tools declares a name twice", map[string]any{settingTools: `[{"name":"a_tool"},{"name":"a_tool"}]`}, 422, "setting-type-invalid", false},
		{"tool error kind is neither result nor rpc", map[string]any{settingTools: `[{"name":"a_tool","error":{"kind":"boom","message":"x"}}]`}, 422, "setting-type-invalid", false},
		{"resources holds a uri with a space", map[string]any{settingResources: `[{"uri":"mock://a b","name":"n","text":"t"}]`}, 422, "setting-type-invalid", false},
		{"prompt message role is invalid", map[string]any{settingPrompts: `[{"name":"p","messages":[{"role":"system","text":"t"}]}]`}, 422, "setting-type-invalid", false},
		{"http_status is above 599", map[string]any{settingHTTPStatus: 600}, 422, "setting-out-of-range", false},
		{"http_status is below 200", map[string]any{settingHTTPStatus: 100}, 422, "setting-out-of-range", false},
		{"tool_latency_ms is above the maximum", map[string]any{settingToolLatency: maxLatencyMS + 1}, 422, "setting-out-of-range", false},
		{"tool_error is not an allowed value", map[string]any{settingToolError: "explode"}, 422, "setting-out-of-range", true},
	}
	for _, tc := range tests {
		t.Run(tc.field, func(t *testing.T) {
			status, doc := h.control("PUT", "/scopes/run-settings/settings", tc.body)
			if status != tc.status || doc["reason_code"] != tc.code {
				t.Fatalf("status %d %v, want %d %s", status, doc, tc.status, tc.code)
			}
			if msg, _ := doc["message"].(string); !strings.Contains(msg, "refused") {
				t.Errorf("the message must say what was refused: %q", msg)
			}
			if _, has := doc["allowed"]; has != tc.hasAllow {
				t.Errorf("allowed present = %v, want %v", has, tc.hasAllow)
			}
		})
	}
	t.Run("a refused entry applies none of the request", func(t *testing.T) {
		status, _ := h.control("PUT", "/scopes/run-settings/settings", map[string]any{settingToolLatency: 5, settingHTTPStatus: 700})
		if status != 422 {
			t.Fatalf("status %d, want 422", status)
		}
		_, doc := h.control("PUT", "/scopes/run-settings/settings", map[string]any{})
		if got := doc["settings"].(map[string]any)[settingToolLatency]; got != float64(0) {
			t.Errorf("tool_latency_ms = %v after a refused request, want the default 0", got)
		}
	})
	t.Run("run is unknown", func(t *testing.T) {
		if status, doc := h.control("PUT", "/scopes/run-nobody/settings", map[string]any{}); status != 404 || doc["reason_code"] != "run-unknown" {
			t.Errorf("status %d %v", status, doc)
		}
	})
}

func TestScopeRefusals(t *testing.T) {
	h := newHarness(t)
	h.open("run-first")
	listener := func(protocol, host string, port int) map[string]any {
		return map[string]any{"protocol": protocol, "host": host, "port": port}
	}
	tests := []struct {
		field  string
		body   map[string]any
		status int
		code   string
	}{
		{"run_id is not a conforming id", map[string]any{"run_id": "A1", "listener": listener("http", "127.0.0.1", freePort(t))}, 422, "run-id-invalid"},
		{"run_id is already open", map[string]any{"run_id": "run-first", "listener": listener("http", "127.0.0.1", freePort(t))}, 409, "run-already-open"},
		{"listener protocol is tcp", map[string]any{"run_id": "run-tcp", "listener": listener("tcp", "127.0.0.1", freePort(t))}, 422, "listener-protocol-unsupported"},
		{"listener host is not loopback", map[string]any{"run_id": "run-far", "listener": listener("http", "192.0.2.1", freePort(t))}, 409, "listener-unavailable"},
		{"listener port is zero", map[string]any{"run_id": "run-zero", "listener": listener("http", "127.0.0.1", 0)}, 409, "listener-unavailable"},
	}
	for _, tc := range tests {
		t.Run(tc.field, func(t *testing.T) {
			status, doc := h.control("POST", "/scopes", tc.body)
			if status != tc.status || doc["reason_code"] != tc.code {
				t.Errorf("status %d %v, want %d %s", status, doc, tc.status, tc.code)
			}
		})
	}
	t.Run("listener port is taken", func(t *testing.T) {
		s := h.open("run-taken")
		status, doc := h.control("POST", "/scopes", map[string]any{"run_id": "run-other", "listener": listener("http", "127.0.0.1", portOf(t, s.addr))})
		if status != 409 || doc["reason_code"] != "listener-unavailable" {
			t.Errorf("status %d %v", status, doc)
		}
	})
}

func portOf(t *testing.T, addr string) int {
	t.Helper()
	i := strings.LastIndex(addr, ":")
	var port int
	if err := json.Unmarshal([]byte(addr[i+1:]), &port); err != nil {
		t.Fatal(err)
	}
	return port
}

func TestCloseStopsTheListenerAndEmitsScopeClosed(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-close")
	if status, _, _ := s.post(probeBody, nil); status != 200 {
		t.Fatalf("before close: HTTP %d", status)
	}
	if status, _ := h.control("DELETE", "/scopes/run-close", nil); status != http.StatusNoContent {
		t.Fatalf("close: %d, want 204", status)
	}
	if _, err := http.Post("http://"+s.addr+endpointPath, "application/json", strings.NewReader(probeBody)); err == nil {
		t.Error("the listener still answers after the scope was closed")
	}
	h.await("scope.closed", kindOf("scope.closed"))
	if status, doc := h.control("DELETE", "/scopes/run-close", nil); status != 404 || doc["reason_code"] != "run-unknown" {
		t.Errorf("second close: %d %v, want 404 run-unknown", status, doc)
	}
}

func TestScopesKeepTheirSettingsApart(t *testing.T) {
	h := newHarness(t)
	a, b := h.open("run-a1"), h.open("run-b1")
	a.set(map[string]any{settingToolError: toolErrorRPC})
	if rep := a.callTool("lookup_widget", map[string]any{"id": "1"}); rep.Error == nil {
		t.Error("run a1 was set to fail and did not")
	}
	if rep := b.callTool("lookup_widget", map[string]any{"id": "1"}); rep.Error != nil {
		t.Errorf("run b1's call failed because of run a1's setting: %+v", rep.Error)
	}
	h.await("a call recorded under run b1", func(ev map[string]any) bool {
		return ev["kind"] == "request.received" && ev["run_id"] == "run-b1"
	})
}

func TestStartRefusesANonLoopbackControlAddress(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:0", "192.0.2.1:9100", "not-an-address"} {
		if m, err := Start(Config{ControlAddr: addr}); err == nil {
			m.Close()
			t.Errorf("Start(%q) succeeded, want a refusal", addr)
		}
	}
}

func TestManifestFileIsTheGeneratedManifest(t *testing.T) {
	want := Manifest("http://127.0.0.1:9100")
	got, err := os.ReadFile("mocks.manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("mocks.manifest.json differs from `mcp-mock manifest --control 127.0.0.1:9100`; regenerate it")
	}
	if !json.Valid(got) {
		t.Error("mocks.manifest.json is not JSON")
	}
}

func TestEverySettingDefaultSatisfiesItsOwnDeclaration(t *testing.T) {
	for _, d := range settingDefs() {
		v := defaultValues()[d.Name]
		if code, msg, _ := d.check(v); code != "" {
			t.Errorf("default of %s is refused: %s %s", d.Name, code, msg)
		}
	}
	if _, err := buildConfig(defaultValues()); err != nil {
		t.Errorf("defaults do not build: %v", err)
	}
}

// TestNoSecretReachesALogOrAnEvent calls a tool with a known password argument and a
// known bearer token and finds neither anywhere the mock writes.
func TestNoSecretReachesALogOrAnEvent(t *testing.T) {
	const password, token = "hunter2-Zq81", "tok-AbC123xyzSECRET"
	h := newHarness(t)
	s := h.open("run-secrets")
	// This test puts the secrets in argument VALUES and the Authorization header. Secrets in
	// caller-written NAMES (tool, method, argument, baggage, HTTP verb) are names_test.go.
	body := mustJSON(t, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{
		"name": "lookup_widget", "arguments": map[string]any{"id": "w-1", "password": password, "note": "bearer " + token},
	}})
	status, _, _ := s.post(body, map[string]string{"Authorization": "Bearer " + token, "Content-Type": "application/json"})
	if status != 200 {
		t.Fatalf("call: HTTP %d", status)
	}
	h.await("response.sent", kindOf("response.sent"))
	if leaks := findSecrets([]string{password, token}, h.logs.String(), h.allRaw()); len(leaks) > 0 {
		t.Fatalf("secrets reached a log or an event: %v\nlog:\n%s\nevents:\n%s", leaks, h.logs.String(), h.allRaw())
	}
	line := h.logs.String()
	for _, want := range []string{"tool=lookup_widget", "argument_names=[id] undeclared_arguments=2", "authorization=present"} {
		if !strings.Contains(line, want) {
			t.Errorf("the log line must name %q (names only); got:\n%s", want, line)
		}
	}
}

// findSecrets reports which secrets appear in which sink.
func findSecrets(secrets []string, sinks ...string) []string {
	names := []string{"log", "events"}
	var out []string
	for i, sink := range sinks {
		for _, s := range secrets {
			if strings.Contains(sink, s) {
				out = append(out, names[i]+" holds "+s)
			}
		}
	}
	return out
}

// TestTheSecretDetectorCatchesALoggerThatPrintsTheRawRequest is the negative control of
// the test above: a log made the way a careless logger would make it must fail it.
func TestTheSecretDetectorCatchesALoggerThatPrintsTheRawRequest(t *testing.T) {
	const password, token = "hunter2-Zq81", "tok-AbC123xyzSECRET"
	req, err := http.NewRequest("POST", "http://127.0.0.1/mcp", strings.NewReader(`{"params":{"arguments":{"password":"`+password+`"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	dump, err := httputil.DumpRequest(req, true)
	if err != nil {
		t.Fatal(err)
	}
	if leaks := findSecrets([]string{password, token}, string(dump), ""); len(leaks) != 2 {
		t.Fatalf("a raw request dump held both secrets but the detector found %v", leaks)
	}
	if leaks := findSecrets([]string{password, token}, "call run=r tool=t argument_names=[password] authorization=present", ""); len(leaks) != 0 {
		t.Fatalf("a names-only line is clean but the detector reported %v", leaks)
	}
}
