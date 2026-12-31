package skillgen

import (
	"bytes"
	"strings"
	"testing"
)

// Properties of the hand-written parts of a generated skill: each test keeps a case that once produced a wrong result.

// editedSkill is a generated skill whose flows section holds a sentence of a person's.
func editedSkill(t *testing.T) (first, edited, sentence string) {
	t.Helper()
	first = string(mustBuild(t, richSpec, nil))
	sentence = "Pay an invoice, then read it back."
	edited = strings.Replace(first, defaultHand("flows"), "## Flows\n\n"+sentence+"\n", 1)
	if edited == first {
		t.Fatal("the default flows text was not found to replace")
	}
	return first, edited, sentence
}

// refusedByLineOrKept requires that a skill with a person's sentence either is refused with a line number or
// comes back with the sentence: never the default text silently.
func refusedByLineOrKept(t *testing.T, existing, sentence string) {
	t.Helper()
	out, err := build(t, richSpec, []byte(existing))
	if err != nil {
		if !strings.Contains(err.Error(), "line ") && !strings.Contains(err.Error(), "carriage return") {
			t.Errorf("the refusal names no line: %v", err)
		}
		return
	}
	if !strings.Contains(string(out), sentence) {
		t.Errorf("the hand-written text was dropped and nothing said so:\n%s", out)
	}
}

// Every near miss of the marker keyword, as the begin marker only, the end marker only and both: refused by
// line, or the text kept. Never dropped. The set holds what no ASCII-only reading of the keyword sees: a
// no-break space, a full-width colon, two colons, a hyphen, a plain space, a zero-width space.
func TestNearMissSweepDropsNoLine(t *testing.T) {
	_, edited, sentence := editedSkill(t)
	words := []string{
		"Hand:%s", "HAND:%s", "hAnD:%s", "hand: %s", "hand :%s", "hand : %s", "hand:\t%s", "hand:  %s",
		"hand\u00a0:%s", "hand:\u00a0%s", "hand\u00a0%s", "hand：%s", "hand： %s", "hand::%s", "hand:::%s",
		"hand-%s", "hand %s", "hand_%s", "hand.%s", "hand/%s", "hand;%s", "hand\u200b:%s", "hand\u2003%s",
		"hand=%s", "hand%s",
	}
	frames := []string{
		"<!-- %s flows -->", "<!--%s flows-->", "<!-- %s flows --> ", "  <!-- %s flows -->", "\u00a0<!-- %s flows -->", "<!--  %s  flows  -->",
		"x <!-- %s flows -->", "- <!-- %s flows -->", "<!— %s flows —>", "<! -- %s flows -->", "<!-- %s flows —>",
		"> <!-- %s flows -->", "<!--- %s flows --->", "[//]: # (%s flows)", "<!-- %s flows -- >", "<!-- %s flows",
	}
	for _, w := range words {
		for _, f := range frames {
			begin := strings.ReplaceAll(f, "%s", strings.Replace(w, "%s", "begin", 1))
			end := strings.ReplaceAll(f, "%s", strings.Replace(w, "%s", "end", 1))
			for _, side := range []string{"begin", "end", "both"} {
				existing := edited
				if side != "end" {
					existing = strings.Replace(existing, "<!-- hand:begin flows -->", begin, 1)
				}
				if side != "begin" {
					existing = strings.Replace(existing, "<!-- hand:end flows -->", end, 1)
				}
				if existing == edited {
					t.Fatalf("%q %q %s: nothing changed", w, f, side)
				}
				// a marker no reader knows cannot keep the text, so every such file is refused, by line
				out, err := build(t, richSpec, []byte(existing))
				if err == nil {
					t.Fatalf("near miss %q in frame %q on the %s marker: written without the person's text %q:\n%s", w, f, side, sentence, out)
				}
				if !strings.Contains(err.Error(), "line ") {
					t.Fatalf("near miss %q in frame %q on the %s marker: the refusal names no line: %v", w, f, side, err)
				}
			}
		}
	}
}

// The two cases that were found wrong, in the test that already holds the others.
func TestNearMissMarkersNamedByReviewsAreRefused(t *testing.T) {
	_, edited, sentence := editedSkill(t)
	both := func(b, e string) string {
		return strings.Replace(strings.Replace(edited, "<!-- hand:begin flows -->", b, 1), "<!-- hand:end flows -->", e, 1)
	}
	for name, existing := range map[string]string{
		"nbsp-both":         both("<!-- hand:\u00a0begin flows -->", "<!-- hand:\u00a0end flows -->"),
		"double-colon-both": both("<!-- hand::begin flows -->", "<!-- hand::end flows -->"),
		"fullwidth-both":    both("<!-- hand：begin flows -->", "<!-- hand：end flows -->"),
		"hyphen-both":       both("<!-- hand-begin flows -->", "<!-- hand-end flows -->"),
		"space-both":        both("<!-- hand begin flows -->", "<!-- hand end flows -->"),
		"lone-cr":           strings.ReplaceAll(edited, "\n", "\r"),
	} {
		t.Run(name, func(t *testing.T) { refusedByLineOrKept(t, existing, sentence) })
	}
}

const modeSpecPath = `  /modes:
    post:
      operationId: setMode
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              required: [mode]
              properties:
                mode: {type: string, enum: ["MODE"]}
      responses:
        "200":
          description: ok
  /payments:`

// A request body generated from an enum that holds the marker words: the worked call sends the document's
// value, byte for byte.
func TestWorkedCallSendsTheDocumentsValue(t *testing.T) {
	for _, mode := range []string{"hand:end", "hand: begin", "Hand:End", "<!-- hand:begin flows -->", "hand\u00a0begin"} {
		spec := strings.Replace(richSpec, "  /payments:", strings.Replace(modeSpecPath, "MODE", mode, 1), 1)
		out := string(mustBuild(t, spec, nil))
		want := `-d '{"mode":"` + mode + `"}'`
		if !strings.Contains(out, want) {
			t.Errorf("the worked call does not send the document's value %q:\n%s", mode, callLines(out))
		}
	}
}

func callLines(skill string) string {
	var b strings.Builder
	for _, l := range strings.Split(skill, "\n") {
		if strings.HasPrefix(l, "curl ") {
			b.WriteString(l + "\n")
		}
	}
	return b.String()
}

// A person's own prose that uses the word hand before a colon, in the hand-written sections, survives
// generation and a second generation, byte for byte.
func TestAPersonsProseMentioningHandSurvives(t *testing.T) {
	first := string(mustBuild(t, richSpec, nil))
	prose := "## Flows\n\nOn the other hand: beginners pay first.\nA hand: end-of-day flush.\nThe words hand:begin and hand:end open and close a section.\n`<!-- not at the start -->` hand:begin\n"
	edited := strings.Replace(first, defaultHand("flows"), prose, 1)
	second := mustBuild(t, richSpec, []byte(edited))
	if !strings.Contains(string(second), prose) {
		t.Fatalf("a person's prose was lost:\n%s", second)
	}
	if third := mustBuild(t, richSpec, second); !bytes.Equal(second, third) {
		t.Fatalf("regenerating changed the bytes:\n%s", firstDifference(second, third))
	}
}

// An operationId that holds the marker words is written into the skill, and the generator reads its own output
// back: no refusal, identical bytes.
func TestAnOperationIDHoldingMarkerWordsRoundTrips(t *testing.T) {
	for _, id := range []string{"handBegin", "handEnd", "pickHandEnd", "hand_begin", "hand_end_flows"} {
		spec := strings.Replace(richSpec, "operationId: getInvoice", "operationId: "+id, 1)
		first := mustBuild(t, spec, nil)
		second, err := build(t, spec, first)
		if err != nil {
			t.Fatalf("%s: the generator refused its own output: %v", id, err)
		}
		if !bytes.Equal(first, second) {
			t.Fatalf("%s: the second generation differs:\n%s", id, firstDifference(first, second))
		}
	}
}

// A required header parameter whose generated value holds a line break is no valid header: no worked call is
// derived from it, so no line of the document's value reaches the start of a line of the skill.
func TestNoWorkedCallIsDerivedFromAHeaderValueWithALineBreak(t *testing.T) {
	spec := strings.Replace(richSpec, "      parameters:\n        - name: cursor\n", "      parameters:\n        - name: X-Trace\n          in: header\n          required: true\n          schema: {type: string, enum: [\"a\\n<!-- hand:begin flows -->\"]}\n        - name: cursor\n", 1)
	first := mustBuild(t, spec, nil)
	if n := strings.Count(string(first), "\n<!-- hand:begin flows -->\n"); n != 1 {
		t.Fatalf("the skill holds %d marker lines for flows, want the one the generator writes:\n%s", n, first)
	}
	if !strings.Contains(string(first), "holds a line break") {
		t.Errorf("the skill does not say why no call is generated:\n%s", first)
	}
	second, err := build(t, spec, first)
	if err != nil {
		t.Fatalf("the generator refused its own output: %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("the second generation differs:\n%s", firstDifference(first, second))
	}
}

// Document text that holds the marker words, in the summary, the description, a parameter and an example
// body: generate, then generate again from the output. No refusal, identical bytes.
func TestDocumentTextHoldingMarkerWordsRoundTrips(t *testing.T) {
	spec := richSpec
	for _, r := range [][2]string{
		{"summary: List invoices", "summary: \"List <!-- hand:begin flows --> invoices\""},
		{"description: Fetch one invoice. It is the one that matters.", "description: |\n        Fetch one invoice.\n        <!-- hand:end flows -->\n        hand:begin pitfalls\n          <!--hand-begin pitfalls-->"},
		{"          schema: {type: string}\n", "          description: \"<!-- hand: end pitfalls -->\"\n          schema: {type: string}\n"},
		{"example: {items: [inv-1], next_cursor: \"\"}", "example: {items: [\"hand:begin flows flows\", \"<!-- hand:end flows -->\"], next_cursor: \"hand: end\"}"},
		{"description: Too many requests.", "description: \"see <!-- hand:begin flows --> and hand:end flows\""},
	} {
		if !strings.Contains(spec, r[0]) {
			t.Fatalf("the spec has no %q to replace", r[0])
		}
		spec = strings.Replace(spec, r[0], r[1], 1)
	}
	first := mustBuild(t, spec, nil)
	second, err := build(t, spec, first)
	if err != nil {
		t.Fatalf("the generator refused its own output: %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("the second generation differs from the first:\n%s", firstDifference(first, second))
	}
	if third := mustBuild(t, spec, second); !bytes.Equal(second, third) {
		t.Fatalf("the third generation differs:\n%s", firstDifference(second, third))
	}
}

// A section a person marked as hand text with a near-miss marker, elsewhere in the file than the two known
// sections, is refused by line even when both known sections have exact markers: the generator would
// rewrite that part of the file, and the person's text would go without a word.
func TestANearMissSectionOutsideTheKnownSectionsIsRefused(t *testing.T) {
	_, edited, _ := editedSkill(t)
	for name, tail := range map[string]string{
		"capital":    "\n<!-- Hand:begin notes -->\nmy notes\n<!-- Hand:end notes -->\n",
		"space":      "\n<!-- hand: begin notes -->\nmy notes\n<!-- hand: end notes -->\n",
		"begin-only": "\n<!-- Hand:begin notes -->\nmy notes\n",
		"nbsp":       "\n<!-- hand: begin notes -->\nmy notes\n<!-- hand: end notes -->\n",
		"all-caps":   "\n<!-- HAND:BEGIN notes -->\nmy notes\n<!-- HAND:END notes -->\n",
	} {
		t.Run(name, func(t *testing.T) {
			out, err := build(t, richSpec, []byte(edited+tail))
			if err == nil {
				t.Fatalf("written without the person's section and nothing said so:\n%s", out)
			}
			if !strings.Contains(err.Error(), "line ") {
				t.Errorf("the refusal names no line: %v", err)
			}
		})
	}
}

// A generated line that changed because the document changed is not a person's text: regenerating a skill
// whose sections are exact still succeeds after the document is edited.
func TestRegeneratingAfterTheDocumentChangedStillSucceeds(t *testing.T) {
	_, edited, sentence := editedSkill(t)
	changed := strings.Replace(richSpec, "List invoices", "List all invoices", 1)
	if changed == richSpec {
		t.Fatal("the summary to change was not found")
	}
	out, err := build(t, changed, []byte(edited))
	if err != nil {
		t.Fatalf("a changed document was refused: %v", err)
	}
	if !strings.Contains(string(out), sentence) {
		t.Errorf("the hand-written text was dropped:\n%s", out)
	}
}

// O-4 control: a comment line whose hand keyword this reader cannot spell
// (hnad), placed outside both exact sections, is refused by line number: the
// text it marks is never dropped silently. Red at the base: written silently.
func TestMisspeltKeywordMarkerRefused(t *testing.T) {
	_, edited, sentence := editedSkill(t)
	existing := edited + "\n<!-- hnad:begin notes -->\nmy notes\n<!-- hnad:end notes -->\n"
	out, err := build(t, richSpec, []byte(existing))
	if err == nil {
		t.Fatalf("the misspelt marker line was written without its text and nothing said so:\n%s", out)
	}
	if !strings.Contains(err.Error(), "line ") {
		t.Errorf("the refusal names no line: %v", err)
	}
	if strings.Contains(string(out), sentence) {
		t.Errorf("the hand-written text was dropped and nothing said so:\n%s", out)
	}
}

// O-5 control: a generated line that holds hand and end (a summary) is a
// document change, not a person's marker: regenerating after the document
// changed still succeeds. Red at the base: refused as a person's marker.
func TestHandLineDocumentChangeRegenerates(t *testing.T) {
	spec := strings.Replace(richSpec, "List invoices", "Handle invoices from the backend", 1)
	if spec == richSpec {
		t.Fatal("the summary to change was not found")
	}
	first := string(mustBuild(t, spec, nil))
	sentence := "Pay an invoice, then read it back."
	edited := strings.Replace(first, defaultHand("flows"), "## Flows\n\n"+sentence+"\n", 1)
	if edited == first {
		t.Fatal("the default flows text was not found to replace")
	}
	back := strings.Replace(spec, "Handle invoices from the backend", "List invoices", 1)
	out, err := build(t, back, []byte(edited))
	if err != nil {
		t.Fatalf("a changed document was refused: %v", err)
	}
	if !strings.Contains(string(out), "List invoices") {
		t.Errorf("the document's change is not in the skill:\n%s", out)
	}
	if !strings.Contains(string(out), sentence) {
		t.Errorf("the hand-written text was dropped:\n%s", out)
	}
}

// TestProbeNearMiss holds near-miss lines for the hand-section markers, made into assertions.
// Every row sits outside the exact sections. A lost comment-form line outside the
// sections is never dropped silently any more: it is refused by line, whatever its
// spelling, because the digest over the generated text no longer matches.
func TestProbeNearMiss(t *testing.T) {
	_, edited, _ := editedSkill(t)
	single := func(line string) string { return "\n" + line + "\n" }
	pair := func(b, e string) string { return "\n" + b + "\nmy notes\n" + e + "\n" }
	cases := []struct {
		name, tail string
	}{
		// comment-form marker lines with a misspelling, still refused by line
		{"c1-dash", pair("<!-- hnad-begin-notes -->", "<!-- hnad:end notes -->")},
		{"c1-underscore", pair("<!-- hnad_begin_notes -->", "<!-- hnad_end_notes -->")},
		{"c1-dot", pair("<!-- hnad.begin.notes -->", "<!-- hnad.end.notes -->")},
		{"c1-nbsp", pair("<!-- hnad\u00a0begin\u00a0notes -->", "<!-- hnad\u00a0end\u00a0notes -->")},
		{"c1-zwsp", pair("<!-- ha\u200bnd:be\u200bgin notes -->", "<!-- ha\u200bnd:en\u200bd notes -->")},
		{"c1-cyrillic", pair("<!-- h\u0430nd:b\u0435gin notes -->", "<!-- h\u0430nd:\u0435nd notes -->")},
		{"c1-link", "\n[comment]: <> (hnad:begin notes)\nmy notes\n[comment]: <> (hnad:end notes)\n"},
		// near-miss marker lines, still refused by line
		{"ukrainian-i-in-begin", pair("<!-- hnad:beg\u0456n notes -->", "<!-- hnad:\u0435nd notes -->")},
		{"ukrainian-i-begin-only", "\n<!-- hnad:beg\u0456n notes -->\nmy notes\n"},
		{"cyrillic-komi-de-in-end", "\n<!-- hnad:en\u0501 notes -->\nmy notes\n"},
		{"fullwidth-letters", pair("<!-- \uff48\uff4e\uff41\uff44:\uff42\uff45\uff47\uff49\uff4e notes -->", "<!-- \uff48\uff4e\uff41\uff44:\uff45\uff4e\uff44 notes -->")},
		{"glued-keyword", pair("<!-- hnad:beginNotes -->", "<!-- hnad:endNotes -->")},
		{"glued-no-space", pair("<!--hnad:beginnotes-->", "<!--hnad:endnotes-->")},
		{"bare-begin-end", pair("<!-- begin -->", "<!-- end -->")},
		{"start-stop", pair("<!-- hnad:start notes -->", "<!-- hnad:stop notes -->")},
		{"multi-line-comment", "\n<!--\nhnad:begin notes\n-->\nmy notes\n<!--\nhnad:end notes\n-->\n"},
		{"plain-misspelt", single("hnad:begin notes")},
		{"plain-misspelt-space", single("hnad begin notes")},
		{"escaped-comment", pair("&lt;!-- hnad:begin notes --&gt;", "&lt;!-- hnad:end notes --&gt;")},
		{"slash-comment", pair("[//]: # (hnad:begin notes)", "[//]: # (hnad:end notes)")},
		{"soft-hyphen", pair("<!-- hnad:be\u00adgin notes -->", "<!-- hnad:e\u00adnd notes -->")},
		{"c2-plain-colon", pair("hand:begin notes", "hand:end notes")},
		{"c2-plain-space", pair("hand begin notes", "hand end notes")},
		// comment-form lines a renderer hides, dropped silently before, refused now
		{"c2-link-note", single("[note]: # (my notes)")},
		{"c2-link-underscore", single("[_]: # (my notes)")},
		{"c2-link-sign", single("[#]: # \"my notes\"")},
		{"c2-link-capital", single("[Comment]: <> (my notes)")},
		{"c2-link-glued", single("[comment]:<> (my notes)")},
		{"c2-html-bogus", single("<!hnad:begin notes>")},
		{"c2-html-pi", single("<?hnad:begin notes?>")},
		{"c2-html-cdata", single("<![CDATA[my notes]]>")},
		{"c2-format-zwsp", single("\u200b<!-- hnad:begin notes -->")},
		{"c2-format-bom", single("\ufeff<!-- hnad:begin notes -->")},
		{"c2-format-wj", single("\u2060<!-- hnad:begin notes -->")},
		{"c2-list-marker", single("- <!-- hnad:begin notes -->")},
		{"c2-quote-marker", single("> <!-- hnad:begin notes -->")},
		{"c2-fullwidth-opener", single("\uff3c!-- hnad:begin notes --\uff0e")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, err := build(t, richSpec, []byte(edited+c.tail))
			if err == nil {
				t.Fatalf("NEARMISS %s: the comment line was written without its text and nothing said so:\n%s", c.name, out)
			}
			if !strings.Contains(err.Error(), "line ") {
				t.Errorf("NEARMISS %s: the refusal names no line: %v", c.name, err)
			}
			if strings.Contains(string(out), "my notes") {
				t.Errorf("NEARMISS %s: the marked text was kept:\n%s", c.name, out)
			}
		})
	}
}

// regen generates from `from`, writes the person's flows text, then regenerates from `to`.
func regen(t *testing.T, from, to string) error {
	t.Helper()
	first := string(mustBuild(t, from, nil))
	edited := strings.Replace(first, defaultHand("flows"), "## Flows\n\nPay an invoice, then read it back.\n", 1)
	if edited == first {
		t.Fatal("no flows default")
	}
	_, err := build(t, to, []byte(edited))
	return err
}

// TestProbeFalseRefusal holds texts that must not be refused, made into assertions:
// regenerating a skill from a spec back to the base spec must not refuse: the digest of
// the generated text matches, so a document change regenerates freely. Red at the base:
// a plain-line or comment-form classifier refused the generator's own text.
func TestProbeFalseRefusal(t *testing.T) {
	cases := []struct{ name, old, new string }{
		{"c3-legend-rename", "operationId: getInvoice", "operationId: getLegend"},
		{"c3-doctype-summary", "summary: List invoices", "summary: Returns <!doctype html> at the end"},
		{"opid-endSession", "operationId: getInvoice", "operationId: endSession"},
		{"opid-beginUpload", "operationId: getInvoice", "operationId: beginUpload"},
		{"opid-getEnd", "operationId: getInvoice", "operationId: getEnd"},
		{"opid-sendEnd-snake", "operationId: getInvoice", "operationId: send_end"},
		{"summary-handshake-begin", "summary: List invoices", "summary: Begin a handshake"},
		{"summary-handle-end", "summary: List invoices", "summary: Handle the end of day"},
		{"summary-comment-end", "summary: List invoices", "summary: \"List invoices <!-- ends 2027 -->\""},
		{"summary-backend", "summary: List invoices", "summary: Handle invoices from the backend"},
		{"summary-weekend", "summary: List invoices", "summary: List weekend invoices"},
		{"summary-end-word", "summary: List invoices", "summary: List invoices to the end"},
		// operation ids and summaries that hold hand/end are document changes,
		// not a person's markers; the digest guard regenerates them freely.
		{"opid-endHand", "operationId: getInvoice", "operationId: endHand"},
		{"summary-hand-end", "summary: List invoices", "summary: Raise a hand at the end of the call"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			spec := strings.Replace(richSpec, c.old, c.new, 1)
			if spec == richSpec {
				t.Fatalf("%s: nothing replaced", c.name)
			}
			if err := regen(t, spec, richSpec); err != nil {
				t.Fatalf("FALSEREF %s: false refusal: %v", c.name, err)
			}
		})
	}
}
