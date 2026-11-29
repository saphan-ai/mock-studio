package soapmock

import (
	"log"
	"net/http"
	"strings"
	"testing"
)

func TestBundledWSDLLoads(t *testing.T) {
	s, err := parseWSDL(bundledWSDL)
	if err != nil {
		t.Fatal(err)
	}
	if !s.V11 || !s.V12 {
		t.Errorf("bindings: 1.1=%v 1.2=%v, want both", s.V11, s.V12)
	}
	if got := strings.Join(s.operationNames(), ","); got != "Charge,QueryCharge" {
		t.Errorf("operations = %s", got)
	}
	op := s.route(qname{ns: nsSvc, local: "ChargeRequest"}, "")
	if op == nil || op.Name != "Charge" || !op.Actions["urn:example:charge:v1/Charge"] {
		t.Fatalf("Charge not routed or its SOAPAction missing: %+v", op)
	}
	f := op.fault("InsufficientBalance")
	if f == nil || f.Code != "Client" || !strings.Contains(f.Detail, "InsufficientBalanceFault") {
		t.Errorf("declared fault = %+v", f)
	}
	if s.route(qname{ns: "urn:other", local: "ChargeRequest"}, "") != nil {
		t.Error("a Body element in another namespace was routed by local name alone")
	}
}

func TestWSDLRefusals(t *testing.T) {
	for name, doc := range map[string]string{
		"not xml":         "hello",
		"wrong root":      `<a:b xmlns:a="urn:x"/>`,
		"no operation":    `<wsdl:definitions xmlns:wsdl="` + nsWSDL + `"/>`,
		"no soap binding": `<wsdl:definitions xmlns:wsdl="` + nsWSDL + `" xmlns:t="urn:t"><wsdl:message name="M"><wsdl:part name="p" element="t:E"/></wsdl:message><wsdl:portType name="P"><wsdl:operation name="O"><wsdl:input message="t:M"/></wsdl:operation></wsdl:portType></wsdl:definitions>`,
	} {
		if _, err := parseWSDL([]byte(doc)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := Start(Config{ControlAddr: "127.0.0.1:0", WSDL: []byte("hello")}); err == nil {
		t.Error("Start accepted a document that is not a WSDL")
	}
}

// A WSDL with one binding only: the other version is refused with a fault, not served.
func TestWSDLWithOneBindingRefusesTheOtherVersion(t *testing.T) {
	doc := `<wsdl:definitions xmlns:wsdl="` + nsWSDL + `" xmlns:soap="` + nsBind11 + `" xmlns:t="urn:t" targetNamespace="urn:t">
<wsdl:message name="PingIn"><wsdl:part name="p" element="t:Ping"/></wsdl:message>
<wsdl:message name="PingOut"><wsdl:part name="p" element="t:Pong"/></wsdl:message>
<wsdl:portType name="P"><wsdl:operation name="Ping"><wsdl:input message="t:PingIn"/><wsdl:output message="t:PingOut"/></wsdl:operation></wsdl:portType>
<wsdl:binding name="B" type="t:P"><soap:binding style="document" transport="http://schemas.xmlsoap.org/soap/http"/>
<wsdl:operation name="Ping"><soap:operation soapAction="ping"/></wsdl:operation></wsdl:binding>
</wsdl:definitions>`
	e := newEnvWSDL(t, []byte(doc))
	ping := `<t:Ping xmlns:t="urn:t"/>`
	st, _, body := e.post("/", ctype11, "", envelope11("", ping))
	if st != http.StatusOK || !strings.Contains(body, `<Pong xmlns="urn:t"/>`) {
		t.Errorf("1.1: %d %s (want the generated empty Pong)", st, body)
	}
	st, _, body = e.post("/", ctype12, "", envelope12("", ping))
	if st != http.StatusInternalServerError || !strings.Contains(body, "no SOAP 1.2 binding") {
		t.Errorf("1.2: %d %s", st, body)
	}
	// With no fault declared, the setting has nothing to return.
	e.setSettings(jm{"insufficient_balance": true})
	if st, _, _ := e.post("/", ctype11, "", envelope11("", ping)); st != http.StatusOK {
		t.Errorf("an operation declaring no fault answered %d with the setting on", st)
	}
}

func TestStartRefusesANonLoopbackControlAddress(t *testing.T) {
	if _, err := Start(Config{ControlAddr: "0.0.0.0:0", Logger: log.Default()}); err == nil {
		t.Error("a non-loopback control address was accepted")
	}
}
