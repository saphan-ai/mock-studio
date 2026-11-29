package oauth2mock

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	shutdownGrace = 2 * time.Second
	maxBody       = 1 << 16
	secretBytes   = 32
)

var (
	traceparentPattern = regexp.MustCompile(`^00-([0-9a-f]{32})-[0-9a-f]{16}-[0-9a-f]{2}$`)
	allZeroTraceID     = strings.Repeat("0", 32)
)

// scope is one run's listener, settings and client secrets. Nothing is shared between scopes.
type scope struct {
	m        *Mock
	runID    string
	listener listenerSpec

	mu       sync.Mutex // settings and clients
	settings map[string]any
	clients  map[string][sha256.Size]byte // client name to the SHA-256 of its secret; the secret itself is not kept
	handed   map[string]string            // client name to its secret, for the control surface only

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

// issuer is the base URL of the scope's listener.
func (s *scope) issuer() string { return "http://" + s.addr() }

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

// newClients makes a fresh secret for each named client.
func (s *scope) newClients(names []string) {
	s.clients = map[string][sha256.Size]byte{}
	s.handed = map[string]string{}
	for _, n := range names {
		secret := randomHex(secretBytes)
		s.clients[n] = sha256.Sum256([]byte(secret))
		s.handed[n] = secret
	}
}

func (s *scope) resetSettings() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings = map[string]any{}
	for _, d := range s.m.declared {
		s.settings[d.Name] = d.Default
	}
	s.newClients(clientNames(fmt.Sprint(s.settings["clients"])))
}

func (s *scope) apply(body map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range body {
		s.settings[k] = v
	}
	if v, ok := body["clients"].(string); ok {
		s.newClients(clientNames(v))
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

// clientSnapshot is what the control surface hands out: each client's id and its secret for this run.
func (s *scope) clientSnapshot() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]any, len(s.handed))
	for name, secret := range s.handed {
		out[name] = map[string]any{"client_id": name, "client_secret": secret}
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

// authenticate reports whether the client is known and the secret is its secret. The two secrets are compared as
// SHA-256 digests in constant time, and an unknown client is compared against a throwaway digest so that the time
// taken does not tell a wrong secret from an unknown client.
func (s *scope) authenticate(clientID, secret string) bool {
	s.mu.Lock()
	want, known := s.clients[clientID]
	s.mu.Unlock()
	if !known {
		want = sha256.Sum256([]byte(randomHex(secretBytes)))
	}
	got := sha256.Sum256([]byte(secret))
	return subtle.ConstantTimeCompare(got[:], want[:]) == 1 && known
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

// serveHTTP is every call on the scope's listener: record it, apply the scenario settings, answer it, record the
// answer. The run is the listener's; nothing in the call can change it.
func (s *scope) serveHTTP(w http.ResponseWriter, r *http.Request) {
	start := s.m.now()
	// One byte past the limit tells a body of exactly maxBody from a longer one; a longer one is refused, never cut.
	body, _ := io.ReadAll(io.LimitReader(r.Body, maxBody+1)) // an unreadable body is treated as empty
	oversize := len(body) > maxBody
	if oversize {
		body = body[:maxBody]
	}
	corr, source := correlation(r)
	common := map[string]any{"correlation_id": corr, "correlation_source": source}
	if other := baggageRun(r); other != "" && other != s.runID {
		s.m.publish(s.runID, "scope.mismatch", "internal",
			fmt.Sprintf("call on run %s endpoint carried baggage for run %s", s.runID, other), common)
	}
	form, _ := url.ParseQuery(string(body)) // a body that is not a form has no fields to list
	payload := map[string]any{"redacted": false, "fields": requestFields(r.Method, r.URL.Path, form)}
	s.m.publish(s.runID, "request.received", "inbound", r.Method+" "+r.URL.Path, merge(common, map[string]any{"payload": payload}))

	rep, fault := s.fault(r, common)
	if rep == nil && oversize {
		rep = oauthError(http.StatusRequestEntityTooLarge, "invalid_request",
			fmt.Sprintf("The request body is larger than %d bytes and the request was refused; send a smaller body.", maxBody))
	}
	if rep == nil {
		rep = s.route(r, body)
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
	s.m.log.Printf("oauth2 run=%s %s %s -> %d corr=%s", s.runID, r.Method, r.URL.Path, rep.status, corr)
	rep.write(w)
}

// fault applies the scenario settings in the order latency_ms, error_status. It returns the injected reply, if any,
// and the name of the setting that caused the outcome.
func (s *scope) fault(r *http.Request, common map[string]any) (*reply, string) {
	injected := func(setting, summary string) {
		s.m.publish(s.runID, "fault.injected", "internal", summary, merge(common, map[string]any{"outcome": "fault", "fault": setting}))
	}
	name := ""
	if ms := s.intSetting("latency_ms"); ms > 0 {
		name = "latency_ms" // a delayed answer is a faulted one even when it then succeeds
		injected("latency_ms", fmt.Sprintf("delaying the answer by %d ms", ms))
		t := time.NewTimer(time.Duration(ms) * time.Millisecond)
		select {
		case <-t.C:
		case <-r.Context().Done():
		case <-s.done:
		}
		t.Stop()
	}
	if st := s.intSetting("error_status"); st > 0 {
		injected("error_status", fmt.Sprintf("answering %d as scenario setting error_status says", st))
		return oauthError(st, "server_error", fmt.Sprintf("The scenario setting error_status makes this mock answer %d to every request and this one was refused; set error_status to 0 to turn it off.", st)), "error_status"
	}
	return nil, name
}
