package oauth2mock

import (
	"encoding/base64"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// enrichHeader is the header a network may add to a request to say who is behind it.
	enrichHeader = "X-Enriched-Subject"
	// maxEnriched bounds the enriched subject; only printable ASCII without spaces is accepted.
	maxEnriched   = 128
	tokenLifetime = time.Hour
	grantClient   = "client_credentials"
)

// reply is one answer: status, headers and a JSON document.
type reply struct {
	status int
	header http.Header
	doc    any
}

func (r *reply) write(w http.ResponseWriter) {
	for k, v := range r.header {
		w.Header()[k] = v
	}
	writeJSON(w, r.status, r.doc)
}

// oauthError is an RFC 6749 section 5.2 error response. Like every token response it must not be cached.
func oauthError(status int, code, description string) *reply {
	h := http.Header{}
	h.Set("Cache-Control", "no-store")
	h.Set("Pragma", "no-cache")
	return &reply{status: status, header: h, doc: map[string]string{"error": code, "error_description": description}}
}

func badRequest(code, description string) *reply {
	return oauthError(http.StatusBadRequest, code, description)
}

func notFound(path string) *reply {
	return &reply{status: http.StatusNotFound, doc: refusal{
		Message:    fmt.Sprintf("The path %q is not served by this mock and the request was refused; use /token, /.well-known/jwks.json or /.well-known/oauth-authorization-server.", path),
		ReasonCode: "path-unknown",
	}}
}

func (s *scope) route(r *http.Request, body []byte) *reply {
	switch r.URL.Path {
	case "/token":
		return s.token(r, body)
	case "/.well-known/jwks.json":
		return s.getOnly(r, s.m.key.jwks())
	case "/.well-known/oauth-authorization-server":
		return s.getOnly(r, map[string]any{
			"issuer":                                s.issuer(),
			"token_endpoint":                        s.issuer() + "/token",
			"jwks_uri":                              s.issuer() + "/.well-known/jwks.json",
			"grant_types_supported":                 []string{grantClient},
			"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
			"response_types_supported":              []string{},
		})
	}
	return notFound(r.URL.Path)
}

func (s *scope) getOnly(r *http.Request, doc any) *reply {
	if r.Method != http.MethodGet {
		h := http.Header{}
		h.Set("Allow", "GET")
		return &reply{status: http.StatusMethodNotAllowed, header: h, doc: refusal{
			Message:    fmt.Sprintf("%s is not allowed on %s and the request was refused; use GET.", r.Method, r.URL.Path),
			ReasonCode: "method-not-allowed", Allowed: []string{"GET"},
		}}
	}
	return &reply{status: http.StatusOK, doc: doc}
}

// validScope reports whether every token of the scope parameter is an RFC 6749 section 3.3 scope-token.
func validScope(v string) bool {
	if v == "" {
		return false
	}
	for _, tok := range strings.Split(v, " ") {
		if tok == "" {
			return false
		}
		for i := 0; i < len(tok); i++ {
			c := tok[i]
			if c < 0x21 || c > 0x7e || c == 0x22 || c == 0x5c {
				return false
			}
		}
	}
	return true
}

// validEnriched reports whether an enrichment header value is plain: 1 to maxEnriched printable ASCII characters,
// no spaces and no control characters.
func validEnriched(v string) bool {
	if v == "" || len(v) > maxEnriched {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] <= 0x20 || v[i] >= 0x7f {
			return false
		}
	}
	return true
}

// clientCredentials reads the client's id and secret from the request: HTTP Basic (RFC 6749 section 2.3.1, the
// parts form-urlencoded) or the form body. ok is false when no credentials were sent; refused is set when the
// request breaks the rules about how they may be sent.
func clientCredentials(r *http.Request, form url.Values) (id, secret string, ok bool, refused *reply) {
	auth := r.Header.Get("Authorization")
	bodyID, bodySecret := form.Get("client_id"), form.Get("client_secret")
	if auth != "" && (bodySecret != "" || bodyID != "") {
		return "", "", false, badRequest("invalid_request", "The request authenticates the client twice, with an Authorization header and with form fields, and was refused; use one method.")
	}
	if auth == "" {
		return bodyID, bodySecret, bodySecret != "", nil
	}
	scheme, rest, _ := strings.Cut(auth, " ")
	if !strings.EqualFold(scheme, "Basic") {
		return "", "", false, nil // an unsupported scheme authenticates nobody
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(rest))
	if err != nil {
		return "", "", false, nil
	}
	rawID, rawSecret, found := strings.Cut(string(raw), ":")
	if !found {
		return "", "", false, nil
	}
	id, err1 := url.QueryUnescape(rawID)
	secret, err2 := url.QueryUnescape(rawSecret)
	if err1 != nil || err2 != nil {
		return "", "", false, nil
	}
	return id, secret, true, nil
}

// invalidClient answers a failed client authentication (RFC 6749 section 5.2): 401 with a WWW-Authenticate challenge
// when the client authenticated with the Authorization header, 400 when it authenticated in the form body.
func invalidClient(viaHeader bool) *reply {
	if viaHeader {
		rep := oauthError(http.StatusUnauthorized, "invalid_client", invalidClientText)
		rep.header.Set("WWW-Authenticate", `Basic realm="oauth2-mock"`)
		return rep
	}
	return badRequest("invalid_client", invalidClientText)
}

const invalidClientText = "Client authentication failed: the client is unknown or its secret is wrong. Send the client_id and the client_secret this run's control surface handed out."

// token is the token endpoint (RFC 6749 section 3.2): client_credentials, with the subject taken from the
// enrichment header when the run's header_enrichment setting is on.
func (s *scope) token(r *http.Request, body []byte) *reply {
	if r.Method != http.MethodPost {
		rep := oauthError(http.StatusMethodNotAllowed, "invalid_request", "The token endpoint takes POST and the request was refused; send the parameters as a form in a POST.")
		rep.header.Set("Allow", "POST")
		return rep
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/x-www-form-urlencoded" {
		return badRequest("invalid_request", "The request body is not application/x-www-form-urlencoded and was refused; send the parameters as a form.")
	}
	form, err := url.ParseQuery(string(body))
	if err != nil {
		return badRequest("invalid_request", "The request body is not a valid form and was refused; send name=value pairs.")
	}
	for name, vals := range form {
		if len(vals) > 1 {
			return badRequest("invalid_request", fmt.Sprintf("The parameter %q is repeated and the request was refused; send each parameter once.", name))
		}
	}
	id, secret, sent, refused := clientCredentials(r, form)
	if refused != nil {
		return refused
	}
	grant := form.Get("grant_type")
	if grant == "" {
		return badRequest("invalid_request", "The request has no grant_type and was refused; send grant_type=client_credentials.")
	}
	if !sent || !s.authenticate(id, secret) {
		return invalidClient(r.Header.Get("Authorization") != "")
	}
	if grant != grantClient {
		return badRequest("unsupported_grant_type", fmt.Sprintf("The grant_type %q is not supported and the request was refused; send grant_type=client_credentials.", grant))
	}
	scopeParam := form.Get("scope")
	if _, has := form["scope"]; has && !validScope(scopeParam) {
		return badRequest("invalid_scope", "The scope is empty or holds a character a scope may not hold and was refused; send space-separated scope tokens of printable characters.")
	}

	subject, enriched := id, false
	if s.boolSetting("header_enrichment") {
		if vals := r.Header.Values(enrichHeader); len(vals) > 0 {
			if len(vals) > 1 || !validEnriched(vals[0]) {
				return badRequest("invalid_request", fmt.Sprintf("The %s header is repeated, empty, longer than %d characters or holds a space or a non-printable character, and the request was refused; send one plain value.", enrichHeader, maxEnriched))
			}
			subject, enriched = vals[0], true
		}
	}

	now := s.m.now()
	claims := map[string]any{
		"iss": s.issuer(), "sub": subject, "aud": id, "client_id": id,
		"iat": now.Unix(), "exp": now.Add(tokenLifetime).Unix(), "jti": randomHex(idBytes),
	}
	if scopeParam != "" {
		claims["scope"] = scopeParam
	}
	if enriched {
		claims["header_enriched"] = true
	}
	tok, err := s.m.key.sign(claims)
	if err != nil {
		return oauthError(http.StatusInternalServerError, "server_error", "The token could not be signed and the request was refused; start the mock again.")
	}
	doc := map[string]any{"access_token": tok, "token_type": "Bearer", "expires_in": int(tokenLifetime.Seconds())}
	if scopeParam != "" {
		doc["scope"] = scopeParam
	}
	h := http.Header{}
	h.Set("Cache-Control", "no-store")
	h.Set("Pragma", "no-cache")
	return &reply{status: http.StatusOK, header: h, doc: doc}
}
