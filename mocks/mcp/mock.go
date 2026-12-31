package mcpmock

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	controlBase  = "/_mock/v1"
	sseBuffer    = 256
	sseKeepAlive = 15 * time.Second
	maxControl   = 1 << 20
	eventTime    = "2006-01-02T15:04:05.000Z"
)

var runIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,63}$`)

// Config selects where the control surface listens and where the log goes.
type Config struct {
	ControlAddr string      // host:port on a loopback address, e.g. "127.0.0.1:9100"
	Logger      *log.Logger // one line per call and per control act; nil discards
}

// Mock is a running mock MCP server.
type Mock struct {
	cfg        Config
	srv        *http.Server
	controlURL string
	logger     *log.Logger

	mu     sync.Mutex
	scopes map[string]*scope
	subs   map[*subscriber]struct{}
	seq    int
}

type subscriber struct {
	filter string
	ch     chan []byte
}

// Start opens the control endpoint and returns the running mock.
func Start(cfg Config) (*Mock, error) {
	host, _, err := net.SplitHostPort(cfg.ControlAddr)
	if err != nil {
		return nil, fmt.Errorf("control address %q is not host:port: %w", cfg.ControlAddr, err)
	}
	if !isLoopbackHost(host) {
		return nil, fmt.Errorf("control address %q is not a loopback address; this mock binds loopback only", cfg.ControlAddr)
	}
	ln, err := net.Listen("tcp", cfg.ControlAddr)
	if err != nil {
		return nil, err
	}
	logger := cfg.Logger
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	m := &Mock{cfg: cfg, logger: logger, scopes: map[string]*scope{}, subs: map[*subscriber]struct{}{}}
	m.controlURL = "http://" + ln.Addr().String()
	m.srv = &http.Server{Handler: m.controlMux(), ReadHeaderTimeout: 5 * time.Second, ErrorLog: logger}
	go func() { _ = m.srv.Serve(ln) }() // returns on Close; its error is the shutdown signal
	return m, nil
}

// ControlURL is the base URL of the control endpoint.
func (m *Mock) ControlURL() string { return m.controlURL }

// Manifest is the manifest this mock serves.
func (m *Mock) Manifest() []byte { return Manifest(m.controlURL) }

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

// buildEvent renders one mocks.event/v1 envelope.
func buildEvent(seq int, runID, kind, direction, summary string, extra map[string]any) []byte {
	ev := map[string]any{
		"schema":             "mocks.event/v1",
		"event_id":           fmt.Sprintf("evt-%06d-%s", seq, randomHex(4)),
		"at":                 time.Now().UTC().Format(eventTime),
		"run_id":             runID,
		"correlation_id":     randomHex(idBytes),
		"correlation_source": "generated",
		"mock":               map[string]any{"name": MockName, "version": MockVersion, "contract": ContractV1},
		"kind":               kind,
		"direction":          direction,
		"protocol":           "http",
		"summary":            summary,
	}
	for k, v := range extra {
		ev[k] = v
	}
	line, err := json.Marshal(ev)
	if err != nil {
		panic(err) // plain values only
	}
	return line
}

func (m *Mock) publisher(runID string) publisher {
	return func(kind, direction, summary string, extra map[string]any) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.seq++
		line := buildEvent(m.seq, runID, kind, direction, summary, extra)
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
}

// refusal is the Refusal document of the specification.
type refusal struct {
	Message    string   `json:"message"`
	ReasonCode string   `json:"reason_code"`
	Allowed    []string `json:"allowed,omitempty"`
}

func refuse(w http.ResponseWriter, status int, code, message string, allowed []string) {
	writeJSON(w, status, refusal{Message: message, ReasonCode: code, Allowed: allowed})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) // the client hanging up mid-write is not the mock's problem
}

func (m *Mock) controlMux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+controlBase+"/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET "+controlBase+"/manifest", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(m.Manifest()) // the client hanging up is not the mock's problem
	})
	mux.HandleFunc("POST "+controlBase+"/scopes", m.handleOpen)
	mux.HandleFunc("DELETE "+controlBase+"/scopes/{run_id}", m.handleClose)
	mux.HandleFunc("POST "+controlBase+"/scopes/{run_id}/reset", m.handleReset)
	mux.HandleFunc("PUT "+controlBase+"/scopes/{run_id}/settings", m.handleSettings)
	mux.HandleFunc("GET "+controlBase+"/events", m.handleEvents)
	return mux
}

type listenerSpec struct {
	Protocol string `json:"protocol"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
}

func (m *Mock) handleOpen(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RunID    string       `json:"run_id"`
		Listener listenerSpec `json:"listener"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxControl)).Decode(&req); err != nil {
		refuse(w, http.StatusBadRequest, "request-invalid", "The scope request is not a JSON object with run_id and listener and was refused; send both.", nil)
		return
	}
	if !runIDPattern.MatchString(req.RunID) {
		refuse(w, http.StatusUnprocessableEntity, "run-id-invalid", fmt.Sprintf("The run_id %q does not match ^[a-z0-9][a-z0-9._-]{2,63}$ and was refused; send a conforming id.", req.RunID), nil)
		return
	}
	if req.Listener.Protocol != "http" {
		refuse(w, http.StatusUnprocessableEntity, "listener-protocol-unsupported", fmt.Sprintf("The listener protocol %q is not one this mock serves and was refused; use one of the allowed protocols.", req.Listener.Protocol), []string{"http"})
		return
	}
	if !isLoopbackHost(req.Listener.Host) || req.Listener.Port < 1 || req.Listener.Port > 65535 {
		refuse(w, http.StatusConflict, "listener-unavailable", fmt.Sprintf("The listener %s:%d is not a loopback host with a port of 1..65535 and the scope was refused; assign a loopback address and a free port.", req.Listener.Host, req.Listener.Port), nil)
		return
	}
	m.mu.Lock()
	if _, dup := m.scopes[req.RunID]; dup {
		m.mu.Unlock()
		refuse(w, http.StatusConflict, "run-already-open", fmt.Sprintf("The run %q is already open and the second open was refused; close it first or pick another run_id.", req.RunID), nil)
		return
	}
	s := newScope(req.RunID, m.publisher(req.RunID), m.logger)
	if err := s.start(net.JoinHostPort(req.Listener.Host, fmt.Sprint(req.Listener.Port))); err != nil {
		m.mu.Unlock()
		refuse(w, http.StatusConflict, "listener-unavailable", fmt.Sprintf("The listener %s:%d could not be opened and the scope was refused (%v); assign a free port.", req.Listener.Host, req.Listener.Port, err), nil)
		return
	}
	m.scopes[req.RunID] = s
	m.mu.Unlock()
	m.logger.Printf("control run=%s opened listener=%s:%d", req.RunID, req.Listener.Host, req.Listener.Port)
	s.publish("scope.opened", "internal", "scope opened for run "+req.RunID, nil)
	writeJSON(w, http.StatusCreated, map[string]any{"run_id": req.RunID, "listener": req.Listener})
}

func (m *Mock) lookup(w http.ResponseWriter, r *http.Request) *scope {
	id := r.PathValue("run_id")
	m.mu.Lock()
	s := m.scopes[id]
	m.mu.Unlock()
	if s == nil {
		refuse(w, http.StatusNotFound, "run-unknown", fmt.Sprintf("No scope is open for run %q and the request was refused; open it first.", id), nil)
	}
	return s
}

func (m *Mock) handleClose(w http.ResponseWriter, r *http.Request) {
	s := m.lookup(w, r)
	if s == nil {
		return
	}
	m.mu.Lock()
	delete(m.scopes, s.runID)
	m.mu.Unlock()
	s.stop()
	m.logger.Printf("control run=%s closed", s.runID)
	s.publish("scope.closed", "internal", "scope closed for run "+s.runID, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (m *Mock) handleReset(w http.ResponseWriter, r *http.Request) {
	s := m.lookup(w, r)
	if s == nil {
		return
	}
	if err := s.reset(); err != nil {
		refuse(w, http.StatusInternalServerError, "reset-failed", "The scope could not return to its defaults ("+err.Error()+") and the reset was refused; restart the mock.", nil)
		return
	}
	s.publish("scope.reset", "internal", "scope reset to defaults for run "+s.runID, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (m *Mock) handleSettings(w http.ResponseWriter, r *http.Request) {
	s := m.lookup(w, r)
	if s == nil {
		return
	}
	var body map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxControl)).Decode(&body); err != nil || body == nil {
		refuse(w, http.StatusBadRequest, "request-invalid", "The settings body is not a JSON object of setting names to values and was refused; send one.", nil)
		return
	}
	declared := map[string]settingDef{}
	var declaredNames []string
	for _, d := range settingDefs() {
		declared[d.Name] = d
		declaredNames = append(declaredNames, d.Name)
	}
	names := make([]string, 0, len(body))
	for k := range body {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		def, ok := declared[name]
		if !ok {
			refuse(w, http.StatusUnprocessableEntity, "setting-unknown", fmt.Sprintf("The setting %q is not declared by this mock and the whole request was refused; use one of the allowed settings.", name), declaredNames)
			return
		}
		if code, msg, allowed := def.check(body[name]); code != "" {
			refuse(w, http.StatusUnprocessableEntity, code, msg, allowed)
			return
		}
	}
	if err := s.apply(body); err != nil {
		refuse(w, http.StatusInternalServerError, "settings-failed", "The settings could not be applied ("+err.Error()+") and the request was refused; send corrected values.", nil)
		return
	}
	m.logger.Printf("control run=%s settings=%s", s.runID, strings.Join(names, ","))
	s.publish("scenario.set", "internal", "settings set: "+strings.Join(names, ", "), nil)
	writeJSON(w, http.StatusOK, map[string]any{"settings": s.snapshot()})
}

func (m *Mock) handleEvents(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	sub := &subscriber{filter: r.URL.Query().Get("run_id"), ch: make(chan []byte, sseBuffer)}
	m.mu.Lock()
	m.subs[sub] = struct{}{}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.subs, sub)
		m.mu.Unlock()
	}()
	// The stream is subscribed before the client is told it is open, so an event
	// caused by the client's next act cannot be missed.
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, ": ready\n\n")
	fl.Flush()
	tick := time.NewTicker(sseKeepAlive)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
			_, _ = fmt.Fprint(w, ": keep-alive\n\n")
			fl.Flush()
		case line := <-sub.ch:
			_, _ = fmt.Fprintf(w, "data: %s\n\n", line)
			fl.Flush()
		}
	}
}
