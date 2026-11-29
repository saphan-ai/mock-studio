package oauth2mock

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

const testClient = "test-client"

func (e *env) jwks() jm {
	e.t.Helper()
	st, _, doc := e.send(e.base+"/.well-known/jwks.json", "GET", nil, nil)
	if st != http.StatusOK {
		e.t.Fatalf("jwks: %d %v", st, doc)
	}
	return doc
}

func (e *env) enable(setting string, v any) {
	e.t.Helper()
	if st, _, out := e.control("PUT", "/scopes/"+e.runID+"/settings", jm{setting: v}); st != http.StatusOK {
		e.t.Fatalf("set %s: %d %v", setting, st, out)
	}
}

// (a) RFC 6749 section 5.2: a client that fails authentication gets 400 invalid_client.
func TestWrongClientSecretIsInvalidClient(t *testing.T) {
	e := newEnv(t)
	st, hdr, body := e.token(credentials(testClient, "not-the-secret"), nil)
	if st != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", st)
	}
	if body["error"] != "invalid_client" {
		t.Fatalf("error = %v, want invalid_client", body["error"])
	}
	if _, has := body["access_token"]; has {
		t.Fatal("a refused client was given a token")
	}
	if cc := hdr.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store (RFC 6749 section 5.2)", cc)
	}
}

// An unknown client and a wrong secret must not be told apart by the answer.
func TestUnknownClientAnswersLikeWrongSecret(t *testing.T) {
	e := newEnv(t)
	st1, _, b1 := e.token(credentials(testClient, "wrong"), nil)
	st2, _, b2 := e.token(credentials("no-such-client", "wrong"), nil)
	j1, _ := json.Marshal(b1)
	j2, _ := json.Marshal(b2)
	if st1 != st2 || string(j1) != string(j2) {
		t.Fatalf("answers differ: %d %s vs %d %s", st1, j1, st2, j2)
	}
}

// (b) A correct client gets a token that verifies against the key published at start.
func TestTokenVerifiesAgainstPublishedKey(t *testing.T) {
	e := newEnv(t)
	st, hdr, body := e.token(credentials(testClient, e.secretOf(testClient)), nil)
	if st != http.StatusOK {
		t.Fatalf("status = %d, body %v", st, body)
	}
	if body["token_type"] != "Bearer" {
		t.Fatalf("token_type = %v", body["token_type"])
	}
	if hdr.Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", hdr.Get("Cache-Control"))
	}
	claims := verifyES256(t, str(body, "access_token"), e.jwks())
	if claims["sub"] != testClient || claims["client_id"] != testClient {
		t.Fatalf("claims = %v", claims)
	}
	if claims["iss"] != e.base {
		t.Fatalf("iss = %v, want %s", claims["iss"], e.base)
	}
	if claims["aud"] != testClient {
		t.Fatalf("aud = %v, want %s", claims["aud"], testClient)
	}
	iat, _ := claims["iat"].(float64)
	exp, _ := claims["exp"].(float64)
	now := float64(time.Now().Unix())
	if !(iat <= now && now < exp && exp <= iat+3600) {
		t.Fatalf("claims time bounds: iat=%v exp=%v now=%v, want iat <= now < exp <= iat+3600", iat, exp, now)
	}
}

// Keys are generated at start, so two mocks never publish the same key.
func TestEachStartGeneratesItsOwnKey(t *testing.T) {
	k1, _ := json.Marshal(newEnv(t).jwks())
	k2, _ := json.Marshal(newEnv(t).jwks())
	if string(k1) == string(k2) {
		t.Fatal("two mocks published the same key")
	}
}

func TestBasicAuthWorks(t *testing.T) {
	e := newEnv(t)
	auth := "Basic " + base64.StdEncoding.EncodeToString([]byte(testClient+":"+e.secretOf(testClient)))
	st, _, body := e.token(url.Values{"grant_type": {"client_credentials"}}, map[string]string{"Authorization": auth})
	if st != http.StatusOK {
		t.Fatalf("status = %d %v", st, body)
	}
}

// RFC 6749 section 5.2: a client that authenticated with the Authorization header and fails gets 401 with a
// WWW-Authenticate header naming the scheme; a client that authenticated in the form body gets 400.
func TestFailedHeaderAuthenticationIsUnauthorized(t *testing.T) {
	e := newEnv(t)
	basic := func(id, secret string) string {
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(id+":"+secret))
	}
	cases := []struct{ name, auth string }{
		{"wrong secret", basic(testClient, "wrong")},
		{"unknown client", basic("no-such-client", "wrong")},
		{"empty secret", basic(testClient, "")},
		{"bad base64", "Basic !!!not-base64!!!"},
		{"no colon", "Basic " + base64.StdEncoding.EncodeToString([]byte("nocolon"))},
		{"unsupported scheme", "Bearer abc"},
	}
	for _, c := range cases {
		st, hdr, body := e.token(url.Values{"grant_type": {"client_credentials"}}, map[string]string{"Authorization": c.auth})
		if st != http.StatusUnauthorized || body["error"] != "invalid_client" {
			t.Errorf("%s: %d %v, want 401 invalid_client", c.name, st, body)
		}
		if wa := hdr.Get("WWW-Authenticate"); !strings.HasPrefix(wa, `Basic realm="`) {
			t.Errorf("%s: WWW-Authenticate = %q, want a Basic challenge with a realm", c.name, wa)
		}
		if cc := hdr.Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s: Cache-Control = %q, want no-store", c.name, cc)
		}
		if _, has := body["access_token"]; has {
			t.Errorf("%s: a refused client was given a token", c.name)
		}
	}
	// Form-body authentication stays 400 and carries no challenge.
	st, hdr, body := e.token(credentials(testClient, "wrong"), nil)
	if st != http.StatusBadRequest || body["error"] != "invalid_client" || hdr.Get("WWW-Authenticate") != "" {
		t.Errorf("form failure: %d %v WWW-Authenticate=%q, want 400 invalid_client and no challenge", st, body, hdr.Get("WWW-Authenticate"))
	}
}

// The published key set carries public members only: a private member would hand every reader the signing key.
func TestJWKSPublishesPublicMembersOnly(t *testing.T) {
	allowed := map[string]bool{"kty": true, "crv": true, "alg": true, "use": true, "kid": true, "x": true, "y": true}
	keys, _ := newEnv(t).jwks()["keys"].([]any)
	if len(keys) == 0 {
		t.Fatal("the key set is empty")
	}
	for _, k := range keys {
		for name := range asMap(k) {
			if !allowed[name] {
				t.Errorf("the key set carries member %q, which is not a public member", name)
			}
		}
	}
}

// A body over 64 KiB is refused with 413; the prefix that fits is never parsed into a token. A body of exactly 64 KiB
// is still served.
func TestOversizeTokenBodyIsRefused(t *testing.T) {
	e := newEnv(t)
	valid := credentials(testClient, e.secretOf(testClient)).Encode()
	padTo := func(n int) string { return valid + "&pad=" + strings.Repeat("a", n-len(valid)-len("&pad=")) }
	h := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}

	st, hdr, body := e.send(e.base+"/token", "POST", padTo(1<<16+1), h)
	if st != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize body: status = %d, want 413 (%v)", st, body)
	}
	if body["error"] != "invalid_request" {
		t.Fatalf("error = %v, want invalid_request", body["error"])
	}
	if _, has := body["access_token"]; has {
		t.Fatal("an oversize request was given a token")
	}
	if cc := hdr.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}

	st, _, body = e.send(e.base+"/token", "POST", padTo(1<<16), h)
	if st != http.StatusOK || body["access_token"] == nil {
		t.Fatalf("body of exactly 64 KiB: status = %d, want 200 with a token (%v)", st, body)
	}
}

func TestTwoAuthenticationMethodsAreRefused(t *testing.T) {
	e := newEnv(t)
	auth := "Basic " + base64.StdEncoding.EncodeToString([]byte(testClient+":"+e.secretOf(testClient)))
	st, _, body := e.token(credentials(testClient, e.secretOf(testClient)), map[string]string{"Authorization": auth})
	if st != http.StatusBadRequest || body["error"] != "invalid_request" {
		t.Fatalf("want 400 invalid_request, got %d %v", st, body)
	}
}

func TestRequestShapeErrors(t *testing.T) {
	e := newEnv(t)
	good := credentials(testClient, e.secretOf(testClient))
	cases := []struct {
		name string
		form url.Values
		want string
	}{
		{"missing grant_type", url.Values{"client_id": {testClient}, "client_secret": {e.secretOf(testClient)}}, "invalid_request"},
		{"unsupported grant", url.Values{"grant_type": {"password"}, "client_id": {testClient}, "client_secret": {e.secretOf(testClient)}}, "unsupported_grant_type"},
		{"repeated parameter", url.Values{"grant_type": {"client_credentials", "client_credentials"}, "client_id": {testClient}, "client_secret": {e.secretOf(testClient)}}, "invalid_request"},
		{"bad scope", func() url.Values {
			v := url.Values{}
			for k, x := range good {
				v[k] = x
			}
			v.Set("scope", "a\"b")
			return v
		}(), "invalid_scope"},
	}
	for _, c := range cases {
		st, _, body := e.token(c.form, nil)
		if st != http.StatusBadRequest || body["error"] != c.want {
			t.Errorf("%s: %d %v, want 400 %s", c.name, st, body, c.want)
		}
	}
	st, hdr, _ := e.send(e.base+"/token", "GET", nil, nil)
	if st != http.StatusMethodNotAllowed || hdr.Get("Allow") != "POST" {
		t.Errorf("GET /token: %d Allow=%q", st, hdr.Get("Allow"))
	}
	st, _, body := e.send(e.base+"/token", "POST", good.Encode(), map[string]string{"Content-Type": "application/json"})
	if st != http.StatusBadRequest || body["error"] != "invalid_request" {
		t.Errorf("wrong content type: %d %v", st, body)
	}
}

const wireHeader = "X-Enriched-Subject"

// (c) With the header present and header_enrichment on, the token carries the enriched subject; without it, not.
func TestHeaderEnrichmentSetsSubject(t *testing.T) {
	e := newEnv(t)
	form := credentials(testClient, e.secretOf(testClient))
	e.enable("header_enrichment", true)

	_, _, body := e.token(form, map[string]string{wireHeader: "subscriber-4711"})
	claims := verifyES256(t, str(body, "access_token"), e.jwks())
	if claims["sub"] != "subscriber-4711" || claims["header_enriched"] != true {
		t.Fatalf("enriched claims = %v", claims)
	}

	_, _, body = e.token(form, nil)
	claims = verifyES256(t, str(body, "access_token"), e.jwks())
	if claims["sub"] != testClient {
		t.Fatalf("without the header sub = %v, want %s", claims["sub"], testClient)
	}
	if _, has := claims["header_enriched"]; has {
		t.Fatalf("without the header the token is marked enriched: %v", claims)
	}
}

func TestHeaderIgnoredWhenSettingOff(t *testing.T) {
	e := newEnv(t)
	_, _, body := e.token(credentials(testClient, e.secretOf(testClient)), map[string]string{wireHeader: "subscriber-4711"})
	claims := verifyES256(t, str(body, "access_token"), e.jwks())
	if claims["sub"] != testClient {
		t.Fatalf("header_enrichment is off by default; sub = %v", claims["sub"])
	}
}

func TestEnrichedValueMustBePlain(t *testing.T) {
	e := newEnv(t)
	e.enable("header_enrichment", true)
	form := credentials(testClient, e.secretOf(testClient))
	for _, v := range []string{strings.Repeat("a", 200), "tab\there", "café"} {
		st, _, body := e.token(form, map[string]string{wireHeader: v})
		if st != http.StatusBadRequest || body["error"] != "invalid_request" {
			t.Errorf("value %q: %d %v, want 400 invalid_request", v, st, body)
		}
	}
}

func TestEnrichmentDoesNotReplaceClientAuthentication(t *testing.T) {
	e := newEnv(t)
	e.enable("header_enrichment", true)
	st, _, body := e.token(credentials(testClient, "wrong"), map[string]string{wireHeader: "subscriber-4711"})
	if st != http.StatusBadRequest || body["error"] != "invalid_client" {
		t.Fatalf("a header must not stand in for the secret: %d %v", st, body)
	}
}

func TestSecretsArePerRunAndPerScope(t *testing.T) {
	e := newEnv(t)
	s1 := e.secretOf(testClient)
	other := e.open("run-" + randomHex(3))
	_ = other
	if len(s1) < 32 {
		t.Fatalf("secret too short: %d", len(s1))
	}
	e2 := newEnv(t)
	if s1 == e2.secretOf(testClient) {
		t.Fatal("two runs were handed the same secret")
	}
	st, _, body := e.control("GET", "/scopes/"+e.runID+"/clients", nil)
	if st != http.StatusOK || asMap(asMap(body["clients"])[testClient])["client_secret"] != s1 {
		t.Fatalf("clients endpoint: %d %v", st, body)
	}
}

func TestSecretOfOneRunDoesNotOpenAnother(t *testing.T) {
	e := newEnv(t)
	secret := e.secretOf(testClient)
	otherBase := e.open("run-" + randomHex(3))
	st, _, body := e.send(otherBase+"/token", "POST", credentials(testClient, secret).Encode(),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if st != http.StatusBadRequest || body["error"] != "invalid_client" {
		t.Fatalf("a secret crossed runs: %d %v", st, body)
	}
}

// Events and the log carry no secret or token (spec section 6), and the client_secret field is redacted by name.
func TestEventsNeverCarryCredentials(t *testing.T) {
	e := newEnv(t)
	secret := e.secretOf(testClient)
	e.token(credentials(testClient, secret), map[string]string{"Authorization": "Bearer abc123-bearer-value"})
	_, _, ok := e.token(credentials(testClient, secret), nil)
	tok := str(ok, "access_token")
	var all strings.Builder
	for _, ev := range e.events() {
		raw, _ := json.Marshal(ev)
		all.Write(raw)
	}
	all.WriteString(e.logs.String())
	for _, forbidden := range []string{secret, tok, "abc123-bearer-value"} {
		if forbidden != "" && strings.Contains(all.String(), forbidden) {
			t.Fatalf("a credential reached an event or the log: %q", forbidden)
		}
	}
}

func TestRedactionByName(t *testing.T) {
	for _, name := range []string{"client_secret", "access_token", "Authorization", "private_key", "refresh_token"} {
		if redact(name, "value-1") == "value-1" {
			t.Errorf("%s was exported in clear", name)
		}
	}
	if redact("grant_type", "client_credentials") != "client_credentials" {
		t.Error("a plain protocol field was redacted")
	}
}

func TestRequestEventNamesClientNotSecret(t *testing.T) {
	e := newEnv(t)
	e.token(credentials(testClient, "guess-0123456789"), nil)
	var found bool
	for _, ev := range e.events() {
		if ev["kind"] != "request.received" {
			continue
		}
		p := asMap(ev["payload"])
		f := asMap(p["fields"])
		if f["client_id"] == testClient && f["grant_type"] == "client_credentials" {
			found = true
		}
		if v, has := f["client_secret"]; has && v != "[redacted]" {
			t.Fatalf("client_secret exported as %v", v)
		}
		raw, _ := json.Marshal(ev)
		if strings.Contains(string(raw), "guess-0123456789") {
			t.Fatalf("the secret reached an event: %s", raw)
		}
	}
	if !found {
		t.Fatal("no request.received event named the client and grant")
	}
}

func TestClosedScopeStopsAnswering(t *testing.T) {
	e := newEnv(t)
	if st, _, _ := e.control("DELETE", "/scopes/"+e.runID, nil); st != http.StatusNoContent {
		t.Fatalf("close: %d", st)
	}
	if _, err := http.Post(e.base+"/token", "application/x-www-form-urlencoded", strings.NewReader("")); err == nil {
		t.Fatal("a closed scope still answers")
	}
}
