package oauth2mock

import (
	"net/url"
	"regexp"
)

// redactedMarker stands where a value was withheld from an event or a log.
const redactedMarker = "[redacted]"

// secretName matches the names of fields that carry a credential.
var secretName = regexp.MustCompile(`(?i)(pass(word|wd|phrase)?|pin|secret|token|api[-_]?key|credential|authorization|cookie|session|bearer|private[-_]?key|assertion)`)

// safeFields are the names the manifest declares safe; a value is exported in clear only under one of them, and only
// when the name does not look like a credential.
var safeFields = map[string]bool{"method": true, "path": true, "grant_type": true, "client_id": true, "scope": true}

const (
	maxSafeValue = 256
	maxFields    = 16
	maxNameLen   = 64
)

// redact is what an event shows of one field's value: the value for a declared safe field, otherwise the marker.
func redact(name, value string) string {
	if safeFields[name] && !secretName.MatchString(name) {
		if len(value) > maxSafeValue {
			value = value[:maxSafeValue]
		}
		return value
	}
	return redactedMarker
}

// requestFields is the "fields" object of a request.received event. Every form parameter of the call passes through
// redact, so client_secret is withheld and only declared safe fields appear; no header is read.
func requestFields(method, path string, form url.Values) map[string]any {
	fields := map[string]any{"method": redact("method", method), "path": redact("path", path)}
	n := 0
	for name, vals := range form {
		if n++; n > maxFields {
			break
		}
		if len(name) > maxNameLen {
			name = name[:maxNameLen]
		}
		if _, taken := fields[name]; taken && (name == "method" || name == "path") {
			continue // a form field may not overwrite what the mock itself recorded
		}
		v := ""
		if len(vals) > 0 {
			v = vals[0]
		}
		if shown := redact(name, v); shown != redactedMarker {
			fields[name] = shown // a withheld field is left out, so an event never names a field the manifest does not declare
		}
	}
	return fields
}
