// Package ucpmock is an SMS centre mock that speaks EMI-UCP 4.6 over raw TCP and mocks.adapter/v1
// (spec/MOCK_ADAPTER_V1.md). A run's scope is one loopback port; a client opens a session
// (operation 60), submits short messages (51), signals alerts (31) and, when the run says so,
// receives delivery notifications (53). Every frame is an event; no password or message text is.
package ucpmock

import (
	"crypto/rand"
	_ "embed" // the manifest file is embedded so the served manifest is that file
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"time"
)

//go:embed mocks.manifest.json
var manifestFile []byte

const (
	contractV1  = "mocks.adapter/v1"
	mockName    = "ucp-mock"
	sseBuffer   = 256
	idBytes     = 16
	eventTime   = "2006-01-02T15:04:05.000Z"
	controlBase = "/_mock/v1"
	maxSummary  = 512
)

// Config selects where the mock listens.
type Config struct {
	ControlAddr string           // listen address of the control endpoint, a loopback host:port
	Log         io.Writer        // where the mock logs; nil discards. No password and no message text is written to it.
	Now         func() time.Time // the clock stamped into acknowledgements; nil means the system clock
	IdleTimeout time.Duration    // how long a connection may stay silent before it is dropped; zero means 30 seconds
}

// Mock is a running mock.
type Mock struct {
	ln         net.Listener
	srv        *http.Server
	controlURL string
	log        *log.Logger
	now        func() time.Time
	idle       time.Duration
	defs       map[string]settingDef
	version    string
	manifest   map[string]any

	mu     sync.Mutex
	scopes map[string]*scope
	subs   map[*subscriber]struct{}
	seq    int
}

type subscriber struct {
	filter string
	ch     chan []byte
}

// Start starts the control endpoint and returns the running mock.
func Start(cfg Config) (*Mock, error) {
	host, _, err := net.SplitHostPort(cfg.ControlAddr)
	if err != nil {
		return nil, fmt.Errorf("control address %q is not host:port: %w", cfg.ControlAddr, err)
	}
	if !isLoopback(host) {
		return nil, fmt.Errorf("control address %q is not on loopback; this mock binds loopback only", cfg.ControlAddr)
	}
	var doc map[string]any
	if err := json.Unmarshal(manifestFile, &doc); err != nil {
		return nil, fmt.Errorf("embedded manifest does not decode: %w", err)
	}
	var withSettings struct {
		Version  string       `json:"version"`
		Settings []settingDef `json:"settings"`
	}
	if err := json.Unmarshal(manifestFile, &withSettings); err != nil {
		return nil, fmt.Errorf("embedded manifest settings do not decode: %w", err)
	}
	m := &Mock{scopes: map[string]*scope{}, subs: map[*subscriber]struct{}{}, defs: map[string]settingDef{}, version: withSettings.Version, manifest: doc, now: cfg.Now}
	if m.now == nil {
		m.now = time.Now
	}
	m.idle = cfg.IdleTimeout
	if m.idle <= 0 {
		m.idle = defaultIdleTimeout
	}
	for _, d := range withSettings.Settings {
		m.defs[d.Name] = d
	}
	w := cfg.Log
	if w == nil {
		w = io.Discard
	}
	m.log = log.New(w, "ucp-mock: ", log.LstdFlags|log.Lmicroseconds)
	ln, err := net.Listen("tcp", cfg.ControlAddr)
	if err != nil {
		return nil, err
	}
	m.ln = ln
	m.controlURL = "http://" + ln.Addr().String()
	m.srv = &http.Server{Handler: m.controlMux(), ReadHeaderTimeout: 5 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	go func() { _ = m.srv.Serve(ln) }() // Serve returns on Close; its error is the shutdown signal.
	return m, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ControlURL is the base URL of the control endpoint.
func (m *Mock) ControlURL() string { return m.controlURL }

// Close stops the control endpoint and every open scope.
func (m *Mock) Close() {
	m.mu.Lock()
	scopes := make([]*scope, 0, len(m.scopes))
	for _, s := range m.scopes {
		scopes = append(scopes, s)
	}
	m.scopes = map[string]*scope{}
	m.mu.Unlock()
	for _, s := range scopes {
		s.stop()
	}
	_ = m.srv.Close() // best-effort shutdown
}

// ManifestBytes is the manifest file with control.url pointing at controlURL.
func ManifestBytes(controlURL string) []byte {
	var doc map[string]any
	if err := json.Unmarshal(manifestFile, &doc); err != nil {
		panic(err) // the embedded manifest is checked by a test
	}
	doc["control"] = map[string]any{"url": controlURL}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		panic(err) // plain values decoded from JSON always marshal
	}
	return append(b, '\n')
}

// manifestBytes is the manifest file; control.url is rewritten only when the control endpoint is
// not where the file says, so that the served manifest never points the core at a dead address.
func (m *Mock) manifestBytes() []byte {
	control, _ := m.manifest["control"].(map[string]any)
	if control["url"] == m.controlURL {
		return manifestFile
	}
	return ManifestBytes(m.controlURL)
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // the OS entropy source failing is not recoverable
	}
	return hex.EncodeToString(b)
}

// publish stamps and fans out one event to every subscriber whose filter matches.
func (m *Mock) publish(runID, kind, direction, summary string, extra map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq++
	ev := map[string]any{
		"schema":             "mocks.event/v1",
		"event_id":           fmt.Sprintf("evt-%06d-%s", m.seq, randomHex(4)),
		"at":                 time.Now().UTC().Format(eventTime),
		"run_id":             runID,
		"correlation_id":     randomHex(idBytes),
		"correlation_source": "generated",
		"mock":               map[string]any{"name": mockName, "version": m.version, "contract": contractV1},
		"kind":               kind,
		"direction":          direction,
		"protocol":           "tcp",
		"summary":            truncateSummary(summary),
	}
	for k, v := range extra {
		ev[k] = v
	}
	line, err := json.Marshal(ev)
	if err != nil {
		panic(err) // plain values only
	}
	for sub := range m.subs {
		if sub.filter != "" && sub.filter != runID {
			continue
		}
		select {
		case sub.ch <- line:
		default: // a subscriber that stops reading loses events rather than stalling the mock
		}
	}
}

func truncateSummary(s string) string {
	if len(s) <= maxSummary {
		return s
	}
	return s[:maxSummary-3] + "..."
}

func (m *Mock) subscribe(filter string) *subscriber {
	sub := &subscriber{filter: filter, ch: make(chan []byte, sseBuffer)}
	m.mu.Lock()
	m.subs[sub] = struct{}{}
	m.mu.Unlock()
	return sub
}

func (m *Mock) unsubscribe(sub *subscriber) {
	m.mu.Lock()
	delete(m.subs, sub)
	m.mu.Unlock()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) // the client hanging up is not the mock's problem
}

// refuse writes a mocks refusal document.
func (m *Mock) refuse(w http.ResponseWriter, status int, code, message string, allowed []string) {
	doc := map[string]any{"message": message, "reason_code": code}
	if len(allowed) > 0 {
		doc["allowed"] = allowed
	}
	writeJSON(w, status, doc)
}

func mergeExtra(a, b map[string]any) map[string]any {
	out := make(map[string]any, len(a)+len(b))
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}
