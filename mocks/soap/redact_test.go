package soapmock

import (
	"encoding/json"
	"strings"
	"testing"
)

// secretValue must never appear anywhere in an event or in the log.
const secretValue = "example-credential-that-must-stay-out"

// TestCredentialElementIsRedactedInEvents sends a request whose accessToken element and whose
// Security header carry credentials: neither value reaches an event or the log, while the
// ordinary elements still show.
func TestCredentialElementIsRedactedInEvents(t *testing.T) {
	e := newEnv(t)
	e.events()
	header := `<wsse:Security xmlns:wsse="urn:example:security"><wsse:Password>` + secretValue + `</wsse:Password></wsse:Security>`
	e.post("/soap", ctype11, "", envelope11(header, chargeBody(secretValue)))
	var all strings.Builder
	var params map[string]any
	for _, ev := range e.events() {
		line, _ := json.Marshal(ev)
		all.Write(line)
		if ev["kind"] == "request.received" {
			params = ev["payload"].(map[string]any)["fields"].(map[string]any)["parameters"].(map[string]any)
		}
	}
	if strings.Contains(all.String(), secretValue) || strings.Contains(e.logs.String(), secretValue) {
		t.Fatalf("a credential reached an event or the log:\n%s\n%s", all.String(), e.logs.String())
	}
	if params["accessToken"] != "[redacted]" {
		t.Errorf("accessToken = %v, want [redacted]", params["accessToken"])
	}
	if params["accountRef"] != "acct-example-1" || params["currency"] != "EUR" {
		t.Errorf("ordinary elements missing from parameters: %v", params)
	}
}

func TestIsCredentialName(t *testing.T) {
	for name, want := range map[string]bool{
		"password": true, "Password": true, "userPassword": true, "accessToken": true, "access_token": true,
		"apiKey": true, "APIKey": true, "api-key": true, "secret": true, "clientSecret": true, "pin": true,
		"signature": true, "Authorization": true, "privateKey": true, "pwd": true,
		"accountRef": false, "amount": false, "currency": false, "keyword": false, "shipping": false,
		"transactionId": false, "monkey": false, "description": false,
	} {
		if got := isCredentialName(name); got != want {
			t.Errorf("isCredentialName(%q) = %v, want %v", name, got, want)
		}
	}
}
