package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/saphan-ai/mock-studio/mocks/openapi/internal/oas"
)

func loadDocument(t *testing.T, document string) *oas.Document {
	t.Helper()
	path := filepath.Join(t.TempDir(), "api.yaml")
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := oas.Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return doc
}

// An example with an empty key could never be chosen (the control API accepts no empty value), so the mock refuses it at start.
func TestAnExampleWithAnEmptyKeyIsRefusedAtStart(t *testing.T) {
	doc := loadDocument(t, `
openapi: 3.1.0
info: {title: Empty key, version: "1"}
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
                first: {value: [1]}
                "": {value: []}
`)
	_, _, _, err := BuildManifest(doc, Config{Name: "test-mock", ControlURL: "http://127.0.0.1:9100"})
	if err == nil || !strings.Contains(err.Error(), "listOrders") {
		t.Fatalf("an example with an empty key was not refused by name: %v", err)
	}
}

// A document with many examples and long keys keeps the description inside its cut, on a character boundary, and the
// allowed list grows with the keys, one entry each, inside the manifest schema.
func TestManyExamplesWithLongKeysStayInsideTheManifestBounds(t *testing.T) {
	const n = 200
	var b strings.Builder
	b.WriteString("openapi: 3.1.0\ninfo: {title: Many, version: \"1\"}\npaths:\n  /orders:\n    get:\n      operationId: listOrders\n      responses:\n        \"200\":\n          description: ok\n          content:\n            application/json:\n              examples:\n")
	for i := 0; i < n; i++ {
		key := strings.Repeat("é", 40) + "-" + string(rune('a'+i/26)) + string(rune('a'+i%26))
		b.WriteString("                " + key + ": {value: [1]}\n")
	}
	h := newHarness(t, b.String(), nil)
	var decl SettingDecl
	for _, s := range h.eng.Manifest().Settings {
		if strings.HasPrefix(s.Name, "operation_example") {
			decl = s
		}
	}
	if decl.Name == "" {
		t.Fatal("no example setting was declared")
	}
	if len(decl.Allowed) != n+1 {
		t.Fatalf("allowed holds %d values, want %d (reset and one per key)", len(decl.Allowed), n+1)
	}
	if len(decl.Description) > maxDescription || !utf8.ValidString(decl.Description) {
		t.Fatalf("description is %d bytes, valid=%v; want at most %d and valid UTF-8", len(decl.Description), utf8.ValidString(decl.Description), maxDescription)
	}
	var doc any
	if err := json.Unmarshal(h.eng.ManifestJSON(), &doc); err != nil {
		t.Fatal(err)
	}
	if err := compile(t, "schemas/mocks-manifest-v1.schema.json").Validate(doc); err != nil {
		t.Fatalf("the manifest breaks its schema: %v", err)
	}
}

func TestTruncateRunesCutsOnACharacterBoundary(t *testing.T) {
	s := strings.Repeat("é", 10) // two bytes each
	for n := 0; n <= len(s)+2; n++ {
		got := truncateRunes(s, n)
		if len(got) > n || !utf8.ValidString(got) || !strings.HasPrefix(s, got) {
			t.Fatalf("truncateRunes(%d) = %q (%d bytes)", n, got, len(got))
		}
		if want := min(n, len(s)) / 2 * 2; len(got) != want {
			t.Fatalf("truncateRunes(%d) kept %d bytes, want %d", n, len(got), want)
		}
	}
}
