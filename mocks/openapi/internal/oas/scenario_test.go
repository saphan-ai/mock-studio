package oas

import (
	"strings"
	"testing"
)

const scenarioDoc = `
openapi: 3.1.0
info: {title: Notes, version: "1"}
x-scenario-settings:
  - name: unknown_number
    description: Answer the declared unknown error.
    status: 404
    operations: [lookupNote]
paths:
  /notes/{id}:
    get:
      operationId: lookupNote
      parameters:
        - {name: id, in: path, required: true, schema: {type: string}}
      responses:
        "200": {description: ok}
        "404": {description: missing}
`

func TestScenarioSettingIsReadFromTheDocument(t *testing.T) {
	d := loadText(t, scenarioDoc)
	if len(d.Scenarios) != 1 {
		t.Fatalf("scenarios = %d", len(d.Scenarios))
	}
	sc := d.Scenarios[0]
	if sc.Name != "unknown_number" || sc.Status != 404 || len(sc.Operations) != 1 || sc.Operations[0] != "lookupNote" {
		t.Fatalf("scenario = %+v", sc)
	}
}

func TestScenarioSettingRefusesADeclarationTheDocumentCannotAnswer(t *testing.T) {
	cases := map[string]struct{ text, want string }{
		"unknown operation":     {strings.Replace(scenarioDoc, "lookupNote]", "missing]", 1), "not an operationId"},
		"status not declared":   {strings.Replace(scenarioDoc, "status: 404", "status: 409", 1), "does not declare status 409"},
		"status outside range":  {strings.Replace(scenarioDoc, "status: 404", "status: 302", 1), "status must be an integer from 400 to 599"},
		"non-integer status":    {strings.Replace(scenarioDoc, "status: 404", "status: 404.5", 1), "status must be an integer from 400 to 599"},
		"not an array":          {strings.Replace(scenarioDoc, "x-scenario-settings:\n  - name: unknown_number\n    description: Answer the declared unknown error.\n    status: 404\n    operations: [lookupNote]\n", "x-scenario-settings: true\n", 1), "must be an array"},
		"duplicate name":        {strings.Replace(scenarioDoc, "paths:", "  - name: unknown_number\n    status: 404\n    operations: [lookupNote]\npaths:", 1), "reuses the setting name"},
		"operation named twice": {strings.Replace(scenarioDoc, "paths:", "  - name: other_scenario\n    status: 404\n    operations: [lookupNote]\npaths:", 1), "already named by setting"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Load(writeDoc(t, tc.text))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load error = %v, want %q", err, tc.want)
			}
		})
	}
}
