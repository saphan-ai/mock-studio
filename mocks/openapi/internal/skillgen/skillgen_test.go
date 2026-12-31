package skillgen

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saphan-ai/mock-studio/mocks/openapi/internal/engine"
	"github.com/saphan-ai/mock-studio/mocks/openapi/internal/oas"
)

const richSpec = `openapi: 3.0.3
info:
  title: Acme Example Billing
  version: 2.1.0
  description: A fictional billing API.
servers:
  - url: https://billing.example.com/v2
paths:
  /invoices:
    get:
      operationId: listInvoices
      summary: List invoices
      parameters:
        - name: cursor
          in: query
          schema: {type: string}
        - name: page_size
          in: query
          schema: {type: integer, minimum: 1, maximum: 50}
      responses:
        "200":
          description: A page.
          headers:
            Link: {schema: {type: string}}
          content:
            application/json:
              schema:
                type: object
                properties:
                  items: {type: array, items: {type: string}}
                  next_cursor: {type: string}
              example: {items: [inv-1], next_cursor: ""}
        "429":
          description: Too many requests.
          headers:
            Retry-After: {schema: {type: integer}}
        "503":
          description: Billing is down.
  /invoices/{invoiceId}:
    get:
      operationId: getInvoice
      description: Fetch one invoice. It is the one that matters.
      parameters:
        - name: invoiceId
          in: path
          required: true
          schema: {type: string, minLength: 3, maxLength: 12}
      responses:
        "200":
          description: The invoice.
          content:
            application/json:
              schema:
                type: object
                required: [id]
                properties:
                  id: {type: string}
        "404":
          description: No such invoice.
    delete:
      operationId: deleteInvoice
      parameters:
        - name: invoiceId
          in: path
          required: true
          schema: {type: string, pattern: "^inv-[0-9]+$"}
      responses:
        "204":
          description: Deleted.
  /payments:
    post:
      operationId: createPayment
      requestBody:
        required: true
        content:
          text/plain:
            schema: {type: string}
      responses:
        "202":
          description: Accepted.
`

// build generates the skill for a document.
func build(t *testing.T, spec string, existing []byte) ([]byte, error) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "openapi.yaml")
	if err := os.WriteFile(path, []byte(spec), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := oas.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	m, _, _, err := engine.BuildManifest(doc, engine.Config{Name: "acme-example-billing", ControlURL: "http://127.0.0.1:9100"})
	if err != nil {
		t.Fatal(err)
	}
	return Generate(Input{Doc: doc, ManifestJSON: m.JSON(), SpecRel: "examples/billing/openapi.yaml", ModuleRel: "mocks/openapi", Existing: existing})
}

func mustBuild(t *testing.T, spec string, existing []byte) []byte {
	t.Helper()
	out, err := build(t, spec, existing)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRegeneratingUnchangedInputsChangesNothing(t *testing.T) {
	first := mustBuild(t, richSpec, nil)
	second := mustBuild(t, richSpec, first)
	if !bytes.Equal(first, second) {
		t.Fatalf("regenerating from the same inputs changed the bytes:\n%s", firstDifference(first, second))
	}
	third := mustBuild(t, richSpec, second)
	if !bytes.Equal(second, third) {
		t.Fatal("the third generation differs from the second")
	}
}

func firstDifference(a, b []byte) string {
	al, bl := strings.Split(string(a), "\n"), strings.Split(string(b), "\n")
	for i := range al {
		if i >= len(bl) || al[i] != bl[i] {
			return "line " + string(rune('0'+i%10)) + ": " + al[i]
		}
	}
	return "lengths differ"
}

func TestAHandWrittenSectionSurvivesRegeneration(t *testing.T) {
	first := mustBuild(t, richSpec, nil)
	hand := "## Flows\n\nPay an invoice, then read it back.\n\n```\nnot a marker <!-- example x -->\n```\n"
	edited := strings.Replace(string(first), defaultHand("flows"), hand, 1)
	if edited == string(first) {
		t.Fatal("the default flows text was not found to replace")
	}
	// the inputs change: a new operation appears; the hand text must stay, the generated part must follow
	changed := strings.Replace(richSpec, "  /payments:", "  /refunds:\n    get:\n      operationId: listRefunds\n      responses:\n        \"200\": {description: ok}\n  /payments:", 1)
	second := mustBuild(t, changed, []byte(edited))
	if !strings.Contains(string(second), hand) {
		t.Fatalf("the hand-written section was lost:\n%s", second)
	}
	if !strings.Contains(string(second), "`listRefunds`") {
		t.Fatal("the generated part did not follow the document")
	}
	if strings.Contains(string(second), defaultHand("flows")) {
		t.Fatal("the default text came back beside the hand-written one")
	}
	if strings.Count(string(second), "hand:begin flows") != 1 {
		t.Fatal("the flows markers are not exactly one pair")
	}
}

// exampleBlock is the fenced block under the marker of the named example.
func exampleBlock(t *testing.T, skill, name string) string {
	t.Helper()
	_, rest, ok := strings.Cut(skill, "<!-- example "+name+" -->\n```\n")
	if !ok {
		t.Fatalf("the skill has no example %q", name)
	}
	block, _, _ := strings.Cut(rest, "```")
	return block
}

// The generated event assertion says its block exits 0 only if the event arrives. A bare `wait` exits 0
// whatever the background job returned, so the block must wait for the grep job by its pid.
func TestProbeBackgroundedFailureIsRefused(t *testing.T) {
	block := exampleBlock(t, string(mustBuild(t, richSpec, nil)), "assert-the-fault-event")
	if strings.Contains(block, "\nwait\n") {
		t.Errorf("the block ends in a bare wait, which exits 0 whatever the grep job returned:\n%s", block)
	}
	if !strings.Contains(block, "wait $!") {
		t.Errorf("the block does not wait for the grep job by its pid:\n%s", block)
	}
}

// Text a person wrote is kept or the generator refuses by line; it is never replaced by the default.
func TestProbeHandTextIsNeverDroppedSilently(t *testing.T) {
	first := string(mustBuild(t, richSpec, nil))
	hand := "## Flows\n\nPay an invoice, then read it back.\n"
	edited := strings.Replace(first, defaultHand("flows"), hand, 1)
	if edited == first {
		t.Fatal("the default flows text was not found to replace")
	}
	variants := map[string]string{
		"crlf":            strings.ReplaceAll(edited, "\n", "\r\n"),
		"capital":         strings.Replace(edited, "hand:begin flows", "hand:begin Flows", 1),
		"trailing-space":  strings.Replace(edited, "hand:begin flows -->", "hand:begin flows --> ", 1),
		"no-space":        strings.Replace(edited, "<!-- hand:begin flows -->", "<!--hand:begin flows-->", 1),
		"end-capital":     strings.Replace(edited, "<!-- hand:end flows -->", "<!-- hand:end Flows -->", 1),
		"end-trailing":    strings.Replace(edited, "<!-- hand:end flows -->", "<!-- hand:end flows -->  ", 1),
		"indented-marker": strings.Replace(edited, "<!-- hand:begin flows -->", "  <!-- hand:begin flows -->", 1),
		"Hand-both": strings.Replace(strings.Replace(edited, "<!-- hand:begin flows -->", "<!-- Hand:begin flows -->", 1),
			"<!-- hand:end flows -->", "<!-- Hand:end flows -->", 1),
		"HAND-both": strings.Replace(strings.Replace(edited, "<!-- hand:begin flows -->", "<!-- HAND:BEGIN flows -->", 1),
			"<!-- hand:end flows -->", "<!-- HAND:END flows -->", 1),
		"colon-space-both": strings.Replace(strings.Replace(edited, "<!-- hand:begin flows -->", "<!-- hand: begin flows -->", 1),
			"<!-- hand:end flows -->", "<!-- hand: end flows -->", 1),
	}
	for name, existing := range variants {
		t.Run(name, func(t *testing.T) {
			if existing == edited {
				t.Fatal("the variant changed nothing")
			}
			out, err := build(t, richSpec, []byte(existing))
			if err != nil {
				if !strings.Contains(err.Error(), "line ") {
					t.Errorf("the refusal names no line: %v", err)
				}
				return
			}
			if !strings.Contains(string(out), "Pay an invoice, then read it back.") {
				t.Fatalf("the hand-written text was dropped and nothing said so:\n%s", out)
			}
		})
	}
}

// Text of the document that holds the marker words is rendered into the skill; the generator must read
// its own output back on the next run.
func TestGeneratorRereadsItsOwnOutput(t *testing.T) {
	spec := strings.Replace(richSpec, "description: Too many requests.", "description: see <!-- hand:begin flows --> and hand:end flows", 1)
	if spec == richSpec {
		t.Fatal("the spec has no description to carry the marker words")
	}
	first := mustBuild(t, spec, nil)
	if _, err := build(t, spec, first); err != nil {
		t.Fatalf("the generator refused its own output: %v", err)
	}
}

// A lone-CR file is one line to the reader; the refusal quotes a bounded piece of it, not the file.
func TestARefusalQuotesABoundedLine(t *testing.T) {
	first := string(mustBuild(t, richSpec, nil))
	lone := strings.ReplaceAll(first, "\n", "\r")
	_, err := build(t, richSpec, []byte(lone))
	if err == nil {
		t.Fatal("a lone-CR file was accepted")
	}
	if len(err.Error()) > 1000 {
		t.Errorf("the refusal is %d bytes long and quotes the file", len(err.Error()))
	}
}

func TestAHandSectionTheGeneratorDoesNotKnowIsNotDropped(t *testing.T) {
	first := string(mustBuild(t, richSpec, nil))
	with := first + "\n<!-- hand:begin secrets -->\nkeep me\n<!-- hand:end secrets -->\n"
	if _, err := build(t, richSpec, []byte(with)); err == nil || !strings.Contains(err.Error(), `"secrets"`) {
		t.Fatalf("an unknown hand section was accepted or not named: %v", err)
	}
	unclosed := strings.Replace(first, "<!-- hand:end pitfalls -->", "", 1)
	if _, err := build(t, richSpec, []byte(unclosed)); err == nil || !strings.Contains(err.Error(), "pitfalls") {
		t.Fatalf("an unclosed hand section was accepted or not named: %v", err)
	}
}

func TestAManifestThatIsNotTheDocumentsIsRefused(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "openapi.yaml")
	if err := os.WriteFile(path, []byte(richSpec), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := oas.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	m, _, _, err := engine.BuildManifest(doc, engine.Config{Name: "acme-example-billing", ControlURL: "http://127.0.0.1:9100"})
	if err != nil {
		t.Fatal(err)
	}
	stale := bytes.Replace(m.JSON(), []byte("operation_status.get_invoice"), []byte("operation_status.fetch_invoice"), 1)
	_, err = Generate(Input{Doc: doc, ManifestJSON: stale, SpecRel: "x", ModuleRel: "y"})
	if err == nil || !strings.Contains(err.Error(), "not the one this document produces") {
		t.Fatalf("a stale manifest was accepted or not named: %v", err)
	}
}

func TestTheSkillSaysWhatTheDocumentDeclares(t *testing.T) {
	text := string(mustBuild(t, richSpec, nil))
	for _, want := range []string{
		"name: acme-example-billing",
		"| `listInvoices` | `GET /invoices` |",
		"| `getInvoice` | `GET /invoices/{invoiceId}` | Fetch one invoice. |",
		"| `cursor` | query | no |",
		"| `page_size` | query | no | integer, 1 to 50 |",
		"| `invoiceId` | path | yes | string, 3 to 12 characters |",
		"| `429` | Too many requests. |",     // an error the document declares, with its words
		"wait for the `Retry-After` seconds", // and what to do about it
		"| `404` | No such invoice. |",       // per operation
		"- `listInvoices` declares the paging parameters `cursor`, `page_size` and the paging headers `Link`.",
		"- `listInvoices` declares the status `429` with the headers `Retry-After`.",
		"`operation_status.list_invoices` forces another status for this operation only.",
		"| `operation_status.delete_invoice` | integer, 0 |",
		"base path `/v2`",
		"No worked call is generated for it: the parameter invoiceId has a pattern",
		"No worked call is generated for it: the request body is not JSON.",
		"<!-- example call-get-invoice -->",
		"force `429` with `status_code`",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the skill does not contain %q", want)
		}
	}
	if strings.Contains(text, "<!-- example call-delete-invoice -->") || strings.Contains(text, "<!-- example call-create-payment -->") {
		t.Error("an example was generated for an operation whose request cannot be derived")
	}
}

func TestADocumentWithNoPaginationNorRateLimitSaysSo(t *testing.T) {
	spec := `openapi: 3.0.3
info: {title: Tiny, version: "1"}
paths:
  /ping:
    get:
      operationId: ping
      responses:
        "200": {description: ok}
`
	text := string(mustBuild(t, spec, nil))
	for _, want := range []string{"The document declares no pagination", "The document declares no rate limit."} {
		if !strings.Contains(text, want) {
			t.Errorf("the skill does not say %q", want)
		}
	}
}

// The skill that ships with the example is what the generator writes for it: a stale committed skill is a red test.
func TestTheShippedExampleSkillIsCurrent(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "acme-example-orders")
	doc, err := oas.Load(filepath.Join(root, "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := os.ReadFile(filepath.Join(root, "mocks.manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	shipped, err := os.ReadFile(filepath.Join(root, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := Generate(Input{Doc: doc, ManifestJSON: manifest, SpecRel: "examples/acme-example-orders/openapi.yaml", ModuleRel: "mocks/openapi", Existing: shipped})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, shipped) {
		t.Fatalf("examples/acme-example-orders/SKILL.md is stale; run `openapi-mock skill`:\n%s", firstDifference(shipped, out))
	}
}
