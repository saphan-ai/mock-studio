package soapmock

import (
	"net/http"
	"strings"
	"testing"
)

// TestInsufficientBalanceFault11 turns the insufficient-balance setting on and sends a charge
// request over SOAP 1.1: the answer is the fault the WSDL declares, with HTTP 500.
func TestInsufficientBalanceFault11(t *testing.T) {
	e := newEnv(t)
	e.setSettings(jm{"insufficient_balance": true})
	st, h, body := e.post("/soap", ctype11, `"urn:example:charge:v1/Charge"`, envelope11("", chargeBody("tok-example-1")))
	if st != http.StatusInternalServerError {
		t.Fatalf("HTTP status = %d, want 500; body %s", st, body)
	}
	if !strings.HasPrefix(h.Get("Content-Type"), "text/xml") {
		t.Errorf("Content-Type = %q, want text/xml", h.Get("Content-Type"))
	}
	for _, want := range []string{
		`<soapenv:Fault>`,
		`<faultcode>soapenv:Client</faultcode>`,
		`<faultstring>The balance is too low for this charge.</faultstring>`,
		`<detail>`,
		`<InsufficientBalanceFault xmlns="` + nsSvc + `">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("SOAP 1.1 fault lacks %q:\n%s", want, body)
		}
	}
}

// TestInsufficientBalanceFault12 is the same call over SOAP 1.2: Code and Reason, HTTP 500.
func TestInsufficientBalanceFault12(t *testing.T) {
	e := newEnv(t)
	e.setSettings(jm{"insufficient_balance": true})
	st, h, body := e.post("/soap", ctype12, "", envelope12("", chargeBody("tok-example-1")))
	if st != http.StatusInternalServerError {
		t.Fatalf("HTTP status = %d, want 500; body %s", st, body)
	}
	if !strings.HasPrefix(h.Get("Content-Type"), "application/soap+xml") {
		t.Errorf("Content-Type = %q, want application/soap+xml", h.Get("Content-Type"))
	}
	for _, want := range []string{
		`<env:Fault>`,
		`<env:Code><env:Value>env:Sender</env:Value>`,
		`<env:Reason><env:Text xml:lang="en">The balance is too low for this charge.</env:Text></env:Reason>`,
		`<env:Detail>`,
		`<InsufficientBalanceFault xmlns="` + nsSvc + `">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("SOAP 1.2 fault lacks %q:\n%s", want, body)
		}
	}
}
