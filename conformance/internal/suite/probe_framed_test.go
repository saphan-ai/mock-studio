package suite

import (
	"bytes"
	"encoding/hex"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// listenAndEchoFramed accepts one connection, reads one frame (start byte, then body bytes
// until the end byte), hands the captured body to bodyChan, and answers start + the same
// raw body bytes + end. It is a binary-framed peer: no hex text anywhere on the wire.
func listenAndEchoFramed(t *testing.T, start, end byte, bodyChan chan<- []byte) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var b [1]byte
		if _, err := io.ReadFull(conn, b[:]); err != nil || b[0] != start {
			return
		}
		var body []byte
		for {
			if _, err := io.ReadFull(conn, b[:]); err != nil {
				return
			}
			if b[0] == end {
				break
			}
			body = append(body, b[0])
		}
		bodyChan <- body // buffered by the caller; never blocks the reply
		_, _ = conn.Write([]byte{start})
		_, _ = conn.Write(body)
		_, _ = conn.Write([]byte{end})
	}()
	return ln.Addr().String()
}

// listenAndHold accepts one connection and holds it open forever: no bytes, no end byte,
// no close.
func listenAndHold(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		_ = conn // never read, never write, never close: the peer holds the connection open
		for {
			time.Sleep(time.Hour)
		}
	}()
	return ln.Addr().String()
}

// TestProbeFramedSendsDecodedBytesOnTheWire reproduces the non-printable byte case: send = "70696e67ff"
// decodes to 0x70 0x69 0x6e 0x67 0xff; 0xff is not a printable ASCII byte and could never
// be hex text on the wire. The wire must carry the decoded bytes, and the reply must come
// back hex-encoded for comparison against the manifest's tcp_reply.
func TestProbeFramedSendsDecodedBytesOnTheWire(t *testing.T) {
	bodyChan := make(chan []byte, 1)
	addr := listenAndEchoFramed(t, 0x02, 0x03, bodyChan)
	e, h := probeFramedEnv(addr, 0x02, 0x03, "70696e67ff")
	r := e.probeFramed(h)
	if r.err != nil {
		t.Fatalf("unexpected error: %v", r.err)
	}
	wantBody := []byte{0x70, 0x69, 0x6e, 0x67, 0xff}
	gotBody := <-bodyChan
	if !bytes.Equal(gotBody, wantBody) {
		t.Fatalf("the wire carried %q, want the decoded bytes %q", gotBody, wantBody)
	}
	wantReply := hex.EncodeToString(wantBody)
	if r.tcpReply != wantReply {
		t.Fatalf("tcpReply = %q, want the reply hex-encoded %q", r.tcpReply, wantReply)
	}
}

// TestProbeFramedEndByte0x30: end = 0x30 ('0') and send = "a30b". The hex text contains
// "30" but the decoded body 0xa3 0x0b does not contain 0x30, so the frame must complete.
// With hex text on the wire the probe would stop at the digit '0' and cut the frame short.
func TestProbeFramedEndByte0x30(t *testing.T) {
	bodyChan := make(chan []byte, 1)
	addr := listenAndEchoFramed(t, 0x02, 0x30, bodyChan)
	e, h := probeFramedEnv(addr, 0x02, 0x30, "a30b")
	r := e.probeFramed(h)
	if r.err != nil {
		t.Fatalf("unexpected error: %v", r.err)
	}
	gotBody := <-bodyChan
	if !bytes.Equal(gotBody, []byte{0xa3, 0x0b}) {
		t.Fatalf("the wire carried %q, want the decoded bytes %q", gotBody, []byte{0xa3, 0x0b})
	}
	if r.tcpReply != "a30b" {
		t.Fatalf("tcpReply = %q, want %q", r.tcpReply, "a30b")
	}
}

// TestProbeFramedPeerHoldingConnectionOpen is O5: a peer that holds the connection open
// and never sends the end byte yields a named cut-off error within RequestTimeout instead
// of hanging.
func TestProbeFramedPeerHoldingConnectionOpen(t *testing.T) {
	addr := listenAndHold(t)
	e, h := probeFramedEnv(addr, 0x02, 0x03, "70696e67")
	e.opts.RequestTimeout = 100 * time.Millisecond
	start := time.Now()
	done := make(chan error, 1)
	go func() { done <- e.probeFramed(h).err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected a cut-off error, got a successful probe")
		}
		if !strings.Contains(err.Error(), "cut off") {
			t.Fatalf("error %q does not name the cut-off", err)
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Fatalf("cut-off took %v, unbounded", elapsed)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the probe never returned: the peer holds the connection open")
	}
}
