package ucpmock

import (
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/saphan-ai/mock-studio/mocks/ucp/ucpmsg"
)

// Probe addresses are not numbers anyone owns: all zeros but the last digit.
const (
	probeRecipient  = "0000000001"
	probeOriginator = "0000000002"
	probeText       = "ping"
	probeTRN        = 1
)

// probeSubmit is the submission the manifest's conformance probe sends, built from the codec.
func probeSubmit() ucpmsg.Message {
	f := make([]string, fieldMsg)
	f[fieldAdC-1], f[fieldOAdC-1] = probeRecipient, probeOriginator
	f[fieldMT-1], f[fieldMsg-1] = mtAlpha, ucpmsg.EncodeText(probeText)
	return ucpmsg.Message{TRN: probeTRN, Kind: ucpmsg.Operation, Op: ucpmsg.OpSubmit, Fields: f}
}

// The manifest's probe and its declared effect are what the codec produces, byte for byte: the
// hex in the file is a copy of the codec's output, and this test keeps the copy from drifting.
func TestManifestProbeIsWhatTheCodecProduces(t *testing.T) {
	var doc struct {
		Settings []struct {
			Name   string `json:"name"`
			Effect struct {
				Value  string `json:"value"`
				Expect struct {
					TCPReply string `json:"tcp_reply"`
				} `json:"expect"`
			} `json:"effect"`
		} `json:"settings"`
		Conformance struct {
			Probe struct {
				TCP struct {
					Send    string `json:"send"`
					Framing struct {
						Start string `json:"start"`
						End   string `json:"end"`
					} `json:"framing"`
				} `json:"tcp"`
			} `json:"probe"`
		} `json:"conformance"`
	}
	if err := json.Unmarshal(manifestFile, &doc); err != nil {
		t.Fatal(err)
	}
	tcp := doc.Conformance.Probe.TCP
	if tcp.Framing.Start != "02" || tcp.Framing.End != "03" {
		t.Errorf("framing %+v, want STX 02 and ETX 03", tcp.Framing)
	}
	if want := hex.EncodeToString(probeSubmit().Body()); tcp.Send != want {
		t.Errorf("probe send\n got  %s\n want %s", tcp.Send, want)
	}
	for _, s := range doc.Settings {
		if s.Name != settingRejectSubmit {
			continue
		}
		want := hex.EncodeToString(nak(probeSubmit(), s.Effect.Value).Body())
		if s.Effect.Expect.TCPReply != want {
			t.Errorf("effect reply for %s=%s\n got  %s\n want %s", s.Name, s.Effect.Value, s.Effect.Expect.TCPReply, want)
		}
		return
	}
	t.Error("the manifest declares no reject_submit setting")
}
