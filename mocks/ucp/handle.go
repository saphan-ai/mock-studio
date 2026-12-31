package ucpmock

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/saphan-ai/mock-studio/mocks/ucp/ucpmsg"
)

// Field positions the mock reads, numbered as the EMI-UCP specification numbers data fields.
const (
	fieldAdC        = 1  // 51, 53: recipient address; 31: the address the alert is for
	fieldOAdC       = 2  // 51, 53: originator address
	fieldSCTS       = 15 // 53: service centre time stamp of the submitted message
	fieldDst        = 16 // 53: delivery status
	fieldRsn        = 17 // 53: reason code
	fieldDSCTS      = 18 // 53: delivery time stamp
	fieldMT         = 19 // 51, 53: message type; 2 numeric, 3 alphanumeric
	fieldMsg        = 21 // 51, 53: the message, numeric or alphanumeric as MT says
	fieldSessionTyp = 4  // 60: session type (STYP)
	fieldPassword   = 5  // 60: password (PWD), hex text
	fieldNewPass    = 6  // 60: new password (NPWD), hex text
	notificationLen = fieldMsg
)

// Limits and formats of what the mock accepts.
const (
	maxAddressLen = 16 // an address code is at most 16 digits
	maxTextLen    = 160
	stampFormat   = "020106150405" // DDMMYYHHMMSS, the form the specification gives for time stamps
	masked        = "<withheld>"
	mtNumeric     = "2"
	mtAlpha       = "3"
	dstDelivered  = "0"
	dstNotDeliv   = "2"
	rsnDelivered  = "000"
	rsnNotDeliv   = "001"
	trnModulo     = ucpmsg.MaxTRN + 1
)

var opNames = map[int]string{
	ucpmsg.OpAlert:        "alert",
	ucpmsg.OpSubmit:       "submit short message",
	ucpmsg.OpDeliver:      "deliver short message",
	ucpmsg.OpNotification: "delivery notification",
	ucpmsg.OpSession:      "session management",
}

func opName(op int) string {
	if n, ok := opNames[op]; ok {
		return n
	}
	return "unknown operation"
}

// conn is the state of one client connection: the transaction numbers the mock itself issues.
type conn struct {
	s       *scope
	nextTRN int
}

func (c *conn) issueTRN() int {
	n := c.nextTRN
	c.nextTRN = (c.nextTRN + 1) % trnModulo
	return n
}

func ack(req ucpmsg.Message, sm string) ucpmsg.Message {
	return ucpmsg.Message{TRN: req.TRN, Kind: ucpmsg.Result, Op: req.Op, Fields: []string{ucpmsg.Ack, "", sm}}
}

func nak(req ucpmsg.Message, code string) ucpmsg.Message {
	return ucpmsg.Message{TRN: req.TRN, Kind: ucpmsg.Result, Op: req.Op, Fields: []string{ucpmsg.Nack, code, errorText[code]}}
}

func digest(b []byte) map[string]any {
	sum := sha256.Sum256(b)
	return map[string]any{"redacted": true, "digest": "sha256:" + hex.EncodeToString(sum[:]), "size": len(b)}
}

func fields(f map[string]any) map[string]any { return map[string]any{"redacted": false, "fields": f} }

// maskedFields is the data fields with every secret, number and text replaced, the only form a
// frame is ever logged in.
func maskedFields(m ucpmsg.Message) []string {
	out := append([]string(nil), m.Fields...)
	hide := func(positions ...int) {
		for _, p := range positions {
			if p >= 1 && p <= len(out) && out[p-1] != "" {
				out[p-1] = masked
			}
		}
	}
	switch m.Op {
	case ucpmsg.OpSession:
		hide(fieldPassword, fieldNewPass)
	case ucpmsg.OpAlert:
		hide(fieldAdC)
	case ucpmsg.OpSubmit, ucpmsg.OpDeliver, ucpmsg.OpNotification:
		hide(fieldAdC, fieldOAdC, fieldMsg)
	}
	return out
}

// requestFields are the safe fields of a decoded request; the password, the numbers and the text
// of a message are never among them.
func requestFields(m ucpmsg.Message) map[string]any {
	f := map[string]any{"operation": fmt.Sprintf("%02d", m.Op), "role": string(m.Kind)}
	switch m.Op {
	case ucpmsg.OpSession:
		f["session_type"] = m.Field(fieldSessionTyp)
	case ucpmsg.OpSubmit:
		if text, err := messageText(m); err == nil {
			f["text_length"] = len(text)
		}
	}
	return f
}

// messageText is the text of a message, decoded from the field the message type says holds it.
func messageText(m ucpmsg.Message) (string, error) {
	raw := m.Field(fieldMsg)
	if m.Field(fieldMT) == mtAlpha {
		return ucpmsg.DecodeText(raw)
	}
	return raw, nil
}

// handle answers one frame and returns the frames to write back, in order.
func (c *conn) handle(frame []byte) []ucpmsg.Message {
	s, m := c.s, c.s.m
	common := map[string]any{"correlation_id": randomHex(idBytes), "correlation_source": "generated"}
	start := time.Now()
	msg, err := ucpmsg.Unpack(frame)
	readable := err == nil || err == ucpmsg.ErrChecksum
	// An unreadable frame may hold a password in a field the mock could not place, so its event
	// carries the size and the digest of nothing: the schema requires a digest, and a digest of
	// the frame would let a guess at the password be checked against it.
	unreadable := digest(nil)
	unreadable["size"] = len(frame)
	recv := mergeExtra(common, map[string]any{"payload": unreadable})
	what := fmt.Sprintf("unreadable frame (%d bytes)", len(frame))
	if readable {
		recv["payload"] = fields(requestFields(msg))
		what = fmt.Sprintf("operation %02d %c (%s)", msg.Op, msg.Kind, opName(msg.Op))
		m.log.Printf("frame run=%s trn=%02d op=%02d role=%c fields=%v", s.runID, msg.TRN, msg.Op, msg.Kind, maskedFields(msg))
	} else {
		m.log.Printf("frame run=%s unreadable bytes=%d", s.runID, len(frame))
	}
	m.publish(s.runID, "request.received", "inbound", what, recv)

	reply, code, fault := c.decide(msg, err, readable, frame)
	if !s.hold(s.current().latency) {
		return nil
	}
	if reply == nil {
		return nil // a result needs no answer
	}
	outcome := "ok"
	rf := map[string]any{"operation": fmt.Sprintf("%02d", reply.Op), "role": string(ucpmsg.Result), "ack": reply.Fields[0]}
	switch {
	case fault != "":
		outcome = "fault"
		m.publish(s.runID, "fault.injected", "internal", fmt.Sprintf("%s injected for operation %02d: negative acknowledgement %s", fault, reply.Op, code),
			mergeExtra(common, map[string]any{"outcome": "fault", "fault": fault}))
	case code != "":
		outcome = "refused"
	}
	if code != "" {
		rf["error_code"] = code
	}
	extra := mergeExtra(common, map[string]any{"outcome": outcome, "latency_ms": int(time.Since(start).Milliseconds()), "payload": fields(rf)})
	if fault != "" {
		extra["fault"] = fault
	}
	m.publish(s.runID, "response.sent", "outbound", describeReply(*reply, code), extra)
	out := []ucpmsg.Message{*reply}
	if code == "" && reply.Op == ucpmsg.OpSubmit {
		out = append(out, c.notifications(msg, common)...)
	}
	return out
}

func describeReply(r ucpmsg.Message, code string) string {
	if code != "" {
		return fmt.Sprintf("negative acknowledgement %s (%s) for operation %02d", code, errorText[code], r.Op)
	}
	return fmt.Sprintf("positive acknowledgement for operation %02d", r.Op)
}

// hold waits ms milliseconds, or until the scope closes; it reports false when the scope closed.
func (s *scope) hold(ms int) bool {
	if ms <= 0 {
		return true
	}
	t := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-s.done:
		return false
	}
}

// decide chooses the answer: nil for a message that wants none, otherwise a positive or negative
// acknowledgement. code is the negative acknowledgement's error code, fault the name of the
// setting that forced it.
func (c *conn) decide(msg ucpmsg.Message, err error, readable bool, frame []byte) (reply *ucpmsg.Message, code, fault string) {
	nakWith := func(req ucpmsg.Message, ec string) (*ucpmsg.Message, string, string) {
		n := nak(req, ec)
		return &n, ec, ""
	}
	switch {
	case !readable:
		return nakWith(ucpmsg.Message{TRN: leadingTRN(frame), Op: 0}, codeSyntax)
	case err != nil:
		return nakWith(msg, codeChecksum)
	case msg.Kind == ucpmsg.Result:
		return nil, "", ""
	}
	switch msg.Op {
	case ucpmsg.OpSubmit:
		return c.submit(msg)
	case ucpmsg.OpSession:
		r := ack(msg, "SESSION OPEN")
		return &r, "", ""
	case ucpmsg.OpAlert:
		r := ack(msg, "")
		return &r, "", ""
	}
	return nakWith(msg, codeUnsupported)
}

// leadingTRN reads the transaction number a frame starts with, or 0 when there is none to read.
func leadingTRN(frame []byte) int {
	if len(frame) >= 3 {
		if n, err := strconv.Atoi(string(frame[1:3])); err == nil && n >= 0 {
			return n
		}
	}
	return 0
}

func (c *conn) submit(msg ucpmsg.Message) (*ucpmsg.Message, string, string) {
	nakWith := func(ec, fault string) (*ucpmsg.Message, string, string) {
		n := nak(msg, ec)
		return &n, ec, fault
	}
	if rej := c.s.current().rejectSubmit; rej != rejectNone {
		return nakWith(rej, settingRejectSubmit)
	}
	adc := msg.Field(fieldAdC)
	if _, err := strconv.ParseUint(adc, 10, 64); err != nil || len(adc) > maxAddressLen {
		return nakWith(codeAdCInvalid, "")
	}
	if mt := msg.Field(fieldMT); mt != mtNumeric && mt != mtAlpha {
		return nakWith(codeTypeNotSupp, "")
	}
	text, err := messageText(msg)
	if err != nil {
		return nakWith(codeSyntax, "")
	}
	if len(text) > maxTextLen {
		return nakWith(codeTooLong, "")
	}
	r := ack(msg, adc+":"+c.s.m.now().UTC().Format(stampFormat))
	return &r, "", ""
}

// notifications are the delivery notifications a run's setting asks for after a submission was
// acknowledged: an operation 53 the mock sends, which the client answers with a result.
func (c *conn) notifications(submit ucpmsg.Message, common map[string]any) []ucpmsg.Message {
	s := c.s
	st := s.current().notification
	if st == notifyOff {
		return nil
	}
	dst, rsn, text := dstDelivered, rsnDelivered, "DELIVERED"
	if st == notifyNotDeliver {
		dst, rsn, text = dstNotDeliv, rsnNotDeliv, "NOT DELIVERED"
	}
	stamp := s.m.now().UTC().Format(stampFormat)
	f := make([]string, notificationLen)
	f[fieldAdC-1], f[fieldOAdC-1] = submit.Field(fieldOAdC), submit.Field(fieldAdC)
	f[fieldSCTS-1], f[fieldDst-1], f[fieldRsn-1], f[fieldDSCTS-1] = stamp, dst, rsn, stamp
	f[fieldMT-1], f[fieldMsg-1] = mtAlpha, ucpmsg.EncodeText(text)
	n := ucpmsg.Message{TRN: c.issueTRN(), Kind: ucpmsg.Operation, Op: ucpmsg.OpNotification, Fields: f}
	s.m.publish(s.runID, "message.delivered", "outbound", fmt.Sprintf("delivery notification: %s", strings.ToLower(text)),
		mergeExtra(common, map[string]any{"outcome": "ok", "payload": fields(map[string]any{
			"operation": fmt.Sprintf("%02d", n.Op), "role": string(n.Kind), "delivery_status": st,
		})}))
	return []ucpmsg.Message{n}
}
