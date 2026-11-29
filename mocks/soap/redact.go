package soapmock

import (
	"net/http"
	"strings"
	"unicode"
)

const (
	maxSafeValue = 256
	redacted     = "[redacted]"
)

// credentialSubstrings are fragments that make an element name a credential name wherever they
// sit in it; credentialWords are short words that count only as a whole word of the name
// ("accessKey" has the word "key"; "keyword" and "shipping" do not).
var (
	credentialSubstrings = []string{"password", "passwd", "passcode", "secret", "token", "apikey", "credential", "signature", "authorization", "privatekey"}
	credentialWords      = map[string]bool{"pin": true, "key": true, "auth": true, "pwd": true, "cvv": true}
)

// isCredentialName reports whether an XML element's local name names a credential.
func isCredentialName(name string) bool {
	lower := strings.ToLower(name)
	for _, frag := range credentialSubstrings {
		if strings.Contains(lower, frag) {
			return true
		}
	}
	for _, w := range nameWords(name) {
		if credentialWords[w] {
			return true
		}
	}
	return false
}

// nameWords splits an element name into lower-case words at case changes and non-letters.
func nameWords(name string) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	runes := []rune(name)
	for i, r := range runes {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
		case unicode.IsUpper(r) && i > 0 && (unicode.IsLower(runes[i-1]) || unicode.IsDigit(runes[i-1]) ||
			(i+1 < len(runes) && unicode.IsUpper(runes[i-1]) && unicode.IsLower(runes[i+1]))):
			flush()
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
	}
	flush()
	return words
}

// requestPayload is the payload of a request.received event: the declared safe fields only. The
// leaf elements of the Body ride in "parameters", a credential-named one with its value replaced
// by "[redacted]"; no header (HTTP or SOAP) is ever read into an event.
func requestPayload(r *http.Request, req *request, op *operation) map[string]any {
	fields := map[string]any{"method": r.Method, "path": r.URL.Path}
	if req != nil && req.version != vUnknown {
		fields["soap_version"] = req.version.String()
	}
	if op != nil {
		fields["operation"] = op.Name
	}
	if req != nil && len(req.params) > 0 {
		params := make(map[string]string, len(req.params))
		for _, name := range req.order {
			v := req.params[name]
			if isCredentialName(name) {
				v = redacted
			} else if len(v) > maxSafeValue {
				v = v[:maxSafeValue]
			}
			params[name] = v
		}
		fields["parameters"] = params
	}
	return map[string]any{"redacted": false, "fields": fields}
}
