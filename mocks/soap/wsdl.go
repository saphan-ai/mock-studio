package soapmock

import (
	"encoding/xml"
	"fmt"
	"sort"
	"strings"
)

// Namespaces of WSDL 1.1, its two SOAP bindings, and the mock's own example extension.
const (
	nsWSDL    = "http://schemas.xmlsoap.org/wsdl/"
	nsBind11  = "http://schemas.xmlsoap.org/wsdl/soap/"
	nsBind12  = "http://schemas.xmlsoap.org/wsdl/soap12/"
	nsExample = "urn:mock-studio:wsdl-example:v1"
)

// The raw document, as encoding/xml reads it.
type wsdlDoc struct {
	XMLName    xml.Name      `xml:"http://schemas.xmlsoap.org/wsdl/ definitions"`
	Name       string        `xml:"name,attr"`
	TargetNS   string        `xml:"targetNamespace,attr"`
	Attrs      []xml.Attr    `xml:",any,attr"`
	Messages   []wsdlMessage `xml:"http://schemas.xmlsoap.org/wsdl/ message"`
	PortTypes  []wsdlPortTyp `xml:"http://schemas.xmlsoap.org/wsdl/ portType"`
	Bindings   []wsdlBinding `xml:"http://schemas.xmlsoap.org/wsdl/ binding"`
	Examples   []wsdlExample `xml:"urn:mock-studio:wsdl-example:v1 example"`
	FaultExamp []wsdlFaultEx `xml:"urn:mock-studio:wsdl-example:v1 fault"`
}

type wsdlMessage struct {
	Name  string `xml:"name,attr"`
	Parts []struct {
		Name    string `xml:"name,attr"`
		Element string `xml:"element,attr"`
	} `xml:"http://schemas.xmlsoap.org/wsdl/ part"`
}

type wsdlPortTyp struct {
	Name string `xml:"name,attr"`
	Ops  []struct {
		Name  string `xml:"name,attr"`
		Input struct {
			Message string `xml:"message,attr"`
		} `xml:"http://schemas.xmlsoap.org/wsdl/ input"`
		Output struct {
			Message string `xml:"message,attr"`
		} `xml:"http://schemas.xmlsoap.org/wsdl/ output"`
		Faults []struct {
			Name    string `xml:"name,attr"`
			Message string `xml:"message,attr"`
		} `xml:"http://schemas.xmlsoap.org/wsdl/ fault"`
	} `xml:"http://schemas.xmlsoap.org/wsdl/ operation"`
}

type wsdlBinding struct {
	Name string    `xml:"name,attr"`
	Type string    `xml:"type,attr"`
	B11  *struct{} `xml:"http://schemas.xmlsoap.org/wsdl/soap/ binding"`
	B12  *struct{} `xml:"http://schemas.xmlsoap.org/wsdl/soap12/ binding"`
	Ops  []struct {
		Name string `xml:"name,attr"`
		Op11 *struct {
			Action string `xml:"soapAction,attr"`
		} `xml:"http://schemas.xmlsoap.org/wsdl/soap/ operation"`
		Op12 *struct {
			Action string `xml:"soapAction,attr"`
		} `xml:"http://schemas.xmlsoap.org/wsdl/soap12/ operation"`
	} `xml:"http://schemas.xmlsoap.org/wsdl/ operation"`
}

type wsdlExample struct {
	Message string `xml:"message,attr"`
	Inner   string `xml:",innerxml"`
}

type wsdlFaultEx struct {
	Name   string `xml:"name,attr"`
	Code   string `xml:"code,attr"`
	Reason string `xml:"reason,attr"`
	Inner  string `xml:",innerxml"`
}

// qname is an element name with its namespace; ns is empty when the prefix could not be resolved.
type qname struct{ ns, local string }

// faultDef is one fault an operation declares, with the example the mock answers it with.
type faultDef struct {
	Name   string
	Code   string // "Client" or "Server": the party the fault blames, mapped to each SOAP version's code
	Reason string
	Detail string // the detail element, as XML carrying its own namespace declaration
}

// operation is one portType operation as the mock serves it.
type operation struct {
	Name    string
	Input   qname  // the Body child a request carries
	Output  qname  // the Body child the answer carries
	Example string // the answer's example message as XML; empty means an empty element is generated
	Faults  []faultDef
	Actions map[string]bool // every SOAPAction the bindings declare for it
}

// service is a loaded WSDL: what the mock needs to route and answer.
type service struct {
	Name     string
	TargetNS string
	Ops      []*operation
	V11, V12 bool // a binding for the SOAP version exists
	raw      []byte
}

// parseWSDL loads a WSDL 1.1 document. It refuses, by name, a document it cannot serve.
func parseWSDL(raw []byte) (*service, error) {
	var d wsdlDoc
	if err := xml.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("the WSDL is not a WSDL 1.1 document and was refused (%v); supply a wsdl:definitions document", err)
	}
	prefixes := map[string]string{}
	for _, a := range d.Attrs {
		switch {
		case a.Name.Space == "xmlns":
			prefixes[a.Name.Local] = a.Value
		case a.Name.Space == "" && a.Name.Local == "xmlns":
			prefixes[""] = a.Value
		}
	}
	resolve := func(v string) qname {
		prefix, local, ok := strings.Cut(v, ":")
		if !ok {
			return qname{ns: prefixes[""], local: v}
		}
		return qname{ns: prefixes[prefix], local: local}
	}
	local := func(v string) string { return resolve(v).local }

	msgElem := map[string]qname{}
	for _, m := range d.Messages {
		if len(m.Parts) > 0 && m.Parts[0].Element != "" {
			msgElem[m.Name] = resolve(m.Parts[0].Element)
		}
	}
	examples := map[string]string{}
	for _, e := range d.Examples {
		examples[local(e.Message)] = strings.TrimSpace(e.Inner)
	}
	faultEx := map[string]wsdlFaultEx{}
	for _, f := range d.FaultExamp {
		f.Inner = strings.TrimSpace(f.Inner)
		faultEx[f.Name] = f
	}

	s := &service{Name: d.Name, TargetNS: d.TargetNS, raw: raw}
	byName := map[string]*operation{}
	for _, pt := range d.PortTypes {
		for _, o := range pt.Ops {
			in, ok := msgElem[local(o.Input.Message)]
			if !ok {
				return nil, fmt.Errorf("the operation %q has an input message %q with no element part and was refused; this mock serves document/literal operations", o.Name, o.Input.Message)
			}
			op := &operation{Name: o.Name, Input: in, Output: msgElem[local(o.Output.Message)], Example: examples[local(o.Output.Message)], Actions: map[string]bool{}}
			if o.Output.Message != "" && op.Output.local == "" {
				return nil, fmt.Errorf("the operation %q has an output message %q with no element part and was refused; this mock serves document/literal operations", o.Name, o.Output.Message)
			}
			for _, f := range o.Faults {
				fd := faultDef{Name: f.Name, Code: "Server"}
				if ex, ok := faultEx[f.Name]; ok {
					fd.Code, fd.Reason, fd.Detail = ex.Code, ex.Reason, ex.Inner
				}
				if fd.Code != "Client" && fd.Code != "Server" {
					return nil, fmt.Errorf("the fault %q declares the code %q and was refused; use Client or Server", f.Name, fd.Code)
				}
				op.Faults = append(op.Faults, fd)
			}
			if _, dup := byName[o.Name]; dup {
				return nil, fmt.Errorf("the operation %q is declared twice and the WSDL was refused; this mock does not serve overloaded operations", o.Name)
			}
			byName[o.Name] = op
			s.Ops = append(s.Ops, op)
		}
	}
	if len(s.Ops) == 0 {
		return nil, fmt.Errorf("the WSDL declares no operation and was refused; supply a portType with at least one")
	}
	for _, b := range d.Bindings {
		s.V11 = s.V11 || b.B11 != nil
		s.V12 = s.V12 || b.B12 != nil
		for _, bo := range b.Ops {
			op := byName[bo.Name]
			if op == nil {
				continue
			}
			if bo.Op11 != nil {
				op.Actions[strings.TrimSpace(bo.Op11.Action)] = true
			}
			if bo.Op12 != nil {
				op.Actions[strings.TrimSpace(bo.Op12.Action)] = true
			}
		}
	}
	if !s.V11 && !s.V12 {
		return nil, fmt.Errorf("the WSDL has no SOAP 1.1 or SOAP 1.2 binding and was refused; supply at least one")
	}
	for _, op := range s.Ops {
		delete(op.Actions, "")
	}
	return s, nil
}

// route finds the operation a call names: by the first Body child element, else by SOAPAction.
func (s *service) route(body qname, action string) *operation {
	for _, op := range s.Ops {
		if body.local != "" && op.Input.local == body.local && (op.Input.ns == "" || body.ns == "" || op.Input.ns == body.ns) {
			return op
		}
	}
	if action != "" {
		for _, op := range s.Ops {
			if op.Actions[action] {
				return op
			}
		}
	}
	return nil
}

func (op *operation) fault(name string) *faultDef {
	for i := range op.Faults {
		if op.Faults[i].Name == name {
			return &op.Faults[i]
		}
	}
	return nil
}

func (s *service) operationNames() []string {
	out := make([]string, 0, len(s.Ops))
	for _, op := range s.Ops {
		out = append(out, op.Name)
	}
	sort.Strings(out)
	return out
}
