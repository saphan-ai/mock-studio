package mcpmock

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	endpointPath  = "/mcp"
	maxBody       = 1 << 20
	shutdownGrace = 2 * time.Second
	idBytes       = 16
)

var (
	traceparentPattern = regexp.MustCompile(`^00-([0-9a-f]{32})-[0-9a-f]{16}-[0-9a-f]{2}$`)
	allZeroTraceID     = strings.Repeat("0", 32)
)

// publisher delivers one event of a scope: kind, direction, summary and the extra
// envelope fields (correlation, outcome, payload).
type publisher func(kind, direction, summary string, extra map[string]any)

// scope is one run's MCP endpoint and settings.
type scope struct {
	runID   string
	publish publisher
	logger  *log.Logger

	mu     sync.Mutex
	values map[string]any
	cfg    config

	ln   net.Listener
	srv  *http.Server
	done chan struct{}
}

func newScope(runID string, publish publisher, logger *log.Logger) *scope {
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	s := &scope{runID: runID, publish: publish, logger: logger, done: make(chan struct{})}
	if err := s.reset(); err != nil {
		panic(err) // the defaults are constants; one that does not parse is a bug in decls.go
	}
	return s
}

func (s *scope) reset() error {
	return s.install(defaultValues())
}

func (s *scope) install(values map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.installLocked(values)
}

func (s *scope) installLocked(values map[string]any) error {
	cfg, err := buildConfig(values)
	if err != nil {
		return err
	}
	s.values, s.cfg = values, cfg
	return nil
}

// apply merges validated settings into the scope; all or nothing. The merge and the
// install are one step under one lock, so two updates at once both land.
func (s *scope) apply(body map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make(map[string]any, len(s.values)+len(body))
	for k, v := range s.values {
		next[k] = v
	}
	for k, v := range body {
		next[k] = v
	}
	return s.installLocked(next)
}

func (s *scope) snapshot() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]any, len(s.values))
	for k, v := range s.values {
		out[k] = v
	}
	return out
}

func (s *scope) config() config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// start opens the scope's listener on host:port.
func (s *scope) start(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	s.ln = ln
	s.srv = &http.Server{Handler: http.HandlerFunc(s.serveHTTP), ReadHeaderTimeout: 5 * time.Second, ErrorLog: s.logger}
	go func() { _ = s.srv.Serve(ln) }() // returns on Shutdown; that error is the stop signal
	return nil
}

// stop closes the listener and returns once nothing answers on it any more.
func (s *scope) stop() {
	select {
	case <-s.done:
		return
	default:
		close(s.done)
	}
	if s.srv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()
	_ = s.srv.Shutdown(ctx) // a connection that outlives the grace period is closed next
	_ = s.srv.Close()
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // the OS entropy source failing is not recoverable here
	}
	return hex.EncodeToString(b)
}

func correlation(traceparent string) (id, source string) {
	if m := traceparentPattern.FindStringSubmatch(traceparent); m != nil && m[1] != allZeroTraceID {
		return m[1], "traceparent"
	}
	return randomHex(idBytes), "generated"
}

func baggageRun(baggage string) string {
	for _, member := range strings.Split(baggage, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(member), "=")
		if ok && k == "mocks.run" {
			return v
		}
	}
	return ""
}

// callMeta is what a transport knows about one call besides its body. The credential
// itself is never carried: only whether one was sent.
type callMeta struct {
	traceparent   string
	baggage       string
	authorization bool
	httpMethod    string
}

// callRec emits the events of one transaction under one correlation id.
type callRec struct {
	s      *scope
	corr   map[string]any
	start  time.Time
	method string
	tool   string
	args   []string
	other  int // arguments the tool does not declare, counted and never named
	meta   callMeta
}

func (s *scope) begin(meta callMeta) *callRec {
	id, source := correlation(meta.traceparent)
	c := &callRec{s: s, corr: map[string]any{"correlation_id": id, "correlation_source": source}, start: time.Now(), meta: meta}
	if other := baggageRun(meta.baggage); other != "" && other != s.runID {
		// The contract has the event name the other run, so this is the one caller-written
		// value named by shape: only what a run_id may be, else a fixed word.
		named := "(invalid run id)"
		if runIDPattern.MatchString(other) {
			named = other
		}
		s.publish("scope.mismatch", "internal", fmt.Sprintf("call on run %s endpoint carried baggage for run %s", s.runID, named), c.corr)
	}
	return c
}

func (c *callRec) emit(kind, direction, summary string, extra map[string]any) {
	e := make(map[string]any, len(c.corr)+len(extra))
	for k, v := range c.corr {
		e[k] = v
	}
	for k, v := range extra {
		e[k] = v
	}
	c.s.publish(kind, direction, summary, e)
}

// received records the call. Only the safe fields leave in clear (method, tool and the
// HTTP verb); the body, the arguments and every header stay out of the event.
func (c *callRec) received(summary string) {
	fields := map[string]any{"http_method": c.meta.httpMethod}
	if c.method != "" {
		fields["method"] = c.method
	}
	if c.tool != "" {
		fields["tool"] = c.tool
	}
	c.emit("request.received", "inbound", summary, map[string]any{"payload": map[string]any{"redacted": false, "fields": fields}})
}

func (c *callRec) fault(setting, summary string) {
	c.emit("fault.injected", "outbound", summary, map[string]any{"outcome": "fault", "fault": setting})
}

// sent records the reply and writes the one log line of the call: names and counts only.
func (c *callRec) sent(status int, outcome, fault string) {
	extra := map[string]any{"outcome": outcome, "latency_ms": int(time.Since(c.start).Milliseconds())}
	if fault != "" {
		extra["fault"] = fault
	}
	c.emit("response.sent", "outbound", fmt.Sprintf("response %d (%s)", status, outcome), extra)
	auth := "absent"
	if c.meta.authorization {
		auth = "present"
	}
	c.s.logger.Printf("call run=%s http=%s method=%s tool=%s argument_names=%v undeclared_arguments=%d authorization=%s status=%d outcome=%s",
		c.s.runID, c.meta.httpMethod, orDash(c.method), orDash(c.tool), c.args, c.other, auth, status, outcome)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// reply is what a transport writes back; a nil body is an empty one.
type reply struct {
	status int
	body   []byte
}

// handleMessage serves one client message end to end: events, settings, answer.
func (s *scope) handleMessage(ctx context.Context, body []byte, meta callMeta) reply {
	c := s.begin(meta)
	in := parseMessage(body)
	cfg := s.config()
	summary := "invalid JSON-RPC message"
	switch in.kind {
	case kindRequest, kindNotification:
		c.method = methodForLog(in.method, in.kind)
		summary = c.method
		if in.kind == kindRequest && in.method == "tools/call" {
			var p callParams
			if decodeParams(in.params, &p) && p.Name != "" {
				c.tool = toolForLog(cfg, p.Name)
				c.args, c.other = p.argNames(declaredTool(cfg, p.Name))
				summary += " " + c.tool
			}
		}
	case kindResponse:
		summary = "response from the client (ignored)"
	}
	c.received(summary)

	if cfg.httpStatus != http.StatusOK {
		c.fault(settingHTTPStatus, fmt.Sprintf("HTTP %d forced for the call", cfg.httpStatus))
		c.sent(cfg.httpStatus, "fault", settingHTTPStatus)
		if in.kind == kindNotification || in.kind == kindResponse {
			return reply{status: cfg.httpStatus}
		}
		o := rpcErr(codeInternal, "Internal error: the mock was told to answer HTTP %d (setting %s)", cfg.httpStatus, settingHTTPStatus)
		return reply{status: cfg.httpStatus, body: marshalResponse(in.id, o)}
	}
	switch in.kind {
	case kindInvalid:
		c.sent(http.StatusBadRequest, "refused", "")
		return reply{status: http.StatusBadRequest, body: marshalResponse(in.id, outcome{rerr: in.err})}
	case kindNotification, kindResponse:
		c.sent(http.StatusAccepted, "ok", "")
		return reply{status: http.StatusAccepted}
	}
	o := dispatch(ctx, cfg, in)
	for _, f := range o.faults {
		c.fault(f.setting, f.summary)
	}
	result, fault := "ok", ""
	switch {
	case len(o.faults) > 0:
		result, fault = "fault", o.faults[len(o.faults)-1].setting
	case o.rerr != nil:
		result = "refused"
	}
	c.sent(http.StatusOK, result, fault)
	return reply{status: http.StatusOK, body: marshalResponse(in.id, o)}
}

func supportedVersion(v string) bool {
	for _, s := range supportedVersions {
		if s == v {
			return true
		}
	}
	return false
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// transportRefusal says why a request never reaches the JSON-RPC layer, or returns 0.
func transportRefusal(r *http.Request) (status int, why string) {
	switch {
	case r.URL.Path != endpointPath:
		return http.StatusNotFound, "no MCP endpoint at this path; use " + endpointPath
	case r.Method != http.MethodPost:
		return http.StatusMethodNotAllowed, "the endpoint takes POST only; this mock offers no server-initiated stream"
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || !isLoopbackHost(u.Hostname()) {
			return http.StatusForbidden, "the Origin is not a loopback origin and the call was refused"
		}
	}
	if v := r.Header.Get("MCP-Protocol-Version"); v != "" && !supportedVersion(v) {
		return http.StatusBadRequest, "unsupported MCP-Protocol-Version; supported: " + strings.Join(supportedVersions, ", ")
	}
	return 0, ""
}

// serveHTTP is the Streamable HTTP endpoint of one scope. It answers every request with
// one application/json body; it does not open an event stream. The Accept and
// Content-Type headers are not required, because the conformance probe sends neither.
func (s *scope) serveHTTP(w http.ResponseWriter, r *http.Request) {
	meta := callMeta{
		traceparent:   r.Header.Get("traceparent"),
		baggage:       r.Header.Get("baggage"),
		authorization: r.Header.Get("Authorization") != "",
		httpMethod:    httpMethodForLog(r.Method),
	}
	if status, why := transportRefusal(r); status != 0 {
		c := s.begin(meta)
		c.received("HTTP " + meta.httpMethod + " refused before JSON-RPC")
		c.sent(status, "refused", "")
		if status == http.StatusMethodNotAllowed {
			w.Header().Set("Allow", http.MethodPost)
		}
		http.Error(w, why, status)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		c := s.begin(meta)
		c.received("body unreadable or over the limit")
		c.sent(http.StatusRequestEntityTooLarge, "refused", "")
		http.Error(w, fmt.Sprintf("the body is unreadable or over %d bytes", maxBody), http.StatusRequestEntityTooLarge)
		return
	}
	rep := s.handleMessage(r.Context(), body, meta)
	if rep.body != nil {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(rep.status)
	if rep.body != nil {
		_, _ = w.Write(rep.body) // the client hanging up is not the mock's problem
	}
}
