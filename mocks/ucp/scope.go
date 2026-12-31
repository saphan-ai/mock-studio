package ucpmock

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/saphan-ai/mock-studio/mocks/ucp/ucpmsg"
)

// defaultIdleTimeout is how long a connection may stay silent before the scope drops it. The clock
// restarts at every frame, and a frame begun but not finished counts as silence: it is discarded
// with the connection, answered with nothing and recorded as no event, only a log line.
const defaultIdleTimeout = 30 * time.Second

// scope is one run's listener, settings and connections.
type scope struct {
	m        *Mock
	runID    string
	listener listenerSpec

	mu       sync.Mutex
	settings map[string]any
	parsed   runSettings
	closed   bool
	conns    map[net.Conn]struct{}

	ln   net.Listener
	done chan struct{}
	wg   sync.WaitGroup
}

func newScope(m *Mock, runID string, l listenerSpec) *scope {
	s := &scope{m: m, runID: runID, listener: l, conns: map[net.Conn]struct{}{}, done: make(chan struct{})}
	s.settings = s.defaults()
	s.parsed = parseSettings(s.settings)
	return s
}

func (s *scope) defaults() map[string]any {
	out := make(map[string]any, len(s.m.defs))
	for name, d := range s.m.defs {
		out[name] = d.Default
	}
	return out
}

func (s *scope) addr() string { return net.JoinHostPort(s.listener.Host, fmt.Sprint(s.listener.Port)) }

func (s *scope) resetSettings() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings = s.defaults()
	s.parsed = parseSettings(s.settings)
}

// apply merges validated settings and returns every setting of the run with its current value.
func (s *scope) apply(body map[string]any) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range body {
		s.settings[k] = v
	}
	s.parsed = parseSettings(s.settings)
	out := make(map[string]any, len(s.settings))
	for k, v := range s.settings {
		out[k] = v
	}
	return out
}

func (s *scope) current() runSettings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.parsed
}

func (s *scope) start() error {
	ln, err := net.Listen("tcp", s.addr())
	if err != nil {
		return err
	}
	s.ln = ln
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.acceptLoop()
	}()
	return nil
}

// stop closes the listener and every connection and waits for in-flight frames, so that once it
// returns the scope answers nothing and emits nothing more.
func (s *scope) stop() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	close(s.done)
	conns := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	_ = s.ln.Close() // the accept loop ends on this error
	for _, c := range conns {
		_ = c.Close() // the peer may be gone already
	}
	s.wg.Wait()
}

func (s *scope) track(c net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.conns[c] = struct{}{}
	s.wg.Add(1)
	return true
}

func (s *scope) untrack(c net.Conn) {
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
	s.wg.Done()
}

func (s *scope) acceptLoop() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		if !s.track(c) {
			_ = c.Close() // the scope is closing
			continue
		}
		go s.serveConn(c)
	}
}

// serveConn reads frames off one connection and answers each, until the peer leaves, a frame is
// unreadable, or the connection idles out.
func (s *scope) serveConn(c net.Conn) {
	defer func() {
		_ = c.Close() // the peer may be gone already
		s.untrack(c)
	}()
	br := bufio.NewReader(c)
	cn := &conn{s: s}
	for {
		if err := c.SetReadDeadline(time.Now().Add(s.m.idle)); err != nil {
			return
		}
		frame, err := ucpmsg.ReadFrame(br)
		if err != nil {
			if len(frame) > 0 {
				// A frame that was begun but could not be read (for example it is oversize)
				// is an observable refusal: an event recorded by its size alone, and a
				// negative acknowledgement on the transaction number it starts with. It is
				// not dropped silently.
				for _, out := range cn.handle(frame) {
					if err := ucpmsg.WriteFrame(c, out); err != nil {
						return
					}
				}
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				s.m.log.Printf("connection idle run=%s: dropped after %s without a complete frame; any partial frame was discarded", s.runID, s.m.idle)
			}
			return
		}
		for _, out := range cn.handle(frame) {
			if err := ucpmsg.WriteFrame(c, out); err != nil {
				return
			}
		}
	}
}
