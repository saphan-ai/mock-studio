package soapmock

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	shutdownGrace = 2 * time.Second
	maxBody       = 1 << 20

	// insufficientBalance is the name of the fault, declared in a WSDL operation, that the
	// insufficient_balance setting makes the mock return.
	insufficientBalance = "InsufficientBalance"

	// placeholderHost is the host the bundled WSDL's service ports carry; the mock rewrites it to
	// the address the run's listener is on when it serves the document.
	placeholderHost = "http://example.invalid"
)

var (
	traceparentPattern = regexp.MustCompile(`^00-([0-9a-f]{32})-[0-9a-f]{16}-[0-9a-f]{2}$`)
	allZeroTraceID     = strings.Repeat("0", 32)
)

// scope is one run's listener and settings. Nothing is shared between scopes.
type scope struct {
	m        *Mock
	runID    string
	listener listenerSpec

	mu       sync.Mutex // settings
	settings map[string]any

	ln   net.Listener
	srv  *http.Server
	done chan struct{}
}

func newScope(m *Mock, runID string, l listenerSpec) *scope {
	s := &scope{m: m, runID: runID, listener: l, done: make(chan struct{})}
	s.resetSettings()
	return s
}

func (s *scope) addr() string {
	return net.JoinHostPort(s.listener.Host, strconv.Itoa(s.listener.Port))
}

func (s *scope) start() error {
	ln, err := net.Listen("tcp", s.addr())
	if err != nil {
		return err
	}
	s.ln = ln
	s.srv = &http.Server{Handler: http.HandlerFunc(s.serveHTTP), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = s.srv.Serve(ln) }() // returns on Shutdown; that error is the stop signal
	return nil
}

func (s *scope) stop() {
	select {
	case <-s.done:
		return
	default:
		close(s.done)
	}
	if s.srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
		defer cancel()
		_ = s.srv.Shutdown(ctx) // a connection that outlives the grace period is closed below
		_ = s.srv.Close()
	}
}

func (s *scope) resetSettings() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings = map[string]any{}
	for _, d := range s.m.declared {
		s.settings[d.Name] = d.Default
	}
}

func (s *scope) apply(body map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range body {
		s.settings[k] = v
	}
}

func (s *scope) snapshot() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]any, len(s.settings))
	for k, v := range s.settings {
		out[k] = v
	}
	return out
}

func (s *scope) intSetting(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, _ := s.settings[name].(float64)
	return int(f)
}

func (s *scope) boolSetting(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := s.settings[name].(bool)
	return b
}

// correlation resolves the correlation id of one call from its traceparent header.
func correlation(r *http.Request) (id, source string) {
	if match := traceparentPattern.FindStringSubmatch(r.Header.Get("traceparent")); match != nil && match[1] != allZeroTraceID {
		return match[1], "traceparent"
	}
	return randomHex(idBytes), "generated"
}

func baggageRun(r *http.Request) string {
	for _, member := range strings.Split(r.Header.Get("baggage"), ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(member), "=")
		if ok && k == "mocks.run" {
			return v
		}
	}
	return ""
}

func merge(a, b map[string]any) map[string]any {
	out := make(map[string]any, len(a)+len(b))
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

// soapAction reads the action a call names: the SOAPAction header of SOAP 1.1, or the action
// parameter of a SOAP 1.2 Content-Type. Surrounding quotes are dropped.
func soapAction(r *http.Request) string {
	if a := strings.Trim(strings.TrimSpace(r.Header.Get("SOAPAction")), `"`); a != "" {
		return a
	}
	for _, part := range strings.Split(r.Header.Get("Content-Type"), ";")[1:] {
		if k, v, ok := strings.Cut(strings.TrimSpace(part), "="); ok && strings.EqualFold(k, "action") {
			return strings.Trim(v, `"`)
		}
	}
	return ""
}

// serveHTTP is every call on the scope's listener: record it, apply the scenario settings,
// answer it, record the answer. The run is the listener's; nothing in the call can change it.
func (s *scope) serveHTTP(w http.ResponseWriter, r *http.Request) {
	start := s.m.now()
	corr, source := correlation(r)
	common := map[string]any{"correlation_id": corr, "correlation_source": source}
	if other := baggageRun(r); other != "" && other != s.runID {
		s.m.publish(s.runID, "scope.mismatch", "internal",
			fmt.Sprintf("call on run %s endpoint carried baggage for run %s", s.runID, other), common)
	}

	var rep *reply
	var fault string
	switch r.Method {
	case http.MethodGet:
		s.m.publish(s.runID, "request.received", "inbound", r.Method+" "+r.URL.Path, merge(common, map[string]any{"payload": requestPayload(r, nil, nil)}))
		rep = s.serveWSDL(r)
	case http.MethodPost:
		body, _ := io.ReadAll(io.LimitReader(r.Body, maxBody)) // an unreadable body is treated as empty
		rep, fault = s.serveSOAP(r, body, common)
	default:
		s.m.publish(s.runID, "request.received", "inbound", r.Method+" "+r.URL.Path, merge(common, map[string]any{"payload": requestPayload(r, nil, nil)}))
		rep = &reply{status: http.StatusMethodNotAllowed, contentType: "text/plain; charset=utf-8", body: []byte("This SOAP endpoint answers POST for calls and GET for its WSDL; use one of them.\n")}
	}

	outcome := "ok"
	switch {
	case fault != "":
		outcome = "fault"
	case rep.status >= 400:
		outcome = "refused"
	}
	out := merge(common, map[string]any{"latency_ms": int(s.m.now().Sub(start).Milliseconds()), "outcome": outcome})
	if fault != "" {
		out["fault"] = fault
	}
	s.m.publish(s.runID, "response.sent", "outbound", fmt.Sprintf("response %d", rep.status), out)
	s.m.log.Printf("soap run=%s %s %s -> %d corr=%s", s.runID, r.Method, r.URL.Path, rep.status, corr)
	rep.write(w)
}

// serveWSDL answers GET: the WSDL, with its service addresses pointed at this listener.
func (s *scope) serveWSDL(r *http.Request) *reply {
	_, asked := r.URL.Query()["wsdl"]
	if !asked && r.URL.Path != "/" && r.URL.Path != "/soap" {
		return &reply{status: http.StatusNotFound, contentType: "text/plain; charset=utf-8", body: []byte("Nothing is served at this path; GET /?wsdl returns the WSDL and POST sends a SOAP call.\n")}
	}
	doc := strings.ReplaceAll(string(s.m.svc.raw), placeholderHost, "http://"+s.addr())
	return &reply{status: http.StatusOK, contentType: "text/xml; charset=utf-8", body: []byte(doc)}
}

// serveSOAP answers one POST: parse the envelope, route it, apply the scenario settings, answer
// from the WSDL's example messages. It returns the setting name when a setting caused the outcome.
func (s *scope) serveSOAP(r *http.Request, body []byte, common map[string]any) (*reply, string) {
	req, perr := parseEnvelope(body)
	var op *operation
	if perr == nil {
		op = s.m.svc.route(req.body, soapAction(r))
	}
	s.m.publish(s.runID, "request.received", "inbound", r.Method+" "+r.URL.Path, merge(common, map[string]any{"payload": requestPayload(r, req, op)}))

	switch {
	case perr != nil && req.version == vUnknown && len(body) > 0 && strings.Contains(perr.Error(), "is not a SOAP"):
		return versionMismatch(perr.Error() + "; send a SOAP 1.1 or SOAP 1.2 envelope."), ""
	case perr != nil:
		return faultReply(req.version, http.StatusInternalServerError, "Client", "The request is not a usable SOAP envelope ("+perr.Error()+"); send a well-formed one.", "", "", ""), ""
	case req.version == v11 && !s.m.svc.V11, req.version == v12 && !s.m.svc.V12:
		return faultReply(req.version, http.StatusInternalServerError, "Client", fmt.Sprintf("The WSDL has no SOAP %s binding; send the other version.", req.version), "", "", ""), ""
	case op == nil:
		return faultReply(req.version, http.StatusInternalServerError, "Client", fmt.Sprintf("No operation matches the body element %q or the SOAPAction %q; the WSDL declares %s.", req.body.local, soapAction(r), strings.Join(s.m.svc.operationNames(), ", ")), "", "", ""), ""
	}

	setting := ""
	if ms := s.intSetting("latency_ms"); ms > 0 {
		setting = "latency_ms" // a delayed answer is a faulted one even when it then succeeds
		s.injected(common, "latency_ms", fmt.Sprintf("delaying the answer by %d ms", ms))
		t := time.NewTimer(time.Duration(ms) * time.Millisecond)
		select {
		case <-t.C:
		case <-r.Context().Done():
		case <-s.done:
		}
		t.Stop()
	}
	if s.boolSetting("insufficient_balance") {
		if f := op.fault(insufficientBalance); f != nil {
			s.injected(common, "insufficient_balance", fmt.Sprintf("answering the %s fault of operation %s", f.Name, op.Name))
			return faultReply(req.version, http.StatusInternalServerError, f.Code, f.Reason, f.Detail, f.Name, s.m.svc.TargetNS), "insufficient_balance"
		}
	}
	return answer(req.version, op.answerXML(s.m.svc.TargetNS)), setting
}

func (s *scope) injected(common map[string]any, setting, summary string) {
	s.m.publish(s.runID, "fault.injected", "internal", summary, merge(common, map[string]any{"outcome": "fault", "fault": setting}))
}

// answerXML is the Body child of a successful answer: the WSDL's example, else an empty element
// of the output message's name.
func (op *operation) answerXML(targetNS string) string {
	if op.Example != "" {
		return op.Example
	}
	ns := op.Output.ns
	if ns == "" {
		ns = targetNS
	}
	name := op.Output.local
	if name == "" {
		name = op.Name + "Response"
	}
	return `<` + name + ` xmlns="` + escape(ns) + `"/>`
}
