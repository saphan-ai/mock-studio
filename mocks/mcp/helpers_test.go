package mcpmock

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

const waitFor = 5 * time.Second

// syncBuffer is a log sink the mock writes and the test reads.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func logPrinter(w io.Writer) *log.Logger { return log.New(w, "", 0) }

// harness is a running mock, its captured log, and every event it published.
type harness struct {
	t    *testing.T
	m    *Mock
	logs *syncBuffer

	mu     sync.Mutex
	events []map[string]any
	raw    []string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	logs := &syncBuffer{}
	m, err := Start(Config{ControlAddr: "127.0.0.1:0", Logger: log.New(logs, "", 0)})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(m.Close)
	h := &harness{t: t, m: m, logs: logs}
	h.subscribe()
	return h
}

// subscribe follows the control event stream; it returns once the stream is open.
func (h *harness) subscribe() {
	resp, err := http.Get(h.m.ControlURL() + controlBase + "/events")
	if err != nil {
		h.t.Fatalf("GET events: %v", err)
	}
	br := bufio.NewReader(resp.Body)
	if line, err := br.ReadString('\n'); err != nil || !strings.HasPrefix(line, ":") {
		h.t.Fatalf("event stream did not open with a comment line: %q %v", line, err)
	}
	h.t.Cleanup(func() { _ = resp.Body.Close() })
	go func() {
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			data, ok := strings.CutPrefix(line, "data: ")
			if !ok {
				continue
			}
			var ev map[string]any
			if json.Unmarshal([]byte(data), &ev) != nil {
				continue
			}
			h.mu.Lock()
			h.events = append(h.events, ev)
			h.raw = append(h.raw, strings.TrimSpace(data))
			h.mu.Unlock()
		}
	}()
}

// await waits for an event satisfying pred, and returns it.
func (h *harness) await(what string, pred func(map[string]any) bool) map[string]any {
	h.t.Helper()
	deadline := time.Now().Add(waitFor)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		for _, ev := range h.events {
			if pred(ev) {
				h.mu.Unlock()
				return ev
			}
		}
		h.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	h.t.Fatalf("no event arrived within %s: %s", waitFor, what)
	return nil
}

func kindOf(kind string) func(map[string]any) bool {
	return func(ev map[string]any) bool { return ev["kind"] == kind }
}

// allRaw is every event received so far, as the JSON lines the stream carried.
func (h *harness) allRaw() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.raw, "\n")
}

func (h *harness) control(method, path string, body any) (int, map[string]any) {
	h.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			h.t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, h.m.ControlURL()+controlBase+path, rd)
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	var doc map[string]any
	_ = json.Unmarshal(raw, &doc) // a 204 has no body
	return resp.StatusCode, doc
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().(*net.TCPAddr).Port
}

// scopeHandle is one open scope.
type scopeHandle struct {
	h     *harness
	runID string
	addr  string
}

func (h *harness) open(runID string) *scopeHandle {
	h.t.Helper()
	port := freePort(h.t)
	status, doc := h.control("POST", "/scopes", map[string]any{"run_id": runID, "listener": map[string]any{"protocol": "http", "host": "127.0.0.1", "port": port}})
	if status != http.StatusCreated {
		h.t.Fatalf("open %s: status %d %v", runID, status, doc)
	}
	return &scopeHandle{h: h, runID: runID, addr: fmt.Sprintf("127.0.0.1:%d", port)}
}

// set puts settings and fails the test unless they are accepted.
func (s *scopeHandle) set(settings map[string]any) {
	s.h.t.Helper()
	if status, doc := s.h.control("PUT", "/scopes/"+s.runID+"/settings", settings); status != http.StatusOK {
		s.h.t.Fatalf("set %v: status %d %v", settings, status, doc)
	}
}

// post sends one body to the MCP endpoint.
func (s *scopeHandle) post(body string, headers map[string]string) (int, http.Header, []byte) {
	s.h.t.Helper()
	req, err := http.NewRequest("POST", "http://"+s.addr+endpointPath, strings.NewReader(body))
	if err != nil {
		s.h.t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.h.t.Fatalf("POST %s: %v", body, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, raw
}

// rpcReply is a decoded JSON-RPC response.
type rpcReply struct {
	ID     json.RawMessage `json:"id"`
	Result map[string]any  `json:"result"`
	Error  *rpcError       `json:"error"`
}

// call sends one JSON-RPC request and decodes the answer; the HTTP status must be 200.
func (s *scopeHandle) call(method string, params any) rpcReply {
	s.h.t.Helper()
	status, rep := s.callStatus(method, params)
	if status != http.StatusOK {
		s.h.t.Fatalf("%s: HTTP %d, want 200", method, status)
	}
	return rep
}

func (s *scopeHandle) callStatus(method string, params any) (int, rpcReply) {
	s.h.t.Helper()
	msg := map[string]any{"jsonrpc": "2.0", "id": 7, "method": method}
	if params != nil {
		msg["params"] = params
	}
	b, err := json.Marshal(msg)
	if err != nil {
		s.h.t.Fatal(err)
	}
	status, _, raw := s.post(string(b), nil)
	var rep rpcReply
	if err := json.Unmarshal(raw, &rep); err != nil {
		s.h.t.Fatalf("%s: answer is not JSON-RPC: %q", method, raw)
	}
	return status, rep
}

func (s *scopeHandle) callTool(name string, args map[string]any) rpcReply {
	s.h.t.Helper()
	p := map[string]any{"name": name}
	if args != nil {
		p["arguments"] = args
	}
	return s.call("tools/call", p)
}

// toolsDoc renders a tools setting.
func toolsDoc(t *testing.T, tools ...map[string]any) string {
	t.Helper()
	b, err := json.Marshal(tools)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
