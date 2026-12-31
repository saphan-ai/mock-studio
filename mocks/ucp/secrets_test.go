package ucpmock

import (
	"strings"
	"testing"

	"github.com/saphan-ai/mock-studio/mocks/ucp/ucpmsg"
)

// The password of a session (operation 60), the new password and the text of a message reach
// neither an event nor the log, in the clear or in the hex form the wire carries them in.
func TestPasswordAndTextNeverReachEventsOrLog(t *testing.T) {
	const (
		password    = "Sup3rSecretPw"
		newPassword = "An0therSecretPw"
		text        = "private words 4711"
	)
	m := startMock(t)
	c := dial(t, m.open(t, "run-redaction"))
	open := session(1, password)
	open.Fields[fieldNewPass-1] = ucpmsg.EncodeText(newPassword)
	if r := c.call(open); r.Field(1) != ucpmsg.Ack {
		t.Fatalf("session: %v", r.Fields)
	}
	if r := c.call(submit(2, "0000000001", text)); r.Field(1) != ucpmsg.Ack {
		t.Fatalf("submit: %v", r.Fields)
	}
	evs := m.collect(t, "response.sent", "response.sent")
	var wire strings.Builder
	for _, e := range evs {
		wire.WriteString(summarize(events{e}))
		wire.WriteString(toJSON(t, e))
	}
	for _, secret := range []string{password, newPassword, text} {
		for _, form := range []string{secret, ucpmsg.EncodeText(secret), strings.ToLower(ucpmsg.EncodeText(secret))} {
			if strings.Contains(wire.String(), form) {
				t.Errorf("an event repeats %q", form)
			}
			if strings.Contains(m.log.String(), form) {
				t.Errorf("the log repeats %q:\n%s", form, m.log.String())
			}
		}
	}
	if !strings.Contains(m.log.String(), masked) {
		t.Errorf("the log never says a field was withheld, so a frame was not logged:\n%s", m.log.String())
	}
}

func TestMaskedFieldsWithholdsOnlyWhatIsSecret(t *testing.T) {
	got := maskedFields(session(1, "pw"))
	if got[fieldPassword-1] != masked || got[fieldSessionTyp-1] != "1" || got[0] != probeOriginator {
		t.Errorf("session fields %v: want the password withheld and the rest kept", got)
	}
	sub := maskedFields(submit(2, "0000000001", "hello"))
	if sub[fieldMsg-1] != masked || sub[fieldAdC-1] != masked || sub[fieldMT-1] != mtAlpha {
		t.Errorf("submit fields %v: want numbers and text withheld, the message type kept", sub)
	}
}
