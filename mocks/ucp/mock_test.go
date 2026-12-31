package ucpmock

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/saphan-ai/mock-studio/mocks/ucp/ucpmsg"
)

func wantNak(t *testing.T, got ucpmsg.Message, code string) {
	t.Helper()
	if got.Kind != ucpmsg.Result || got.Field(1) != ucpmsg.Nack || got.Field(2) != code || got.Field(3) != errorText[code] {
		t.Errorf("got %c/%02d %v, want a negative acknowledgement %s (%s)", got.Kind, got.Op, got.Fields, code, errorText[code])
	}
}

func TestSubmitIsAcknowledgedWithTheTransactionAndAStamp(t *testing.T) {
	m := startMock(t)
	c := dial(t, m.open(t, "run-submit"))
	r := c.call(submit(42, "0000000001", "hello"))
	if r.TRN != 42 || r.Op != ucpmsg.OpSubmit || r.Kind != ucpmsg.Result || r.Field(1) != ucpmsg.Ack {
		t.Fatalf("got %c/%02d trn %d %v, want a positive acknowledgement of operation 51 on transaction 42", r.Kind, r.Op, r.TRN, r.Fields)
	}
	if want := "0000000001:171126123456"; r.Field(3) != want {
		t.Errorf("service message %q, want %q", r.Field(3), want)
	}
}

func TestSessionAndAlertAreAcknowledged(t *testing.T) {
	m := startMock(t)
	c := dial(t, m.open(t, "run-session"))
	if r := c.call(session(1, "pw")); r.Op != ucpmsg.OpSession || r.Field(1) != ucpmsg.Ack {
		t.Errorf("session: got %v", r.Fields)
	}
	alert := ucpmsg.Message{TRN: 2, Kind: ucpmsg.Operation, Op: ucpmsg.OpAlert, Fields: []string{"0000000001", "0539"}}
	if r := c.call(alert); r.Op != ucpmsg.OpAlert || r.Field(1) != ucpmsg.Ack {
		t.Errorf("alert: got %v", r.Fields)
	}
}

// Every refusal the protocol defines, each caused by changing one field of an otherwise good message.
func TestSubmitRefusalsCarryTheProtocolsErrorCodes(t *testing.T) {
	long := submit(5, "0000000001", strings.Repeat("x", maxTextLen+1))
	badAdC := submit(6, "12AB", "hello")
	badType := submit(7, "0000000001", "hello")
	badType.Fields[fieldMT-1] = "9"
	badText := submit(8, "0000000001", "hello")
	badText.Fields[fieldMsg-1] = "ZZ"
	cases := []struct {
		name string
		msg  ucpmsg.Message
		code string
	}{
		{"message too long", long, codeTooLong},
		{"address not numeric", badAdC, codeAdCInvalid},
		{"message type unknown", badType, codeTypeNotSupp},
		{"text not hex", badText, codeSyntax},
		{"operation not supported", ucpmsg.Message{TRN: 9, Kind: ucpmsg.Operation, Op: 55, Fields: []string{"x"}}, codeUnsupported},
	}
	m := startMock(t)
	c := dial(t, m.open(t, "run-refusals"))
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := c.call(tc.msg)
			wantNak(t, r, tc.code)
			if r.TRN != tc.msg.TRN || r.Op != tc.msg.Op {
				t.Errorf("answered transaction %d operation %d, want %d and %d", r.TRN, r.Op, tc.msg.TRN, tc.msg.Op)
			}
		})
	}
}

func TestDamagedFramesAreAnsweredNotDropped(t *testing.T) {
	m := startMock(t)
	c := dial(t, m.open(t, "run-damaged"))
	good := submit(11, "0000000001", "hello").Pack()
	bad := append([]byte(nil), good...)
	bad[16] ^= 0x01 // one digit of the address
	c.send(bad)
	r := c.recv()
	wantNak(t, r, codeChecksum)
	if r.TRN != 11 {
		t.Errorf("checksum refusal on transaction %d, want 11", r.TRN)
	}
	c.send([]byte{ucpmsg.STX, 'x', 'y', ucpmsg.ETX})
	wantNak(t, c.recv(), codeSyntax)
	if r := c.call(submit(12, "0000000001", "again")); r.Field(1) != ucpmsg.Ack {
		t.Errorf("the connection must still work after a refusal, got %v", r.Fields)
	}
}

// An oversize frame is an observable refusal: an event recorded by size alone, with no content,
// and a negative acknowledgement on its transaction number - not a silent drop.
func TestOversizeFrameIsRefusedNotDropped(t *testing.T) {
	m := startMock(t)
	c := dial(t, m.open(t, "run-oversize"))
	// MaxFrame + 1 bytes with no end byte: ReadFrame runs past the limit and refuses the frame.
	frame := append([]byte{ucpmsg.STX, '0', '7'}, bytes.Repeat([]byte("x"), ucpmsg.MaxFrame-2)...)
	if len(frame) != ucpmsg.MaxFrame+1 {
		t.Fatalf("test frame is %d bytes, want %d", len(frame), ucpmsg.MaxFrame+1)
	}
	c.send(frame)
	r := c.recv()
	wantNak(t, r, codeSyntax)
	if r.TRN != 7 {
		t.Errorf("negative acknowledgement on transaction %d, want 7", r.TRN)
	}
	// the frame is an event, recorded by size alone and with no content
	var got map[string]any
	for _, e := range m.collect(t, "request.received") {
		if e["kind"] == "request.received" {
			got = e
		}
	}
	if got == nil {
		t.Fatal("no request.received event for the oversize frame")
	}
	payload, _ := got["payload"].(map[string]any)
	if payload["size"] != float64(len(frame)) || payload["redacted"] != true {
		t.Errorf("payload %v, want redacted with size %d", payload, len(frame))
	}
	if payload["digest"] != emptyDigest {
		t.Errorf("digest %v is not the fixed digest of nothing (%s)", payload["digest"], emptyDigest)
	}
	if _, has := payload["fields"]; has {
		t.Errorf("payload %v: an oversize frame carries size only, no fields", payload)
	}
	if got["summary"] != fmt.Sprintf("unreadable frame (%d bytes)", len(frame)) {
		t.Errorf("summary %v, want the frame size only", got["summary"])
	}
}

// reject_submit names the error every submission is answered with; this is its test and its
// negative control: the same message is accepted before the setting and after a reset.
func TestRejectSubmitSettingForcesTheDeclaredError(t *testing.T) {
	m := startMock(t)
	c := dial(t, m.open(t, "run-reject"))
	if r := c.call(submit(1, "0000000001", "hello")); r.Field(1) != ucpmsg.Ack {
		t.Fatalf("before the setting: %v", r.Fields)
	}
	if status, doc := m.set(t, "run-reject", map[string]any{"reject_submit": "07"}); status != http.StatusOK {
		t.Fatalf("set: %d %v", status, doc)
	}
	wantNak(t, c.call(submit(2, "0000000001", "hello")), codeAuth)
	if status, _ := m.control(t, http.MethodPost, "/_mock/v1/scopes/run-reject/reset", nil); status != http.StatusNoContent {
		t.Fatalf("reset: %d", status)
	}
	if r := c.call(submit(3, "0000000001", "hello")); r.Field(1) != ucpmsg.Ack {
		t.Errorf("after the reset: %v", r.Fields)
	}
}

func TestRejectSubmitCodesAreAllDeclaredAndAllServed(t *testing.T) {
	m := startMock(t)
	c := dial(t, m.open(t, "run-codes"))
	for _, code := range rejectCodes() {
		if status, doc := m.set(t, "run-codes", map[string]any{"reject_submit": code}); status != http.StatusOK {
			t.Fatalf("code %s is not accepted: %d %v", code, status, doc)
		}
		wantNak(t, c.call(submit(3, "0000000001", "hello")), code)
	}
}

func TestSettingsAreRefusedWithTheProtocolOfRefusals(t *testing.T) {
	m := startMock(t)
	m.open(t, "run-settings")
	cases := []struct {
		name     string
		body     map[string]any
		status   int
		reason   string
		wantList bool
	}{
		{"unknown name", map[string]any{"no_such": 1}, http.StatusUnprocessableEntity, "setting-unknown", true},
		{"code not declared", map[string]any{"reject_submit": "99"}, http.StatusUnprocessableEntity, "setting-out-of-range", true},
		{"wrong type", map[string]any{"reject_submit": 7}, http.StatusUnprocessableEntity, "setting-type-invalid", false},
		{"latency out of range", map[string]any{"latency_ms": 99999}, http.StatusUnprocessableEntity, "setting-out-of-range", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status, doc := m.set(t, "run-settings", c.body)
			if status != c.status || doc["reason_code"] != c.reason {
				t.Errorf("got %d %v, want %d %s", status, doc, c.status, c.reason)
			}
			if _, has := doc["allowed"]; has != c.wantList {
				t.Errorf("allowed list present = %v, want %v", has, c.wantList)
			}
		})
	}
}

func TestDeliveryNotificationFollowsAnAcceptedSubmission(t *testing.T) {
	cases := []struct{ setting, dst, rsn string }{
		{notifyDelivered, dstDelivered, rsnDelivered},
		{notifyNotDeliver, dstNotDeliv, rsnNotDeliv},
	}
	for _, tc := range cases {
		t.Run(tc.setting, func(t *testing.T) {
			m := startMock(t)
			c := dial(t, m.open(t, "run-notify"))
			if status, doc := m.set(t, "run-notify", map[string]any{"delivery_notification": tc.setting}); status != http.StatusOK {
				t.Fatalf("set: %d %v", status, doc)
			}
			if r := c.call(submit(3, "0000000001", "hello")); r.Field(1) != ucpmsg.Ack {
				t.Fatalf("submission: %v", r.Fields)
			}
			n := c.recv()
			if n.Kind != ucpmsg.Operation || n.Op != ucpmsg.OpNotification || n.Field(fieldDst) != tc.dst || n.Field(fieldRsn) != tc.rsn {
				t.Fatalf("notification %c/%02d %v, want operation 53 with status %s and reason %s", n.Kind, n.Op, n.Fields, tc.dst, tc.rsn)
			}
			if n.Field(fieldAdC) != probeOriginator || n.Field(fieldOAdC) != "0000000001" {
				t.Errorf("notification is addressed %q from %q, want it back to the originator", n.Field(fieldAdC), n.Field(fieldOAdC))
			}
			// The client answers a notification with a result; the mock records it and says nothing.
			c.send(ucpmsg.Message{TRN: n.TRN, Kind: ucpmsg.Result, Op: ucpmsg.OpNotification, Fields: []string{ucpmsg.Ack, "", ""}}.Pack())
			if r := c.call(submit(4, "0000000001", "again")); r.TRN != 4 {
				t.Errorf("after the result the next answer is for transaction %d, want 4", r.TRN)
			}
		})
	}
}

func TestNoNotificationWhenTheSubmissionIsRefusedOrNotAsked(t *testing.T) {
	m := startMock(t)
	c := dial(t, m.open(t, "run-nonotify"))
	if r := c.call(submit(1, "0000000001", "hello")); r.Field(1) != ucpmsg.Ack {
		t.Fatalf("%v", r.Fields)
	}
	m.set(t, "run-nonotify", map[string]any{"delivery_notification": notifyDelivered, "reject_submit": "04"})
	wantNak(t, c.call(submit(2, "0000000001", "hello")), codeNotAllowed)
	// Nothing was sent unasked: the next frame on the wire answers the next call.
	m.set(t, "run-nonotify", map[string]any{"delivery_notification": notifyOff, "reject_submit": rejectNone})
	if r := c.call(submit(3, "0000000001", "hello")); r.TRN != 3 {
		t.Errorf("got an unasked frame for transaction %d before the answer to 3", r.TRN)
	}
}

func TestEventsRecordFramesWithoutTheirContent(t *testing.T) {
	m := startMock(t)
	c := dial(t, m.open(t, "run-events"))
	c.call(submit(1, "0000000001", "private words"))
	evs := m.collect(t, "response.sent")
	var recv, sent map[string]any
	for _, e := range evs {
		switch e["kind"] {
		case "request.received":
			recv = e
		case "response.sent":
			sent = e
		}
	}
	if recv == nil || sent == nil {
		t.Fatalf("missing events: %s", summarize(evs))
	}
	rf := recv["payload"].(map[string]any)["fields"].(map[string]any)
	if rf["operation"] != "51" || rf["role"] != "O" || rf["text_length"] != float64(len("private words")) {
		t.Errorf("request fields %v", rf)
	}
	sf := sent["payload"].(map[string]any)["fields"].(map[string]any)
	if sf["ack"] != "A" || sent["outcome"] != "ok" {
		t.Errorf("response %v outcome %v", sf, sent["outcome"])
	}
}

func TestRejectionIsAFaultEvent(t *testing.T) {
	m := startMock(t)
	c := dial(t, m.open(t, "run-fault"))
	m.set(t, "run-fault", map[string]any{"reject_submit": "05"})
	c.call(submit(1, "0000000001", "hello"))
	var fault, sent map[string]any
	for _, e := range m.collect(t, "response.sent") {
		switch e["kind"] {
		case "fault.injected":
			fault = e
		case "response.sent":
			sent = e
		}
	}
	if fault == nil || fault["fault"] != "reject_submit" || sent["outcome"] != "fault" {
		t.Errorf("fault event %v, response %v", fault, sent)
	}
	if code := sent["payload"].(map[string]any)["fields"].(map[string]any)["error_code"]; code != "05" {
		t.Errorf("error_code %v, want 05", code)
	}
}

func TestClosedScopeAnswersNothing(t *testing.T) {
	m := startMock(t)
	addr := m.open(t, "run-close")
	if status, _ := m.control(t, http.MethodDelete, "/_mock/v1/scopes/run-close", nil); status != http.StatusNoContent {
		t.Fatalf("close: %d", status)
	}
	if c, err := net.DialTimeout("tcp", addr, wait); err == nil {
		_ = c.Close() // the listener must be gone; this connection should not have been made
		t.Error("the listener still accepts after the scope closed")
	}
}
