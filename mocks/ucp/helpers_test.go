package ucpmock

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/saphan-ai/mock-studio/mocks/ucp/ucpmsg"
)

const wait = 3 * time.Second

// fixedNow is the clock the mock stamps acknowledgements with in tests: 17 Nov 2026, 12:34:56 UTC.
var fixedNow = time.Date(2026, time.November, 17, 12, 34, 56, 0, time.UTC)

// syncBuf is a log sink the mock writes and the test reads.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type testMock struct {
	*Mock
	log *syncBuf
	sub *subscriber
}

func startMock(t *testing.T) *testMock { return startMockWith(t, Config{}) }

// startMockWith starts a mock on loopback with the test log and clock, and cfg's other fields.
func startMockWith(t *testing.T, cfg Config) *testMock {
	t.Helper()
	buf := &syncBuf{}
	cfg.ControlAddr, cfg.Log, cfg.Now = "127.0.0.1:0", buf, func() time.Time { return fixedNow }
	m, err := Start(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	tm := &testMock{Mock: m, log: buf}
	tm.sub = m.subscribe("")
	t.Cleanup(func() { m.unsubscribe(tm.sub) })
	return tm
}

// freeAddr is a loopback address nothing listens on at this moment.
func freeAddr(t *testing.T) (host string, port int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }() // only the port number is wanted
	return "127.0.0.1", ln.Addr().(*net.TCPAddr).Port
}

func (m *testMock) control(t *testing.T, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, m.ControlURL()+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Timeout: wait}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }() // read in full below
	raw, _ := io.ReadAll(resp.Body)          // a short read shows up as a decode failure below
	doc := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("%s %s: body %q is not JSON: %v", method, path, raw, err)
		}
	}
	return resp.StatusCode, doc
}

// open opens a scope for runID on a free port and returns its address.
func (m *testMock) open(t *testing.T, runID string) string {
	t.Helper()
	host, port := freeAddr(t)
	status, doc := m.control(t, http.MethodPost, "/_mock/v1/scopes", map[string]any{
		"run_id": runID, "listener": map[string]any{"protocol": "tcp", "host": host, "port": port},
	})
	if status != http.StatusCreated {
		t.Fatalf("open scope: %d %v", status, doc)
	}
	return net.JoinHostPort(host, fmt.Sprint(port))
}

func (m *testMock) set(t *testing.T, runID string, settings map[string]any) (int, map[string]any) {
	t.Helper()
	return m.control(t, http.MethodPut, "/_mock/v1/scopes/"+runID+"/settings", settings)
}

// client is one connection to a scope, speaking frames.
type client struct {
	t  *testing.T
	c  net.Conn
	br *bufio.Reader
}

func dial(t *testing.T, addr string) *client {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, wait)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() }) // the test is over; the peer may be gone already
	return &client{t: t, c: c, br: bufio.NewReader(c)}
}

func (c *client) send(frame []byte) {
	c.t.Helper()
	_ = c.c.SetWriteDeadline(time.Now().Add(wait)) // a failed deadline shows up as a failed write
	if _, err := c.c.Write(frame); err != nil {
		c.t.Fatal(err)
	}
}

// recv reads one frame and decodes it; a checksum fault fails the test, since the mock must pack correctly.
func (c *client) recv() ucpmsg.Message {
	c.t.Helper()
	_ = c.c.SetReadDeadline(time.Now().Add(wait)) // a failed deadline shows up as a failed read
	f, err := ucpmsg.ReadFrame(c.br)
	if err != nil {
		c.t.Fatalf("no frame: %v", err)
	}
	m, err := ucpmsg.Unpack(f)
	if err != nil {
		c.t.Fatalf("the mock sent a frame its own codec refuses: %v (%q)", err, f)
	}
	return m
}

func (c *client) call(m ucpmsg.Message) ucpmsg.Message {
	c.t.Helper()
	c.send(m.Pack())
	return c.recv()
}

// submit builds an operation 51 for text to recipient.
func submit(trn int, recipient, text string) ucpmsg.Message {
	f := make([]string, fieldMsg)
	f[fieldAdC-1], f[fieldOAdC-1] = recipient, probeOriginator
	f[fieldMT-1], f[fieldMsg-1] = mtAlpha, ucpmsg.EncodeText(text)
	return ucpmsg.Message{TRN: trn, Kind: ucpmsg.Operation, Op: ucpmsg.OpSubmit, Fields: f}
}

// session builds an operation 60 that opens a session with password pw.
func session(trn int, pw string) ucpmsg.Message {
	f := make([]string, 12)
	f[0], f[fieldSessionTyp-1], f[fieldPassword-1], f[6] = probeOriginator, "1", ucpmsg.EncodeText(pw), "0100"
	return ucpmsg.Message{TRN: trn, Kind: ucpmsg.Operation, Op: ucpmsg.OpSession, Fields: f}
}

// events are decoded events from the test subscription.
type events []map[string]any

// collect reads the events published for runID until n of them matched kind, or the wait ends.
func (m *testMock) collect(t *testing.T, kinds ...string) events {
	t.Helper()
	var out events
	deadline := time.After(wait)
	for len(kinds) > 0 {
		select {
		case line := <-m.sub.ch:
			var ev map[string]any
			if err := json.Unmarshal(line, &ev); err != nil {
				t.Fatal(err)
			}
			out = append(out, ev)
			if ev["kind"] == kinds[0] {
				kinds = kinds[1:]
			}
		case <-deadline:
			t.Fatalf("events never reached %v; saw %s", kinds, summarize(out))
		}
	}
	return out
}

// drain returns the events already published, and any that arrive in the next quiet moment.
func (m *testMock) drain() events {
	var out events
	for {
		select {
		case line := <-m.sub.ch:
			var ev map[string]any
			if err := json.Unmarshal(line, &ev); err == nil {
				out = append(out, ev)
			}
		case <-time.After(150 * time.Millisecond):
			return out
		}
	}
}

func summarize(evs events) string {
	var parts []string
	for _, e := range evs {
		parts = append(parts, fmt.Sprintf("%v/%v", e["kind"], e["summary"]))
	}
	return strings.Join(parts, "; ")
}

func toJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
