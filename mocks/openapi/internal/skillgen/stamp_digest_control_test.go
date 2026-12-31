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

// probeInput builds the Input of one generation from richSpec: the document, the manifest and the
// relative paths the generated skill stamps into its front matter.
func probeInput(t *testing.T, existing []byte) Input {
	t.Helper()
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
	return Input{Doc: doc, ManifestJSON: m.JSON(), SpecRel: "examples/billing/openapi.yaml", ModuleRel: "mocks/openapi", Existing: existing}
}

// removeFirstFieldLine removes only the front-matter digest field: a file from before the guard
// whose hand section documents the field.
func removeFirstFieldLine(text string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "  "+digestFieldName+":") {
			return strings.Join(append(lines[:i:i], lines[i+1:]...), "\n")
		}
	}
	return text
}

// TestStampRestampsACRLFFile is OW2's control: stampDigest normalises CRLF the way digestLines
// does, so re-stamping an already-stamped CRLF file is not refused as "has no front matter"
// and reproduces the stamped bytes.
func TestStampRestampsACRLFFile(t *testing.T) {
	first := mustBuild(t, richSpec, nil)
	stamped, err := StampDigest(first)
	if err != nil {
		t.Fatalf("stamping failed: %v", err)
	}
	crlf := []byte(strings.ReplaceAll(string(stamped), "\n", "\r\n"))
	again, err := StampDigest(crlf)
	if err != nil {
		t.Fatalf("re-stamping a stamped CRLF file failed: %v", err)
	}
	if !bytes.Equal(again, stamped) {
		t.Fatalf("re-stamping a stamped CRLF file did not reproduce the stamped bytes:\n%s", firstDifference(again, stamped))
	}
	if strings.Contains(string(again), "\r") {
		t.Fatalf("the re-stamped file still carries carriage returns")
	}
}

// TestFieldSpelledHandLineSurvivesStamp is OW3+OW6: a pre-guard file whose hand section spells
// the digest field keeps that person-written line through --digest and the next regenerate.
// Named for the property (E19), not the probe; t.Fatalf on either error so a refusing stamp or a
// failing regenerate can never leave this control silently green.
func TestFieldSpelledHandLineSurvivesStamp(t *testing.T) {
	first := mustBuild(t, richSpec, nil)
	person := "  saphan.generated-digest: sha256:<the value the generator writes>"
	edited := strings.Replace(string(first), defaultHand("flows"), "## Flows\n\nThe front matter carries:\n\n"+person+"\n", 1)
	pre := removeFirstFieldLine(edited)
	stamped, err := DigestStamp([]byte(pre), probeInput(t, []byte(pre)))
	if err != nil {
		t.Fatalf("the stamp refused a pre-guard file whose hand section spells the field: %v", err)
	}
	if !strings.Contains(string(stamped), person) {
		t.Errorf("--digest overwrote the person's hand-section line %q", person)
	}
	out, err := build(t, richSpec, stamped)
	if err != nil {
		t.Fatalf("the regenerate after the stamp failed: %v", err)
	}
	if !strings.Contains(string(out), person) {
		t.Errorf("the regenerate after the stamp lost the person's hand-section line %q", person)
	}
}
