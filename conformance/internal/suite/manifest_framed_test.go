package suite

import (
	"strings"
	"testing"
)

func framedManifest() *Manifest {
	m := &Manifest{
		Contract:  "mocks.adapter/v1",
		Name:      "framed-mock",
		Version:   "0.1.0",
		Protocols: []string{"tcp"},
		Control: struct {
			URL string `json:"url"`
		}{URL: "http://127.0.0.1:1"},
	}
	m.Conformance.Probe.TCP = &TCPProbe{
		Send:    "70696e67",
		Framing: &Framing{Start: "02", End: "03"},
	}
	return m
}

func TestFramingStartEqualsEndIsRefused(t *testing.T) {
	m := framedManifest()
	m.Conformance.Probe.TCP.Framing.End = "02"
	if problems := m.semanticProblems(); len(problems) == 0 {
		t.Fatal("start==end was accepted, want refused")
	}
}

func TestFramingEndByteInsideSendIsRefused(t *testing.T) {
	m := framedManifest()
	// end=03; body byte 03 → hex "03" inside send
	m.Conformance.Probe.TCP.Send = "70696e6703"
	if problems := m.semanticProblems(); len(problems) == 0 {
		t.Fatal("end byte inside send was accepted, want refused")
	}
}

func TestFramingNonHexTcpReplyIsRefused(t *testing.T) {
	m := framedManifest()
	m.Settings = []Setting{{
		Name:    "reply_mode",
		Type:    "string",
		Default: "echo",
		Effect:  &Effect{Protocol: "tcp", Value: "upper"},
	}}
	m.Settings[0].Effect.Expect.TCPReply = "PING"
	if problems := m.semanticProblems(); len(problems) == 0 {
		t.Fatal("non-hex tcp_reply with framing was accepted, want refused")
	}
}

func TestFramingEndByteRuleChecksTheDecodedBody(t *testing.T) {
	// end = 0x30, the digit '0': in the old hex-text world the end-byte rule collided with
	// any '0' digit in the hex text of send. The rule checks the decoded body instead.
	m := framedManifest()
	m.Conformance.Probe.TCP.Framing.End = "30"

	// Hex text "a30b" contains "30", but the decoded body is 0xa3 0x0b: no end byte.
	m.Conformance.Probe.TCP.Send = "a30b"
	if problems := m.semanticProblems(); len(problems) != 0 {
		t.Fatalf("end byte absent from the decoded body must be accepted: %v", problems)
	}

	// Decoded body 0xa3 0x0b 0x30 contains the end byte → refused.
	m.Conformance.Probe.TCP.Send = "a30b30"
	problems := m.semanticProblems()
	if len(problems) == 0 {
		t.Fatal("end byte inside the decoded body was accepted, want refused")
	}
	if len(problems) != 1 || !strings.Contains(problems[0], "end byte") {
		t.Fatalf("want the end-byte refusal, got %v", problems)
	}
}

func TestFramingTcpReplyIsLowerCaseEvenHex(t *testing.T) {
	newSetting := func(t *testing.T, reply string) *Manifest {
		t.Helper()
		m := framedManifest()
		m.Settings = []Setting{{
			Name:    "reply_mode",
			Type:    "string",
			Default: "echo",
			Allowed: []any{"echo", "upper"},
			Scope:   "run",
			Effect:  &Effect{Protocol: "tcp", Value: "upper"},
		}}
		m.Settings[0].Effect.Expect.TCPReply = reply
		return m
	}
	accepted := func(t *testing.T, m *Manifest) {
		t.Helper()
		if problems := m.semanticProblems(); len(problems) != 0 {
			t.Fatalf("tcp_reply accepted wanted: %v", problems)
		}
	}
	refused := func(t *testing.T, m *Manifest) {
		t.Helper()
		if problems := m.semanticProblems(); len(problems) == 0 {
			t.Fatal("tcp_reply was accepted, want refused")
		}
	}
	accepted(t, newSetting(t, "50494e47")) // lower-case even-length hex is fine
	refused(t, newSetting(t, "504"))       // odd length can not be decoded
	refused(t, newSetting(t, "50494E47"))  // upper case: the reply is compared as lower-case hex
	refused(t, newSetting(t, ""))          // empty is not hex
}
