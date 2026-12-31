package mcpmock

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

const nameSecret = "tok-AbC123xyzSECRET"

// secretNeverWritten sends one request with the secret in one caller-written position, and fails
// the test when it is found in the log or in any event.
func secretNeverWritten(t *testing.T, send func(s *scopeHandle)) {
	t.Helper()
	h := newHarness(t)
	s := h.open("run-names")
	send(s)
	h.await("response.sent", kindOf("response.sent"))
	if leaks := findSecrets([]string{nameSecret}, h.logs.String(), h.allRaw()); len(leaks) > 0 {
		t.Fatalf("a name the caller wrote reached a sink: %v\nlog:\n%s\nevents:\n%s", leaks, h.logs.String(), h.allRaw())
	}
}

func TestAnUndeclaredToolNameIsNeverWritten(t *testing.T) {
	secretNeverWritten(t, func(s *scopeHandle) {
		rep := s.callTool(nameSecret, map[string]any{"id": "w-1"})
		if rep.Error == nil || rep.Error.Code != codeInvalidParams {
			t.Errorf("an unknown tool must answer -32602, got %+v", rep)
		}
	})
}

func TestAnUnknownMethodNameIsNeverWritten(t *testing.T) {
	secretNeverWritten(t, func(s *scopeHandle) {
		rep := s.call(nameSecret, nil)
		if rep.Error == nil || rep.Error.Code != codeMethodNotFound {
			t.Errorf("an unknown method must answer -32601, got %+v", rep)
		}
	})
}

func TestAnUnknownNotificationMethodIsNeverWritten(t *testing.T) {
	secretNeverWritten(t, func(s *scopeHandle) {
		status, _, _ := s.post(`{"jsonrpc":"2.0","method":"`+nameSecret+`"}`, nil)
		if status != http.StatusAccepted {
			t.Errorf("a notification answers 202, got %d", status)
		}
	})
}

func TestAnUndeclaredArgumentNameIsNeverWritten(t *testing.T) {
	secretNeverWritten(t, func(s *scopeHandle) {
		rep := s.callTool("lookup_widget", map[string]any{"id": "w-1", nameSecret: "x"})
		if rep.Error != nil {
			t.Errorf("the declared tool still answers its result, got %+v", rep.Error)
		}
	})
}

func TestAnArgumentOfAnUndeclaredToolIsNeverWritten(t *testing.T) {
	secretNeverWritten(t, func(s *scopeHandle) {
		s.callTool("no_such_tool", map[string]any{nameSecret: "x"})
	})
}

func TestABaggageRunIsNeverWritten(t *testing.T) {
	secretNeverWritten(t, func(s *scopeHandle) {
		s.post(`{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{"baggage": "mocks.run=" + nameSecret})
	})
}

func TestAnHTTPMethodNameIsNeverWritten(t *testing.T) {
	secretNeverWritten(t, func(s *scopeHandle) {
		req, err := http.NewRequest(nameSecret, "http://"+s.addr+endpointPath, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	})
}

// A declared name still shows: the allow-list must not blank what the scope declares.
func TestDeclaredNamesStillShowInTheLogAndEvents(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-declared")
	s.callTool("lookup_widget", map[string]any{"id": "w-1", "extra": 1})
	h.await("response.sent", kindOf("response.sent"))
	log := h.logs.String()
	for _, want := range []string{"method=tools/call", "tool=lookup_widget", "argument_names=[id]", "undeclared_arguments=1"} {
		if !strings.Contains(log, want) {
			t.Errorf("the log must carry %q, got:\n%s", want, log)
		}
	}
	if raw := h.allRaw(); !strings.Contains(raw, `"tool":"lookup_widget"`) || !strings.Contains(raw, `"method":"tools/call"`) {
		t.Errorf("the event must name the declared method and tool:\n%s", raw)
	}
}

func TestMemberNamesAreMatchedByTheirExactKeys(t *testing.T) {
	for _, body := range []string{
		`{"jsonrpc":"2.0","id":1,"METHOD":"ping"}`,
		`{"JSONRPC":"2.0","id":1,"method":"ping"}`,
	} {
		in := parseMessage([]byte(body))
		if in.kind != kindInvalid || in.err == nil || in.err.Code != codeInvalidRequest {
			t.Errorf("%s: want an invalid request, got kind=%s", body, in.kind)
		}
	}
	if in := parseMessage([]byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)); in.kind != kindRequest {
		t.Errorf("an exact-key request must still parse, got %s", in.kind)
	}
}

func TestOnlyTheRevisionTheMockServesIsNegotiated(t *testing.T) {
	h := newHarness(t)
	s := h.open("run-version")
	for _, asked := range []string{"2025-03-26", "2024-11-05", "1999-01-01", protocolLatest} {
		rep := s.call("initialize", map[string]any{"protocolVersion": asked})
		if got := rep.Result["protocolVersion"]; got != protocolLatest {
			t.Errorf("initialize asked %s: answered %v, want %s", asked, got, protocolLatest)
		}
	}
	// A single request, not a batch: a batch is refused on its own, so it
	// cannot show that the header alone is refused.
	status, _, _ := s.post(`{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{"MCP-Protocol-Version": "2025-03-26"})
	if status != http.StatusBadRequest {
		t.Errorf("a header naming a revision the mock does not serve is HTTP 400, got %d", status)
	}
	status, _, _ = s.post(`{"jsonrpc":"2.0","id":2,"method":"ping"}`, map[string]string{"MCP-Protocol-Version": protocolLatest})
	if status != http.StatusOK {
		t.Errorf("the same request under the served revision is HTTP 200, got %d", status)
	}
}

// Two updates at once must both land: the merge and the install are one step.
func TestConcurrentSettingsUpdatesAreNotLost(t *testing.T) {
	for round := 0; round < 200; round++ {
		s := newScope("run-race", func(string, string, string, map[string]any) {}, nil)
		var wg sync.WaitGroup
		updates := []map[string]any{{"tool_error": "result"}, {"tool_latency_ms": float64(5)}, {"http_status": float64(200)}}
		for _, u := range updates {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := s.apply(u); err != nil {
					t.Errorf("apply %v: %v", u, err)
				}
			}()
		}
		wg.Wait()
		got := s.snapshot()
		for _, u := range updates {
			for k, v := range u {
				if got[k] != v {
					t.Fatalf("round %d: update of %s lost (have %v, want %v)", round, k, got[k], v)
				}
			}
		}
	}
}

// endless yields bytes with no newline, and counts how many were taken.
type endless struct {
	mu   sync.Mutex
	took int
}

func (e *endless) Read(p []byte) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := range p {
		p[i] = 'a'
	}
	e.took += len(p)
	return len(p), nil
}

func TestStdioStopsReadingAtTheLimitOfALineWithoutANewline(t *testing.T) {
	src := &endless{}
	err := ServeStdio(src, io.Discard, io.Discard, nil, nil)
	if err == nil {
		t.Fatal("an endless line must be refused")
	}
	src.mu.Lock()
	took := src.took
	src.mu.Unlock()
	if took > maxBody+(128<<10) {
		t.Errorf("read %d bytes of a line before refusing it; the limit is %d", took, maxBody)
	}
}

func TestStdioStillServesALongLineUnderTheLimit(t *testing.T) {
	var out bytes.Buffer
	pad := strings.Repeat("x", 200<<10)
	line, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping", "pad": pad})
	if err := ServeStdio(bytes.NewReader(append(line, '\n')), &out, io.Discard, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"result":{}`) {
		t.Errorf("a line under the limit must be served, got %q", out.String())
	}
}
