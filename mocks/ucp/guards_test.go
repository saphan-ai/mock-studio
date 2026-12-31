package ucpmock

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/saphan-ai/mock-studio/mocks/ucp/ucpmsg"
)

// A scope whose listener is not on loopback is refused with 409 listener-unavailable, and nothing
// is bound for it. 0.0.0.0 is every interface; 192.0.2.1 is a documentation address, not ours.
func TestScopeOnANonLoopbackHostIsRefused(t *testing.T) {
	for _, host := range []string{"0.0.0.0", "192.0.2.1", "::", "example.org"} {
		t.Run(host, func(t *testing.T) {
			m := startMock(t)
			status, doc := m.control(t, http.MethodPost, "/_mock/v1/scopes", map[string]any{
				"run_id": "run-nonloopback", "listener": map[string]any{"protocol": "tcp", "host": host, "port": 40999},
			})
			if status != http.StatusConflict || doc["reason_code"] != "listener-unavailable" {
				t.Errorf("host %q: status %d, doc %v, want 409 listener-unavailable", host, status, doc)
			}
			m.mu.Lock()
			open := len(m.scopes)
			m.mu.Unlock()
			if open != 0 {
				t.Errorf("host %q: %d scopes are open after a refusal", host, open)
			}
		})
	}
}

// A frame that is begun and never finished is dropped when the connection has been silent for the
// idle timeout: the peer sees the connection close, no answer is sent, no request event is
// published for it, and the scope still serves the next connection.
func TestHalfSentFrameIsDroppedAfterTheIdleTimeout(t *testing.T) {
	m := startMockWith(t, Config{IdleTimeout: 200 * time.Millisecond})
	addr := m.open(t, "run-halfframe")
	c := dial(t, addr)
	c.send([]byte{ucpmsg.STX, '0', '1', '/'}) // the start of a frame, with no end byte ever
	_ = c.c.SetReadDeadline(time.Now().Add(wait))
	buf := make([]byte, 16)
	n, err := c.c.Read(buf)
	if n != 0 || err != io.EOF {
		t.Fatalf("read %d bytes, error %v; want the connection closed with nothing sent", n, err)
	}
	for _, e := range m.drain() {
		if e["kind"] == "request.received" || e["kind"] == "response.sent" {
			t.Errorf("the dropped half frame left an event: %v", e)
		}
	}
	if !strings.Contains(m.log.String(), "idle") {
		t.Errorf("the log never says the connection was dropped as idle:\n%s", m.log.String())
	}
	if r := dial(t, addr).call(submit(1, "0000000001", "hello")); r.Field(1) != ucpmsg.Ack {
		t.Errorf("the scope does not serve a new connection after the drop: %v", r.Fields)
	}
}

// A frame the mock cannot read may hold a password, so its event carries the size and no digest of
// the bytes: the same digest for every unreadable frame, whatever it held.
func TestUnreadableFrameEventCarriesNoDigestOfTheFrame(t *testing.T) {
	const password = "Sup3rSecretPw"
	m := startMock(t)
	c := dial(t, m.open(t, "run-unreadable"))
	frame := session(1, password).Pack()
	frame = bytes.Replace(frame, []byte("/00"), []byte("/99"), 1) // LEN no longer matches: not readable
	if _, err := ucpmsg.Unpack(frame); err == nil || err == ucpmsg.ErrChecksum {
		t.Fatalf("the test frame is readable (%v)", err)
	}
	c.send(frame)
	_ = c.recv() // the negative acknowledgement
	var got map[string]any
	for _, e := range m.collect(t, "response.sent") {
		if e["kind"] == "request.received" {
			got = e
		}
	}
	if got == nil {
		t.Fatal("no request.received event for the unreadable frame")
	}
	payload, _ := got["payload"].(map[string]any)
	if payload["size"] != float64(len(frame)) || payload["redacted"] != true {
		t.Errorf("payload %v, want redacted with size %d", payload, len(frame))
	}
	if payload["digest"] != emptyDigest {
		t.Errorf("digest %v is not the fixed digest of nothing (%s), so it depends on the frame", payload["digest"], emptyDigest)
	}
	if strings.Contains(toJSON(t, got), ucpmsg.EncodeText(password)) {
		t.Errorf("the event repeats the password: %s", toJSON(t, got))
	}
}

// emptyDigest is sha256 of no bytes, the digest an unreadable frame's event carries.
const emptyDigest = "sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
