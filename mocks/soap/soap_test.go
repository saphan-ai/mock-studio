package soapmock

import (
	"net/http"
	"strings"
	"testing"
)

func queryBody() string {
	return `<c:QueryChargeRequest xmlns:c="` + nsSvc + `"><c:transactionId>txn-example-0001</c:transactionId></c:QueryChargeRequest>`
}

func TestChargeAnswers11And12FromTheExample(t *testing.T) {
	e := newEnv(t)
	cases := []struct {
		name, ctype, reqXML, wantEnvelope string
	}{
		{"1.1", ctype11, envelope11("", chargeBody("tok-example-1")), `<soapenv:Envelope xmlns:soapenv="` + ns11 + `">`},
		{"1.2", ctype12, envelope12("", chargeBody("tok-example-1")), `<env:Envelope xmlns:env="` + ns12 + `">`},
	}
	for _, c := range cases {
		st, h, body := e.post("/soap", c.ctype, "", c.reqXML)
		if st != http.StatusOK {
			t.Fatalf("%s: status %d: %s", c.name, st, body)
		}
		if got := h.Get("Content-Type"); got != c.ctype {
			t.Errorf("%s: Content-Type %q, want %q", c.name, got, c.ctype)
		}
		for _, want := range []string{c.wantEnvelope, `<ChargeResponse xmlns="` + nsSvc + `">`, `<transactionId>txn-example-0001</transactionId>`, `<status>CHARGED</status>`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: answer lacks %q:\n%s", c.name, want, body)
			}
		}
	}
}

func TestRoutesByBodyElementOrBySOAPAction(t *testing.T) {
	e := newEnv(t)
	// The Body child names the operation even when the SOAPAction names another.
	_, _, body := e.post("/soap", ctype11, `"urn:example:charge:v1/Charge"`, envelope11("", queryBody()))
	if !strings.Contains(body, "<QueryChargeResponse") {
		t.Errorf("the Body element did not win over the SOAPAction:\n%s", body)
	}
	// A Body child no operation names is routed by the SOAPAction.
	unknown := `<x:Anything xmlns:x="urn:other"/>`
	_, _, body = e.post("/soap", ctype11, `"urn:example:charge:v1/QueryCharge"`, envelope11("", unknown))
	if !strings.Contains(body, "<QueryChargeResponse") {
		t.Errorf("the SOAPAction did not route an unknown Body element:\n%s", body)
	}
	// SOAP 1.2 carries the action in the Content-Type.
	_, _, body = e.post("/soap", ctype12+`; action="urn:example:charge:v1/QueryCharge"`, "", envelope12("", unknown))
	if !strings.Contains(body, "<QueryChargeResponse") {
		t.Errorf("the SOAP 1.2 action parameter did not route:\n%s", body)
	}
	// Neither names an operation: a Client fault that lists what the WSDL declares.
	st, _, body := e.post("/soap", ctype11, "", envelope11("", unknown))
	if st != http.StatusInternalServerError || !strings.Contains(body, "<faultcode>soapenv:Client</faultcode>") || !strings.Contains(body, "Charge, QueryCharge") {
		t.Errorf("unknown operation: status %d, body %s", st, body)
	}
}

func TestSettingOffAnswersNormallyAndOnlyDeclaringOperationsFault(t *testing.T) {
	e := newEnv(t)
	if st, _, body := e.post("/soap", ctype11, "", envelope11("", chargeBody("t"))); st != http.StatusOK {
		t.Fatalf("default: status %d: %s", st, body)
	}
	e.setSettings(jm{"insufficient_balance": true})
	// QueryCharge declares no InsufficientBalance fault, so the setting leaves it alone.
	if st, _, body := e.post("/soap", ctype11, "", envelope11("", queryBody())); st != http.StatusOK {
		t.Fatalf("an operation without the fault answered %d: %s", st, body)
	}
	if st, _, _ := e.post("/soap", ctype11, "", envelope11("", chargeBody("t"))); st != http.StatusInternalServerError {
		t.Fatalf("Charge with the setting on answered %d, want 500", st)
	}
	if st, _, out := e.control("POST", "/scopes/"+e.runID+"/reset", nil); st != http.StatusNoContent {
		t.Fatalf("reset: %d %v", st, out)
	}
	if st, _, body := e.post("/soap", ctype11, "", envelope11("", chargeBody("t"))); st != http.StatusOK {
		t.Fatalf("after reset: status %d: %s", st, body)
	}
}

func TestSOAP12FaultCarriesTheSubcode(t *testing.T) {
	e := newEnv(t)
	e.setSettings(jm{"insufficient_balance": true})
	_, _, body := e.post("/soap", ctype12, "", envelope12("", chargeBody("t")))
	if !strings.Contains(body, `<env:Subcode><env:Value xmlns:f="`+nsSvc+`">f:InsufficientBalance</env:Value></env:Subcode>`) {
		t.Errorf("no Subcode naming the declared fault:\n%s", body)
	}
}

func TestMalformedCallsAreFaultsNotCrashes(t *testing.T) {
	e := newEnv(t)
	cases := []struct{ name, body, want string }{
		{"not xml", "hello", "soapenv:Client"},
		{"empty", "", "soapenv:Client"},
		{"foreign root", `<a:Root xmlns:a="urn:other"/>`, "soapenv:VersionMismatch"},
		{"no body", `<e:Envelope xmlns:e="` + ns11 + `"></e:Envelope>`, "soapenv:Client"},
		{"truncated", `<e:Envelope xmlns:e="` + ns11 + `"><e:Body><x/>`, "soapenv:Client"},
	}
	for _, c := range cases {
		st, _, body := e.post("/soap", ctype11, "", c.body)
		if st != http.StatusInternalServerError || !strings.Contains(body, c.want) {
			t.Errorf("%s: status %d, body %s (want a fault with %s)", c.name, st, body, c.want)
		}
	}
}

func TestGETServesTheWSDLPointedAtTheListener(t *testing.T) {
	e := newEnv(t)
	st, h, body := e.get("/?wsdl")
	if st != http.StatusOK || !strings.HasPrefix(h.Get("Content-Type"), "text/xml") {
		t.Fatalf("GET ?wsdl: %d %q", st, h.Get("Content-Type"))
	}
	if strings.Contains(body, "example.invalid") || !strings.Contains(body, `location="`+e.base+`/soap"`) {
		t.Errorf("service addresses not rewritten to %s:\n%s", e.base, body)
	}
	if st, _, _ := e.get("/nothing-here"); st != http.StatusNotFound {
		t.Errorf("GET unknown path: %d, want 404", st)
	}
	req, _ := http.NewRequest("DELETE", e.base+"/soap", nil)
	if st, _, _ := e.roundTrip(req); st != http.StatusMethodNotAllowed {
		t.Errorf("DELETE: %d, want 405", st)
	}
}

func TestSettingsAreValidatedAndScopesAreIsolated(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct {
		body jm
		want string
	}{
		{jm{"nope": true}, "setting-unknown"},
		{jm{"insufficient_balance": "yes"}, "setting-type-invalid"},
		{jm{"latency_ms": 20000}, "setting-out-of-range"},
	} {
		st, _, out := e.control("PUT", "/scopes/"+e.runID+"/settings", c.body)
		if st != http.StatusUnprocessableEntity || out["reason_code"] != c.want {
			t.Errorf("%v: %d %v, want 422 %s", c.body, st, out, c.want)
		}
	}
	// A second run keeps its own settings.
	other := e.open("run-other-" + randomHex(2))
	e.setSettings(jm{"insufficient_balance": true})
	req, _ := http.NewRequest("POST", other+"/soap", strings.NewReader(envelope11("", chargeBody("t"))))
	if st, _, body := e.roundTrip(req); st != http.StatusOK {
		t.Errorf("the second run answered %d (settings leaked across runs): %s", st, body)
	}
	if st, _, _ := e.control("POST", "/scopes/nobody-here/reset", nil); st != http.StatusNotFound {
		t.Errorf("reset of an unknown run: %d, want 404", st)
	}
}

func TestEventsCarryTheOperationAndTheOutcome(t *testing.T) {
	e := newEnv(t)
	e.events() // drop scope.opened
	e.setSettings(jm{"insufficient_balance": true})
	e.post("/soap", ctype12, "", envelope12("", chargeBody("t")))
	var kinds []string
	var received, sent jm
	for _, ev := range e.events() {
		k, _ := ev["kind"].(string)
		kinds = append(kinds, k)
		switch k {
		case "request.received":
			received = ev
		case "response.sent":
			sent = ev
		}
	}
	if got := strings.Join(kinds, ","); got != "scenario.set,request.received,fault.injected,response.sent" {
		t.Errorf("event kinds = %s", got)
	}
	fields := received["payload"].(map[string]any)["fields"].(map[string]any)
	if fields["operation"] != "Charge" || fields["soap_version"] != "1.2" || fields["method"] != "POST" {
		t.Errorf("request fields = %v", fields)
	}
	if sent["outcome"] != "fault" || sent["fault"] != "insufficient_balance" {
		t.Errorf("response event = %v", sent)
	}
}
