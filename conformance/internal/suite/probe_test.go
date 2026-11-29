package suite

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// listenAndReply starts a TCP listener that accepts one connection, drains the request,
// writes reply, and closes. Returns the listener's address.
func listenAndReply(t *testing.T, reply []byte) string {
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
		// Read the request frame: start byte, then bytes until end byte.
		var b [1]byte
		if _, err := io.ReadFull(conn, b[:]); err != nil {
			return
		}
		for {
			if _, err := io.ReadFull(conn, b[:]); err != nil {
				return
			}
			if b[0] == 0x03 { // end byte of any framed request in these tests
				break
			}
		}
		conn.Write(reply) // best effort
	}()
	return ln.Addr().String()
}

func probeFramedEnv(addr string, start, end byte, send string) (*env, *scopeHandle) {
	host, portStr, _ := net.SplitHostPort(addr)
	port := 0
	for _, c := range portStr {
		if c < '0' || c > '9' {
			break
		}
		port = port*10 + int(c-'0')
	}
	ctx := context.Background()
	e := &env{
		ctx:      ctx,
		manifest: &Manifest{},
		opts:     Options{RequestTimeout: time.Second},
	}
	e.manifest.Conformance.Probe.TCP = &TCPProbe{
		Send:    send,
		Framing: &Framing{Start: formatByte(start), End: formatByte(end)},
	}
	return e, &scopeHandle{host: host, port: port}
}

func formatByte(b byte) string {
	const digits = "0123456789abcdef"
	return string(digits[b>>4]) + string(digits[b&0x0f])
}

func TestProbeFramedHappyPath(t *testing.T) {
	// The reply is raw bytes on the wire ("PING"); the suite returns it hex-encoded.
	reply := []byte{0x02, 0x50, 0x49, 0x4e, 0x47, 0x03}
	addr := listenAndReply(t, reply)
	e, h := probeFramedEnv(addr, 0x02, 0x03, "70696e67")
	r := e.probeFramed(h)
	if r.err != nil {
		t.Fatalf("unexpected error: %v", r.err)
	}
	if r.tcpReply != "50494e47" {
		t.Fatalf("tcpReply = %q, want %q", r.tcpReply, "50494e47")
	}
}

// TestProbeFramedSendCaseAgreement is the B1 control: one rule (lower-case,
// even-length hex) is applied to a framed send by the validator
// (semanticProblems/framingProblems) and by the probe (probeFramed), so a send
// accepted by validation is never refused by probeFramed, and one refused by
// validation is refused by the probe too; both cases tried.
func TestProbeFramedSendCaseAgreement(t *testing.T) {
	reply := []byte{0x02, 0x50, 0x49, 0x4e, 0x47, 0x03}
	for _, send := range []string{"70696e67", "70696E67"} {
		t.Run(send, func(t *testing.T) {
			addr := listenAndReply(t, reply)
			e, h := probeFramedEnv(addr, 0x02, 0x03, send)
			refusedByValidation := false
			for _, p := range e.manifest.semanticProblems() {
				if strings.Contains(p, "send is not hex") {
					refusedByValidation = true
				}
			}
			r := e.probeFramed(h)
			refusedByProbe := r.err != nil
			if refusedByValidation != refusedByProbe {
				t.Fatalf("validation and probe disagree for %q: validation refused=%v, probe refused=%v (%v)",
					send, refusedByValidation, refusedByProbe, r.err)
			}
			if !refusedByProbe && r.tcpReply != "50494e47" {
				t.Fatalf("tcpReply = %q, want %q", r.tcpReply, "50494e47")
			}
		})
	}
}

func TestProbeFramedOversize(t *testing.T) {
	reply := make([]byte, 0, maxResponseBytes+10)
	reply = append(reply, 0x02)
	for i := 0; i < maxResponseBytes+10; i++ {
		reply = append(reply, 'a')
	}
	addr := listenAndReply(t, reply)
	e, h := probeFramedEnv(addr, 0x02, 0x03, "70696e67")
	r := e.probeFramed(h)
	if r.err == nil {
		t.Fatal("oversize reply was accepted, want error")
	}
	if !strings.Contains(r.err.Error(), "oversize") {
		t.Fatalf("error %q does not name oversize", r.err)
	}
}

func TestProbeFramedCutOff(t *testing.T) {
	reply := []byte{0x02, '5', '0'}
	addr := listenAndReply(t, reply)
	e, h := probeFramedEnv(addr, 0x02, 0x03, "70696e67")
	r := e.probeFramed(h)
	if r.err == nil {
		t.Fatal("cut-off reply was accepted, want error")
	}
	if !strings.Contains(r.err.Error(), "cut off") {
		t.Fatalf("error %q does not name cut-off", r.err)
	}
}

func TestProbeFramedWrongStart(t *testing.T) {
	reply := []byte{0x05, '5', '0', '4', '9', '4', 'e', '4', '7', 0x03}
	addr := listenAndReply(t, reply)
	e, h := probeFramedEnv(addr, 0x02, 0x03, "70696e67")
	r := e.probeFramed(h)
	if r.err == nil {
		t.Fatal("wrong start byte was accepted, want error")
	}
	if !strings.Contains(r.err.Error(), "opens with") {
		t.Fatalf("error %q does not name wrong start byte", r.err)
	}
}
