package engine

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saphan-ai/mock-studio/mocks/openapi/internal/oas"
)

// feedDocument has one operation with three named examples; the first by name is normal.
const feedDocument = `
openapi: 3.1.0
info: {title: Feed API, version: "1"}
paths:
  /orders:
    get:
      operationId: listOrders
      responses:
        "200":
          description: ok
          content:
            application/json:
              examples:
                normal: {value: [{id: 1}, {id: 2}]}
                repeated: {value: [{id: 1}, {id: 1}]}
                zero: {value: []}
        "503":
          description: down
          content: {application/json: {example: {error: down}}}
  /orders/{orderId}:
    get:
      operationId: getOrder
      parameters:
        - {name: orderId, in: path, required: true, schema: {type: integer}}
      responses:
        "200":
          description: ok
          content: {application/json: {example: {id: 1}}}
`

const (
	exampleSetting = "operation_example.list_orders"
	normalBody     = `[{"id":1},{"id":2}]`
	zeroBody       = `[]`
)

func getOrders(t *testing.T, base string) string {
	t.Helper()
	r := send(t, http.MethodGet, base+"/orders", "", nil)
	if r.status != http.StatusOK {
		t.Fatalf("GET /orders = %d %s", r.status, r.body)
	}
	return strings.TrimSpace(string(r.body))
}

func TestOperationExampleSettingChoosesTheNamedExampleOnThatScopeOnly(t *testing.T) {
	h := newHarness(t, feedDocument, nil)
	one, two := h.open("run-example-one"), h.open("run-example-two")
	if got := getOrders(t, one); got != normalBody {
		t.Fatalf("with no setting the first example must answer, got %s", got)
	}
	if r := h.set("run-example-one", `{"`+exampleSetting+`":"zero"}`); r.status != http.StatusOK {
		t.Fatalf("set = %d %s", r.status, r.body)
	}
	if got := getOrders(t, one); got != zeroBody {
		t.Fatalf("with the setting the named example must answer, got %s", got)
	}
	if got := getOrders(t, two); got != normalBody {
		t.Fatalf("a second scope must still answer the first example, got %s", got)
	}
	h.set("run-example-one", `{"`+exampleSetting+`":"repeated"}`)
	if got := getOrders(t, one); got != `[{"id":1},{"id":1}]` {
		t.Fatalf("a third example must be reachable, got %s", got)
	}
}

func TestOperationExampleSettingReturnsToTheFirstOnReset(t *testing.T) {
	h := newHarness(t, feedDocument, nil)
	base := h.open("run-example-reset")
	for name, undo := range map[string]func(){
		"scope reset":    func() { h.control(http.MethodPost, "/scopes/run-example-reset/reset", "") },
		"reset as value": func() { h.set("run-example-reset", `{"`+exampleSetting+`":"reset"}`) },
	} {
		h.set("run-example-reset", `{"`+exampleSetting+`":"zero"}`)
		if got := getOrders(t, base); got != zeroBody {
			t.Fatalf("%s: setting not in force, got %s", name, got)
		}
		undo()
		if got := getOrders(t, base); got != normalBody {
			t.Fatalf("%s: must return to the first example, got %s", name, got)
		}
	}
}

func TestOperationExampleSettingRefusesWhatItCannotServe(t *testing.T) {
	h := newHarness(t, feedDocument, nil)
	base := h.open("run-example-refuse")
	h.set("run-example-refuse", `{"`+exampleSetting+`":"zero"}`)
	cases := []struct {
		name, body, code string
		status           int
	}{
		{"unknown example key", `{"` + exampleSetting + `":"nope"}`, "setting-out-of-range", 422},
		{"non-string value", `{"` + exampleSetting + `":3}`, "setting-type-invalid", 422},
		{"operation with no named example", `{"operation_example.get_order":"x"}`, "setting-unknown", 422},
		{"valid entry beside a bad one", `{"` + exampleSetting + `":"normal","delay_ms":-1}`, "setting-out-of-range", 422},
	}
	for _, c := range cases {
		r := h.set("run-example-refuse", c.body)
		if r.status != c.status || r.json(t)["reason_code"] != c.code {
			t.Errorf("%s: = %d %s, want %d %s", c.name, r.status, r.body, c.status, c.code)
		}
		if got := getOrders(t, base); got != zeroBody {
			t.Errorf("%s: a refused request changed the answer to %s", c.name, got)
		}
	}
	r := h.set("run-example-refuse", `{"`+exampleSetting+`":"nope"}`)
	if !strings.Contains(string(r.body), `"normal"`) || !strings.Contains(string(r.body), `"zero"`) {
		t.Errorf("the refusal must list the example keys it allows: %s", r.body)
	}
}

func TestManifestListsEachOperationsExampleKeys(t *testing.T) {
	h := newHarness(t, feedDocument, nil)
	d, ok := h.eng.Manifest().decl(exampleSetting)
	if !ok {
		t.Fatalf("%s is not declared", exampleSetting)
	}
	if d.Type != "string" || d.Default != "reset" {
		t.Errorf("declared type %q default %v, want string and reset", d.Type, d.Default)
	}
	want := []any{"reset", "normal", "repeated", "zero"}
	if len(d.Allowed) != len(want) {
		t.Fatalf("allowed = %v, want %v", d.Allowed, want)
	}
	for i := range want {
		if d.Allowed[i] != want[i] {
			t.Fatalf("allowed = %v, want %v", d.Allowed, want)
		}
	}
	if _, ok := h.eng.Manifest().decl("operation_example.get_order"); ok {
		t.Error("an operation with a single plain example declares no example setting")
	}
}

func TestAnExampleNamedResetIsRefusedWhenTheMockStarts(t *testing.T) {
	doc := strings.Replace(feedDocument, "zero: {value: []}", "reset: {value: []}", 1)
	path := filepath.Join(t.TempDir(), "api.yaml")
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := oas.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = New(d, Options{Config: Config{Name: "test-mock", ControlURL: "http://127.0.0.1:9100"}, Log: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("New = %v, want a refusal naming the reserved example name", err)
	}
}

func TestForcedStatusWinsOverTheExampleSetting(t *testing.T) {
	h := newHarness(t, feedDocument, nil)
	base := h.open("run-example-force")
	h.set("run-example-force", `{"`+exampleSetting+`":"zero","operation_status.list_orders":503}`)
	r := send(t, http.MethodGet, base+"/orders", "", nil)
	if r.status != 503 || !strings.Contains(string(r.body), "down") {
		t.Fatalf("a forced status must win, got %d %s", r.status, r.body)
	}
	h.set("run-example-force", `{"operation_status.list_orders":0}`)
	if got := getOrders(t, base); got != zeroBody {
		t.Fatalf("with the force lifted the example answers again, got %s", got)
	}
}

// A call that waits on delay_ms answers from the settings it read when it arrived, the example beside the status, whole.
// The change lands between that reading and the answer, which is exactly where the wait is; no clock is involved.
func TestACallAnswersFromOneReadingOfTheSettingsWhateverLandsDuringTheWait(t *testing.T) {
	cases := []struct {
		name, before, change, want string
		reset                      bool
	}{
		{name: "all-or-nothing put", change: `{"` + exampleSetting + `":"zero","operation_status.list_orders":503}`, want: normalBody},
		{name: "scope reset", before: `{"` + exampleSetting + `":"zero"}`, reset: true, want: zeroBody},
	}
	for _, tc := range cases {
		h := newHarness(t, feedDocument, nil)
		h.open("run-one-reading")
		if tc.before != "" {
			h.set("run-one-reading", tc.before)
		}
		h.eng.mu.Lock()
		s := h.eng.scopes["run-one-reading"]
		h.eng.mu.Unlock()
		seen := s.snapshot() // what the call read on arrival, before it waited
		if tc.reset {
			h.control(http.MethodPost, "/scopes/run-one-reading/reset", "")
		} else if r := h.set("run-one-reading", tc.change); r.status != http.StatusOK {
			t.Fatalf("%s: set = %d %s", tc.name, r.status, r.body)
		}
		c := &call{r: httptest.NewRequest(http.MethodGet, "/orders", nil)}
		_, ans, _, _ := s.decide(c, seen)
		if got := strings.TrimSpace(string(ans.body)); ans.status != http.StatusOK || got != tc.want {
			t.Errorf("%s: the call answered %d %s, want 200 %s (the settings as they were when it arrived)", tc.name, ans.status, got, tc.want)
		}
	}
}

func TestResponseSentNamesTheExampleUsed(t *testing.T) {
	h := newHarness(t, feedDocument, nil)
	base := h.open("run-example-event")
	f := h.feed("run-example-event")
	h.set("run-example-event", `{"`+exampleSetting+`":"zero"}`)
	getOrders(t, base)
	if s, _ := f.next("response.sent")["summary"].(string); !strings.Contains(s, `example "zero"`) {
		t.Errorf("response.sent summary %q does not name the example used", s)
	}
}
