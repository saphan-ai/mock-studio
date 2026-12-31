package skillgen

import (
	"strings"
	"testing"
)

// Marker-shaped lost lines outside the exact sections: a comment or a plain line
// that names hand beside begin or end is refused by line, never dropped silently.

// TestMisspeltMarkersAreRefused covers a comment line whose hand-section keyword
// this reader cannot spell — misspelt with - _ . or a no-break space separator, spelled
// with a zero-width space or Cyrillic look-alike letters inside the words, or written as
// a link comment — is refused by line outside the exact sections. The invisible and
// look-alike characters are Go escapes so the file stays ASCII.
func TestMisspeltMarkersAreRefused(t *testing.T) {
	_, edited, sentence := editedSkill(t)
	tail := func(begin, end string) string {
		return "\n" + begin + "my notes\n" + end + "\n"
	}
	cases := map[string]string{
		"dash-separated": tail("<!-- hnad-begin-notes -->", "<!-- hnad:end notes -->"),
		"underscore":     tail("<!-- hnad_begin_notes -->", "<!-- hnad_end_notes -->"),
		"dot-separated":  tail("<!-- hnad.begin.notes -->", "<!-- hnad.end.notes -->"),
		"no-break-space": tail("<!-- hnad\u00a0begin\u00a0notes -->", "<!-- hnad\u00a0end\u00a0notes -->"),
		"zero-width":     tail("<!-- ha\u200bnd:be\u200bgin notes -->", "<!-- ha\u200bnd:en\u200bd notes -->"),
		"cyrillic":       tail("<!-- h\u0430nd:b\u0435gin notes -->", "<!-- h\u0430nd:\u0435nd notes -->"),
		"link-comment":   "\n[comment]: <> (hnad:begin notes)\nmy notes\n[comment]: <> (hnad:end notes)\n",
	}
	for name, added := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := build(t, richSpec, []byte(edited+added))
			if err == nil {
				t.Fatalf("the marker line was written without its text and nothing said so:\n%s", out)
			}
			if !strings.Contains(err.Error(), "line ") {
				t.Errorf("the refusal names no line: %v", err)
			}
			if strings.Contains(string(out), sentence) {
				t.Errorf("the hand-written text was dropped and nothing said so:\n%s", out)
			}
		})
	}
}

// TestPlainHandLinesAreRefused covers a plain (non-comment) hand:begin pair outside
// the exact sections is refused by line, so the text it marks is not dropped silently.
func TestPlainHandLinesAreRefused(t *testing.T) {
	_, edited, _ := editedSkill(t)
	cases := map[string]string{
		"colon":  "\nhand:begin notes\nmy notes\nhand:end notes\n",
		"space":  "\nhand begin notes\nmy notes\nhand end notes\n",
		"begin":  "\nhand:begin notes\n",
		"end":    "\nhand:end notes\n",
		"spaced": "\nhand begin notes\n",
	}
	for name, added := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := build(t, richSpec, []byte(edited+added))
			if err == nil {
				t.Fatalf("the plain marker line was written without its text and nothing said so:\n%s", out)
			}
			if !strings.Contains(err.Error(), "line ") {
				t.Errorf("the refusal names no line: %v", err)
			}
		})
	}
}

// TestExampleCommentDropRegenerates covers that removing an operation drops its example
// comment line; regenerating is not refused and the person's flows text stays.
func TestExampleCommentDropRegenerates(t *testing.T) {
	spec := strings.Replace(richSpec, "operationId: getInvoice", "operationId: getLegend", 1)
	if spec == richSpec {
		t.Fatal("the operation to rename was not found")
	}
	first := string(mustBuild(t, spec, nil))
	if !strings.Contains(first, "<!-- example call-get-legend -->") {
		t.Fatalf("the generated skill has no example call-get-legend line:\n%s", first)
	}
	sentence := "Pay an invoice, then read it back."
	edited := strings.Replace(first, defaultHand("flows"), "## Flows\n\n"+sentence+"\n", 1)
	if edited == first {
		t.Fatal("the default flows text was not found to replace")
	}
	back := strings.Replace(spec, "operationId: getLegend", "operationId: getInvoice", 1)
	out, err := build(t, back, []byte(edited))
	if err != nil {
		t.Fatalf("a changed document was refused: %v", err)
	}
	if !strings.Contains(string(out), sentence) {
		t.Errorf("the hand-written text was dropped:\n%s", out)
	}
	if strings.Contains(string(out), "call-get-legend") {
		t.Errorf("the removed operation's example comment is still in the skill:\n%s", out)
	}
	if !strings.Contains(string(out), "call-get-invoice") {
		t.Errorf("the renamed operation's example is missing:\n%s", out)
	}
}

// TestDoctypeSummaryChangeRegenerates covers a summary holding <!doctype changing
// back regenerates without refusal and keeps the person's flows text.
func TestDoctypeSummaryChangeRegenerates(t *testing.T) {
	spec := strings.Replace(richSpec, "summary: List invoices", "summary: Returns <!doctype html> at the end", 1)
	if spec == richSpec {
		t.Fatal("the summary to change was not found")
	}
	first := string(mustBuild(t, spec, nil))
	sentence := "Pay an invoice, then read it back."
	edited := strings.Replace(first, defaultHand("flows"), "## Flows\n\n"+sentence+"\n", 1)
	if edited == first {
		t.Fatal("the default flows text was not found to replace")
	}
	back := strings.Replace(spec, "summary: Returns <!doctype html> at the end", "summary: List invoices", 1)
	out, err := build(t, back, []byte(edited))
	if err != nil {
		t.Fatalf("a changed document was refused: %v", err)
	}
	if !strings.Contains(string(out), sentence) {
		t.Errorf("the hand-written text was dropped:\n%s", out)
	}
	if strings.Contains(string(out), "<!doctype") {
		t.Errorf("the old summary is still in the skill:\n%s", out)
	}
	if !strings.Contains(string(out), "List invoices") {
		t.Errorf("the restored summary is missing:\n%s", out)
	}
}
