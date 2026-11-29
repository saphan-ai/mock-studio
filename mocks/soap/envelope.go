package soapmock

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const (
	nsEnv11 = "http://schemas.xmlsoap.org/soap/envelope/"
	nsEnv12 = "http://www.w3.org/2003/05/soap-envelope"

	maxParams = 64
)

// soapVersion is the SOAP version an envelope's namespace names.
type soapVersion int

const (
	vUnknown soapVersion = iota
	v11
	v12
)

func (v soapVersion) String() string {
	switch v {
	case v11:
		return "1.1"
	case v12:
		return "1.2"
	}
	return ""
}

// request is what the mock reads from one SOAP call: the version, the first Body child and the
// text of every leaf element beneath it. The Header is skipped, so a credential carried there
// (a security token, say) is never read at all.
type request struct {
	version soapVersion
	body    qname
	params  map[string]string // leaf element local name -> text, first occurrence wins
	order   []string
}

// parseEnvelope reads a SOAP envelope. It stops after the first Body child, so text after the
// envelope (a trailing probe marker, say) is never looked at.
func parseEnvelope(raw []byte) (*request, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	root, err := nextStart(dec)
	if err != nil {
		return &request{}, fmt.Errorf("the request body is not XML (%v)", err)
	}
	req := &request{params: map[string]string{}}
	switch {
	case root.Name.Local == "Envelope" && root.Name.Space == nsEnv11:
		req.version = v11
	case root.Name.Local == "Envelope" && root.Name.Space == nsEnv12:
		req.version = v12
	default:
		return req, fmt.Errorf("the root element {%s}%s is not a SOAP 1.1 or 1.2 Envelope", root.Name.Space, root.Name.Local)
	}
	for {
		child, err := nextStart(dec)
		if err != nil {
			return req, fmt.Errorf("the envelope has no Body element")
		}
		if child.Name.Space != root.Name.Space {
			if err := dec.Skip(); err != nil {
				return req, err
			}
			continue
		}
		switch child.Name.Local {
		case "Header":
			if err := dec.Skip(); err != nil {
				return req, err
			}
		case "Body":
			first, err := nextStartIn(dec)
			if err != nil {
				return req, fmt.Errorf("the Body has no child element")
			}
			req.body = qname{ns: first.Name.Space, local: first.Name.Local}
			if err := req.collect(dec); err != nil {
				return req, err
			}
			return req, nil
		default:
			if err := dec.Skip(); err != nil {
				return req, err
			}
		}
	}
}

// nextStart returns the next start element at any depth.
func nextStart(dec *xml.Decoder) (xml.StartElement, error) {
	for {
		tok, err := dec.Token()
		if err != nil {
			return xml.StartElement{}, err
		}
		if se, ok := tok.(xml.StartElement); ok {
			return se, nil
		}
	}
}

// nextStartIn returns the next start element, or an error when the enclosing element ends first.
func nextStartIn(dec *xml.Decoder) (xml.StartElement, error) {
	for {
		tok, err := dec.Token()
		if err != nil {
			return xml.StartElement{}, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			return t, nil
		case xml.EndElement:
			return xml.StartElement{}, io.EOF
		}
	}
}

// collect reads the subtree of the Body child just opened and records its leaf elements.
func (r *request) collect(dec *xml.Decoder) error {
	type frame struct {
		name     string
		text     strings.Builder
		children bool
	}
	stack := []*frame{{name: r.body.local}}
	for len(stack) > 0 {
		tok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("the Body is not well-formed XML (%v)", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			stack[len(stack)-1].children = true
			stack = append(stack, &frame{name: t.Name.Local})
		case xml.CharData:
			stack[len(stack)-1].text.Write(t)
		case xml.EndElement:
			f := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if _, seen := r.params[f.name]; !f.children && len(stack) > 0 && !seen && len(r.params) < maxParams {
				r.params[f.name] = strings.TrimSpace(f.text.String())
				r.order = append(r.order, f.name)
			}
		}
	}
	return nil
}

// reply is one HTTP answer.
type reply struct {
	status      int
	contentType string
	body        []byte
}

func (rp *reply) write(w http.ResponseWriter) {
	w.Header().Set("Content-Type", rp.contentType)
	w.WriteHeader(rp.status)
	_, _ = w.Write(rp.body) // the client hanging up mid-write is not the mock's problem
}

func contentTypeFor(v soapVersion) string {
	if v == v12 {
		return "application/soap+xml; charset=utf-8"
	}
	return "text/xml; charset=utf-8"
}

func escape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s)) // a bytes.Buffer does not fail to write
	return b.String()
}

// answer wraps a Body child in an envelope of the version the request used.
func answer(v soapVersion, bodyXML string) *reply {
	prefix, ns := "soapenv", nsEnv11
	if v == v12 {
		prefix, ns = "env", nsEnv12
	}
	doc := `<?xml version="1.0" encoding="UTF-8"?><` + prefix + `:Envelope xmlns:` + prefix + `="` + ns + `"><` + prefix + `:Body>` + bodyXML + `</` + prefix + `:Body></` + prefix + `:Envelope>`
	return &reply{status: http.StatusOK, contentType: contentTypeFor(v), body: []byte(doc)}
}

// faultReply builds a SOAP fault. blame is "Client" or "Server" (SOAP 1.2 calls them Sender and
// Receiver); subcode, when set, is added as a SOAP 1.2 Subcode in the service's namespace.
func faultReply(v soapVersion, status int, blame, reason, detail, subcode, subNS string) *reply {
	if v == vUnknown {
		v = v11
	}
	var inner string
	if v == v11 {
		inner = `<soapenv:Fault><faultcode>soapenv:` + blame + `</faultcode><faultstring>` + escape(reason) + `</faultstring>`
		if detail != "" {
			inner += `<detail>` + detail + `</detail>`
		}
		inner += `</soapenv:Fault>`
	} else {
		code := "Sender"
		if blame == "Server" {
			code = "Receiver"
		}
		inner = `<env:Fault><env:Code><env:Value>env:` + code + `</env:Value>`
		if subcode != "" {
			inner += `<env:Subcode><env:Value xmlns:f="` + escape(subNS) + `">f:` + escape(subcode) + `</env:Value></env:Subcode>`
		}
		inner += `</env:Code><env:Reason><env:Text xml:lang="en">` + escape(reason) + `</env:Text></env:Reason>`
		if detail != "" {
			inner += `<env:Detail>` + detail + `</env:Detail>`
		}
		inner += `</env:Fault>`
	}
	rp := answer(v, inner)
	rp.status = status
	return rp
}

// versionMismatch is the SOAP 1.1 fault for an envelope in a namespace this mock does not know.
func versionMismatch(reason string) *reply {
	rp := answer(v11, `<soapenv:Fault><faultcode>soapenv:VersionMismatch</faultcode><faultstring>`+escape(reason)+`</faultstring></soapenv:Fault>`)
	rp.status = http.StatusInternalServerError
	return rp
}
