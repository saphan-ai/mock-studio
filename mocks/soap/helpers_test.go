package soapmock

import (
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
)

type jm = map[string]any

// The two envelope namespaces and the bundled WSDL's target namespace, written out in full so a
// test fails when the mock drifts from them.
const (
	ns11    = "http://schemas.xmlsoap.org/soap/envelope/"
	ns12    = "http://www.w3.org/2003/05/soap-envelope"
	nsSvc   = "urn:example:charge:v1"
	ctype11 = "text/xml; charset=utf-8"
	ctype12 = "application/soap+xml; charset=utf-8"
)

// syncBuf is a log sink safe for the mock's concurrent writers.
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

// env is one running mock with one open scope and a subscriber on its events.
type env struct {
	t      *testing.T
	m      *Mock
	logs   *syncBuf
	sub    *subscriber
	runID  string
	base   string // http://host:port of the scope's listener
	client *http.Client
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("no loopback socket: %v", err)
	}
	defer func() { _ = ln.Close() }() // only the port number is wanted
	return ln.Addr().(*net.TCPAddr).Port
}

func startMock(t *testing.T, wsdl []byte) (*Mock, *syncBuf) {
	t.Helper()
	logs := &syncBuf{}
	m, err := Start(Config{ControlAddr: "127.0.0.1:0", Logger: log.New(logs, "", 0), WSDL: wsdl})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(m.Close)
	return m, logs
}

// newEnv starts the mock on the bundled WSDL and opens one scope.
func newEnv(t *testing.T) *env { return newEnvWSDL(t, nil) }

func newEnvWSDL(t *testing.T, wsdl []byte) *env {
	t.Helper()
	m, logs := startMock(t, wsdl)
	e := &env{t: t, m: m, logs: logs, client: &http.Client{}}
	e.runID = "run-" + randomHex(3)
	e.open(e.runID)
	e.sub = m.subscribe(e.runID)
	return e
}

func (e *env) open(runID string) string {
	e.t.Helper()
	port := freePort(e.t)
	st, _, body := e.control("POST", "/scopes", jm{"run_id": runID, "listener": jm{"protocol": "http", "host": "127.0.0.1", "port": port}})
	if st != http.StatusCreated {
		e.t.Fatalf("open scope %s: %d %v", runID, st, body)
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	if e.base == "" {
		e.base = base
	}
	return base
}

// control calls the control surface with a JSON body and decodes a JSON answer.
func (e *env) control(method, path string, body any) (int, http.Header, jm) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, e.m.ControlURL()+controlBase+path, rd)
	if err != nil {
		e.t.Fatal(err)
	}
	st, h, raw := e.roundTrip(req)
	var out jm
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out) // a non-JSON body leaves out nil, which the assertions then notice
	}
	return st, h, out
}

// post sends a SOAP call to the first scope's listener and returns status, headers and body text.
func (e *env) post(path, contentType, action, body string) (int, http.Header, string) {
	e.t.Helper()
	req, err := http.NewRequest("POST", e.base+path, strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if action != "" {
		req.Header.Set("SOAPAction", action)
	}
	st, h, raw := e.roundTrip(req)
	return st, h, string(raw)
}

func (e *env) get(path string) (int, http.Header, string) {
	e.t.Helper()
	req, err := http.NewRequest("GET", e.base+path, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	st, h, raw := e.roundTrip(req)
	return st, h, string(raw)
}

func (e *env) roundTrip(req *http.Request) (int, http.Header, []byte) {
	e.t.Helper()
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", req.Method, req.URL, err)
	}
	defer func() { _ = resp.Body.Close() }() // read in full below
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, raw
}

func (e *env) setSettings(body jm) {
	e.t.Helper()
	if st, _, out := e.control("PUT", "/scopes/"+e.runID+"/settings", body); st != http.StatusOK {
		e.t.Fatalf("set %v: %d %v", body, st, out)
	}
}

// events returns every event published since the last call, decoded.
func (e *env) events() []jm {
	var out []jm
	for {
		select {
		case line := <-e.sub.ch:
			var ev jm
			if err := json.Unmarshal(line, &ev); err != nil {
				e.t.Fatalf("event is not JSON: %s", line)
			}
			out = append(out, ev)
		default:
			return out
		}
	}
}

// envelope11 and envelope12 wrap one Body child (and an optional Header) in a SOAP envelope.
func envelope11(header, body string) string {
	return `<?xml version="1.0"?><soapenv:Envelope xmlns:soapenv="` + ns11 + `"><soapenv:Header>` + header + `</soapenv:Header><soapenv:Body>` + body + `</soapenv:Body></soapenv:Envelope>`
}

func envelope12(header, body string) string {
	return `<?xml version="1.0"?><env:Envelope xmlns:env="` + ns12 + `"><env:Header>` + header + `</env:Header><env:Body>` + body + `</env:Body></env:Envelope>`
}

// chargeBody is a Charge request; token is the credential-named element of the request.
func chargeBody(token string) string {
	return `<c:ChargeRequest xmlns:c="` + nsSvc + `"><c:accountRef>acct-example-1</c:accountRef><c:amount>4.50</c:amount>` +
		`<c:currency>EUR</c:currency><c:accessToken>` + token + `</c:accessToken></c:ChargeRequest>`
}
