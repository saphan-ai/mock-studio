package oauth2mock

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
)

type jm = map[string]any

// syncBuf is a log sink safe for the mock's concurrent writers.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// env is one running mock with one open scope and a subscriber on its events.
type env struct {
	t       *testing.T
	m       *Mock
	logs    *syncBuf
	sub     *subscriber
	runID   string
	base    string // http://host:port of the scope's listener
	clients map[string]jm
	client  *http.Client
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("no loopback socket: %v", err)
	}
	defer func() { _ = ln.Close() }() // only the port number is wanted
	return ln.Addr().(*net.TCPAddr).Port
}

func startMock(t *testing.T) (*Mock, *syncBuf) {
	t.Helper()
	logs := &syncBuf{}
	m, err := Start(Config{ControlAddr: "127.0.0.1:0", Logger: log.New(logs, "", 0)})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(m.Close)
	return m, logs
}

func newEnv(t *testing.T) *env {
	t.Helper()
	m, logs := startMock(t)
	e := &env{t: t, m: m, logs: logs, client: &http.Client{}}
	e.runID = "run-" + randomHex(3)
	e.open(e.runID)
	e.sub = m.subscribe(e.runID)
	return e
}

// open opens a scope for runID and returns its listener base URL; the first scope's base and clients are remembered.
func (e *env) open(runID string) string {
	e.t.Helper()
	port := freePort(e.t)
	st, _, body := e.control("POST", "/scopes", jm{"run_id": runID, "listener": jm{"protocol": "http", "host": "127.0.0.1", "port": port}})
	if st != http.StatusCreated {
		e.t.Fatalf("open scope %s: %d %v", runID, st, body)
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	if e.base == "" {
		e.base = base
		e.clients = map[string]jm{}
		for name, v := range asMap(body["clients"]) {
			e.clients[name] = asMap(v)
		}
	}
	return base
}

func asMap(v any) jm {
	m, _ := v.(map[string]any)
	return m
}

func (e *env) control(method, path string, body any) (int, http.Header, jm) {
	e.t.Helper()
	return e.send(e.m.ControlURL()+controlBase+path, method, body, nil)
}

func (e *env) send(target, method string, body any, headers map[string]string) (int, http.Header, jm) {
	e.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			e.t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, target, rd)
	if err != nil {
		e.t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, target, err)
	}
	defer func() { _ = resp.Body.Close() }() // read in full below
	raw, _ := io.ReadAll(resp.Body)
	var out jm
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out) // a non-JSON body leaves out nil, which the assertions then notice
	}
	return resp.StatusCode, resp.Header, out
}

// token posts a form to the first scope's token endpoint.
func (e *env) token(form url.Values, headers map[string]string) (int, http.Header, jm) {
	e.t.Helper()
	h := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
	for k, v := range headers {
		h[k] = v
	}
	return e.send(e.base+"/token", "POST", form.Encode(), h)
}

// credentials is the client_credentials form for a named client with the given secret.
func credentials(clientID, secret string) url.Values {
	return url.Values{"grant_type": {"client_credentials"}, "client_id": {clientID}, "client_secret": {secret}}
}

func (e *env) secretOf(name string) string {
	e.t.Helper()
	s, _ := e.clients[name]["client_secret"].(string)
	if s == "" {
		e.t.Fatalf("the control plane handed out no secret for client %q: %v", name, e.clients)
	}
	return s
}

// events returns every event published since the last call, decoded.
func (e *env) events() []jm {
	var out []jm
	for {
		select {
		case line := <-e.sub.ch:
			var ev jm
			if err := json.Unmarshal(line, &ev); err != nil {
				e.t.Fatalf("event is not JSON: %s", line)
			}
			out = append(out, ev)
		default:
			return out
		}
	}
}

func str(m jm, key string) string {
	s, _ := m[key].(string)
	return s
}

// verifyES256 checks a compact JWT against the keys of a JWKS document and returns its claims.
func verifyES256(t *testing.T, token string, jwks jm) jm {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("a token has three parts, this has %d", len(parts))
	}
	dec := func(s string) []byte {
		b, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			t.Fatalf("part is not base64url: %v", err)
		}
		return b
	}
	var hdr jm
	if err := json.Unmarshal(dec(parts[0]), &hdr); err != nil {
		t.Fatal(err)
	}
	if str(hdr, "alg") != "ES256" {
		t.Fatalf("alg = %q, want ES256", str(hdr, "alg"))
	}
	var key *ecdsa.PublicKey
	keys, _ := jwks["keys"].([]any)
	for _, k := range keys {
		km := asMap(k)
		if str(km, "kid") == str(hdr, "kid") && str(km, "kty") == "EC" && str(km, "crv") == "P-256" {
			key = &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(dec(str(km, "x"))), Y: new(big.Int).SetBytes(dec(str(km, "y")))}
		}
	}
	if key == nil {
		t.Fatalf("no published key has kid %q", str(hdr, "kid"))
	}
	sig := dec(parts[2])
	if len(sig) != 64 {
		t.Fatalf("an ES256 signature is 64 bytes, this is %d", len(sig))
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(key, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("the token does not verify against the published key")
	}
	var claims jm
	if err := json.Unmarshal(dec(parts[1]), &claims); err != nil {
		t.Fatal(err)
	}
	return claims
}
