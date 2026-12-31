package engine

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saphan-ai/mock-studio/mocks/openapi/internal/oas"
)

const scenarioDocument = `
openapi: 3.1.0
info: {title: Notes, version: "1"}
x-scenario-settings:
  - name: unknown_number
    description: Answer the declared unknown error.
    status: 404
    operations: [lookupNote, createNote]
paths:
  /notes:
    post:
      operationId: createNote
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              required: [text]
              additionalProperties: false
              properties:
                text: {type: string, minLength: 1}
      responses:
        "201":
          description: created
          content: {application/json: {example: {id: n1, text: hello}}}
        "404":
          description: missing
          content: {application/json: {example: {code: unknown_number, message: missing}}}
  /notes/{id}:
    get:
      operationId: lookupNote
      parameters:
        - {name: id, in: path, required: true, schema: {type: string}}
      responses:
        "200":
          description: ok
          content: {application/json: {example: {id: n1, text: hello}}}
        "404":
          description: missing
          content: {application/json: {example: {code: unknown_number, message: missing}}}
  /notes/{id}/status:
    get:
      operationId: readStatus
      parameters:
        - {name: id, in: path, required: true, schema: {type: string}}
      responses:
        "200":
          description: ok
          content: {application/json: {example: {status: sent}}}
`

func TestScenarioSettingAnswersWithTheDeclaredError(t *testing.T) {
	h := newHarness(t, scenarioDocument, nil)
	schema := compile(t, "schemas/mocks-manifest-v1.schema.json")
	var doc any
	if err := json.Unmarshal(h.eng.ManifestJSON(), &doc); err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(doc); err != nil {
		t.Fatalf("the manifest breaks its schema: %v", err)
	}
	var setting *SettingDecl
	for i := range h.eng.Manifest().Settings {
		if h.eng.Manifest().Settings[i].Name == "unknown_number" {
			setting = &h.eng.Manifest().Settings[i]
		}
	}
	if setting == nil || setting.Type != "boolean" || setting.Default != false || setting.Effect == nil ||
		setting.Effect.Value != true || setting.Effect.Expect.HTTPStatus != 404 {
		t.Fatalf("unknown_number = %+v", setting)
	}
	base := h.open("run-scenario")
	if r := send(t, http.MethodGet, base+"/notes/n1", "", nil); r.status != 200 {
		t.Fatalf("lookup off = %d %s", r.status, r.body)
	}
	if r := h.set("run-scenario", `{"unknown_number":true}`); r.status != 200 {
		t.Fatalf("set = %d %s", r.status, r.body)
	}
	if r := send(t, http.MethodGet, base+"/notes/n1", "", nil); r.status != 404 || !strings.Contains(string(r.body), "unknown_number") {
		t.Fatalf("lookup on = %d %s", r.status, r.body)
	}
	if r := send(t, http.MethodPost, base+"/notes", `{"text":"hello"}`, map[string]string{"Content-Type": "application/json"}); r.status != 404 {
		t.Fatalf("create on = %d %s", r.status, r.body)
	}
	if r := send(t, http.MethodGet, base+"/notes/n1/status", "", nil); r.status != 200 {
		t.Fatalf("an operation the setting does not name = %d %s", r.status, r.body)
	}
	if r := h.control(http.MethodPost, "/scopes/run-scenario/reset", ""); r.status != 204 {
		t.Fatalf("reset = %d %s", r.status, r.body)
	}
	if r := send(t, http.MethodGet, base+"/notes/n1", "", nil); r.status != 200 {
		t.Fatalf("lookup after reset = %d %s", r.status, r.body)
	}
	if r := h.set("run-scenario", `{"unknown_number":"yes"}`); r.status != 422 || r.json(t)["reason_code"] != "setting-type-invalid" {
		t.Fatalf("a non-boolean = %d %s", r.status, r.body)
	}
}

func TestScenarioSettingNameMustBeFree(t *testing.T) {
	text := strings.Replace(scenarioDocument, "name: unknown_number", "name: status_code", 1)
	path := filepath.Join(t.TempDir(), "api.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := oas.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = New(doc, Options{Config: Config{Name: "test-mock", ControlURL: "http://127.0.0.1:9100"}})
	if err == nil || !strings.Contains(err.Error(), "status_code") {
		t.Fatalf("New err = %v, want a refusal that names status_code", err)
	}
}

func TestScenarioEffectRequiresProbeOperation(t *testing.T) {
	for _, tc := range []struct {
		name       string
		operations string
		wantEffect bool
	}{
		{"names probe", "[lookupNote, createNote]", true},
		{"does not name probe", "[createNote]", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := strings.Replace(scenarioDocument, "[lookupNote, createNote]", tc.operations, 1)
			h := newHarness(t, text, nil)
			for _, setting := range h.eng.Manifest().Settings {
				if setting.Name == "unknown_number" {
					if (setting.Effect != nil) != tc.wantEffect {
						t.Fatalf("effect = %+v, want effect %v", setting.Effect, tc.wantEffect)
					}
					return
				}
			}
			t.Fatal("unknown_number is missing")
		})
	}
}

func feedWithScenario(name string) string {
	return strings.Replace(feedDocument, "paths:\n", "x-scenario-settings:\n  - name: "+name+"\n    status: 503\n    operations: [listOrders]\npaths:\n", 1)
}

func TestScenarioSettingRefusesTheExampleSettingPrefix(t *testing.T) {
	path := filepath.Join(t.TempDir(), "api.yaml")
	if err := os.WriteFile(path, []byte(feedWithScenario("operation_example.list_orders")), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := oas.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = New(doc, Options{Config: Config{Name: "test-mock", ControlURL: "http://127.0.0.1:9100"}})
	if err == nil || !strings.Contains(err.Error(), "operation_example.list_orders") {
		t.Fatalf("New err = %v, want a refusal that names the scenario", err)
	}
}

func TestScenarioLivesBesideNamedExamples(t *testing.T) {
	h := newHarness(t, feedWithScenario("orders_down"), nil)
	found := false
	for _, s := range h.eng.Manifest().Settings {
		if s.Name == exampleSetting {
			found = true
		}
		if s.Name == exampleSetting+"_2" {
			t.Fatalf("the example selector was renamed to %s", s.Name)
		}
	}
	if !found {
		t.Fatalf("the manifest lacks %s", exampleSetting)
	}
	base := h.open("run-beside")
	if r := h.set("run-beside", `{"orders_down":true,"`+exampleSetting+`":"zero"}`); r.status != http.StatusOK {
		t.Fatalf("set = %d %s", r.status, r.body)
	}
	if r := send(t, http.MethodGet, base+"/orders", "", nil); r.status != 503 {
		t.Fatalf("scenario on = %d %s, want 503", r.status, r.body)
	}
	if r := h.set("run-beside", `{"orders_down":false}`); r.status != http.StatusOK {
		t.Fatalf("set off = %d %s", r.status, r.body)
	}
	if got := getOrders(t, base); got != zeroBody {
		t.Fatalf("scenario off must answer the selected example, got %s", got)
	}
}

func TestOperationStatusPrecedesScenarioAndGlobalFaults(t *testing.T) {
	h := newHarness(t, scenarioDocument, nil)
	base := h.open("run-precedence")
	if r := h.set("run-precedence", `{"unknown_number":true,"operation_status.lookup_note":503,"status_code":500,"fail_rate":1}`); r.status != 200 {
		t.Fatalf("set = %d %s", r.status, r.body)
	}
	if r := send(t, http.MethodGet, base+"/notes/n1", "", nil); r.status != 503 {
		t.Fatalf("operation status must win = %d %s", r.status, r.body)
	}
	if r := send(t, http.MethodPost, base+"/notes", `{"text":"hello"}`, map[string]string{"Content-Type": "application/json"}); r.status != 404 {
		t.Fatalf("scenario must win over global faults = %d %s", r.status, r.body)
	}
}
