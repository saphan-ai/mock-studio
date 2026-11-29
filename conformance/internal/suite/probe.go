package suite

import (
	"bufio"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
)

// probeOpts are the extras one probe carries on top of the manifest's probe.
type probeOpts struct {
	headers map[string]string // http only
	marker  string            // appended to the body (http) or the line (tcp)
}

// probeResult is what a listener answered.
type probeResult struct {
	httpStatus int
	tcpReply   string
	err        error
}

func (e *env) probe(h *scopeHandle, o probeOpts) probeResult {
	if h.protocol == "tcp" {
		if e.manifest.Conformance.Probe.TCP != nil && e.manifest.Conformance.Probe.TCP.Framing != nil {
			return e.probeFramed(h)
		}
		return e.probeTCP(h, o)
	}
	return e.probeHTTP(h, o)
}

// probeFramed writes start + the decoded bytes of send + end on a binary-framed tcp
// listener and reads the framed answer back to its end byte. The reply body is
// returned as lower-case hex. When framing is present, send is the hex-encoded body:
// its decoded bytes go on the wire between the delimiters, and the reply body (the
// raw bytes between the delimiters) is returned as lower-case hex.
func (e *env) probeFramed(h *scopeHandle) probeResult {
	p := e.manifest.Conformance.Probe.TCP
	start, err := framingByte("start", p.Framing.Start)
	if err != nil {
		return probeResult{err: err}
	}
	end, err := framingByte("end", p.Framing.End)
	if err != nil {
		return probeResult{err: err}
	}
	if !isHex(p.Send) {
		return probeResult{err: fmt.Errorf("tcp.send is not hex: %q", p.Send)}
	}
	d := net.Dialer{Timeout: e.opts.RequestTimeout}
	conn, err := d.DialContext(e.ctx, "tcp", h.addr())
	if err != nil {
		return probeResult{err: err}
	}
	defer func() { _ = conn.Close() }() // one frame each way; nothing to flush
	if err := conn.SetDeadline(deadlineAfter(e.opts.RequestTimeout)); err != nil {
		return probeResult{err: err}
	}
	// The decoded bytes of send go on the wire: the end byte can only collide with a
	// real body byte, never with a digit of the hex text.
	send, err := hex.DecodeString(p.Send)
	if err != nil {
		return probeResult{err: fmt.Errorf("tcp.send is not hex: %q", p.Send)}
	}
	frame := append([]byte{start}, send...)
	frame = append(frame, end)
	if _, err := conn.Write(frame); err != nil {
		return probeResult{err: err}
	}
	// Read to the end byte, bounded by maxResponseBytes. A bare EOF is never
	// returned: every early close is wrapped in a named cut-off error. A bufio.Reader
	// with a small capacity replaces the 1 MiB buffer and the one-byte syscalls.
	reader := bufio.NewReaderSize(conn, 4096)
	reply := make([]byte, 0, 256)
	for {
		b, err := reader.ReadByte()
		if err != nil {
			return probeResult{err: fmt.Errorf("framed tcp reply cut off before end byte: %v", err)}
		}
		reply = append(reply, b)
		if b == end {
			break
		}
		if len(reply) > maxResponseBytes {
			return probeResult{err: fmt.Errorf("framed tcp reply exceeds %d bytes (oversize)", maxResponseBytes)}
		}
	}
	if len(reply) == 0 || reply[0] != start {
		return probeResult{err: fmt.Errorf("framed tcp reply opens with 0x%02x, want 0x%02x", reply[0], start)}
	}
	return probeResult{tcpReply: hex.EncodeToString(reply[1 : len(reply)-1])}
}

func (e *env) probeHTTP(h *scopeHandle, o probeOpts) probeResult {
	p := e.manifest.Conformance.Probe.HTTP
	body := p.Body
	if o.marker != "" {
		body += "\nmarker=" + o.marker
	}
	req, err := http.NewRequestWithContext(e.ctx, p.Method, "http://"+h.addr()+p.Path, strings.NewReader(body))
	if err != nil {
		return probeResult{err: err}
	}
	for k, v := range o.headers {
		req.Header.Set(k, v)
	}
	resp, err := e.probeCl.Do(req)
	if err != nil {
		return probeResult{err: err}
	}
	defer func() { _ = resp.Body.Close() }()                                // drained below; nothing to flush
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes)) // the status line is the answer; a short body read changes nothing
	return probeResult{httpStatus: resp.StatusCode}
}

func (e *env) probeTCP(h *scopeHandle, o probeOpts) probeResult {
	d := net.Dialer{Timeout: e.opts.RequestTimeout}
	conn, err := d.DialContext(e.ctx, "tcp", h.addr())
	if err != nil {
		return probeResult{err: err}
	}
	defer func() { _ = conn.Close() }() // one line each way; nothing to flush
	if err := conn.SetDeadline(deadlineAfter(e.opts.RequestTimeout)); err != nil {
		return probeResult{err: err}
	}
	line := e.manifest.Conformance.Probe.TCP.Send
	if o.marker != "" {
		line += " " + o.marker
	}
	if _, err := fmt.Fprintf(conn, "%s\n", line); err != nil {
		return probeResult{err: err}
	}
	reply, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return probeResult{err: err}
	}
	return probeResult{tcpReply: strings.TrimRight(reply, "\r\n")}
}

// satisfies reports whether the answer matches an effect's expectation, and says what it saw.
func (r probeResult) satisfies(x *Effect) (bool, string) {
	if r.err != nil {
		return false, "no answer (" + r.err.Error() + ")"
	}
	if x.Protocol == "tcp" {
		return r.tcpReply == x.Expect.TCPReply, fmt.Sprintf("tcp reply %q", r.tcpReply)
	}
	return r.httpStatus == x.Expect.HTTPStatus, fmt.Sprintf("http status %d", r.httpStatus)
}
