package ucpmock

import (
	"fmt"
	"math"
	"sort"
)

// Names of the settings the manifest declares.
const (
	settingRejectSubmit = "reject_submit"
	settingLatency      = "latency_ms"
	settingNotification = "delivery_notification"
)

// Values of the settings that name a choice.
const (
	rejectNone       = "none"
	notifyOff        = "off"
	notifyDelivered  = "delivered"
	notifyNotDeliver = "not-delivered"
)

// Error codes of a negative acknowledgement, with the reason the protocol gives each. Only codes
// the author read in the EMI-UCP specification and could place with confidence are listed; a
// submission can be made to fail with any of them, and a protocol fault picks the matching one.
const (
	codeChecksum     = "01"
	codeSyntax       = "02"
	codeUnsupported  = "03"
	codeNotAllowed   = "04"
	codeBarred       = "05"
	codeAdCInvalid   = "06"
	codeAuth         = "07"
	codeLegitimation = "08"
	codeTypeNotSupp  = "23"
	codeTooLong      = "24"
)

var errorText = map[string]string{
	codeChecksum:     "Checksum error",
	codeSyntax:       "Syntax error",
	codeUnsupported:  "Operation not supported by system",
	codeNotAllowed:   "Operation not allowed",
	codeBarred:       "Call barring active",
	codeAdCInvalid:   "AdC invalid",
	codeAuth:         "Authentication failure",
	codeLegitimation: "Legitimisation code for all calls, failure",
	codeTypeNotSupp:  "Message type not supported by system",
	codeTooLong:      "Message too long",
}

// rejectCodes are the codes reject_submit may name, in order.
func rejectCodes() []string {
	out := make([]string, 0, len(errorText))
	for c := range errorText {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// runSettings is the parsed form of one run's settings, rebuilt whenever they change.
type runSettings struct {
	rejectSubmit string
	latency      int
	notification string
}

// problem is why a setting value was refused: a wrong shape is setting-type-invalid, a right
// shape with a value the mock will not serve is setting-out-of-range with the allowed list.
type problem struct {
	code    string
	msg     string
	allowed []string
}

// settingDef is one declared setting, decoded from the manifest so the mock cannot declare one
// thing and enforce another.
type settingDef struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Default any      `json:"default"`
	Allowed []any    `json:"allowed"`
	Minimum *float64 `json:"minimum"`
	Maximum *float64 `json:"maximum"`
}

func typeMatches(typ string, v any) bool {
	switch typ {
	case "integer":
		f, ok := v.(float64)
		return ok && f == math.Trunc(f)
	case "number":
		_, ok := v.(float64)
		return ok
	case "string":
		_, ok := v.(string)
		return ok
	default:
		_, ok := v.(bool)
		return ok
	}
}

// check judges one value against the declaration: type, then range, then the list of allowed values.
func (d settingDef) check(v any) *problem {
	if !typeMatches(d.Type, v) {
		return &problem{code: "setting-type-invalid", msg: fmt.Sprintf("The value of %q is not of type %s and the request was refused; send a %s.", d.Name, d.Type, d.Type)}
	}
	if f, ok := v.(float64); ok && d.Minimum != nil && d.Maximum != nil && (f < *d.Minimum || f > *d.Maximum) {
		return &problem{code: "setting-out-of-range", msg: fmt.Sprintf("The value %v of %q is outside %v..%v and the request was refused; send a value inside the range.", f, d.Name, *d.Minimum, *d.Maximum)}
	}
	if len(d.Allowed) > 0 {
		list := make([]string, len(d.Allowed))
		hit := false
		for i, a := range d.Allowed {
			list[i] = fmt.Sprint(a)
			hit = hit || a == v
		}
		if !hit {
			return &problem{code: "setting-out-of-range", msg: fmt.Sprintf("The value %v of %q is not an allowed value and the request was refused; use one of the allowed values.", v, d.Name), allowed: list}
		}
	}
	return nil
}

// parseSettings turns a validated settings map into its working form.
func parseSettings(raw map[string]any) runSettings {
	return runSettings{
		rejectSubmit: raw[settingRejectSubmit].(string),
		latency:      int(raw[settingLatency].(float64)),
		notification: raw[settingNotification].(string),
	}
}

func sortedNames(defs map[string]settingDef) []string {
	out := make([]string, 0, len(defs))
	for k := range defs {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
