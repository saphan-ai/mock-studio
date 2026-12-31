package skillgen

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
)

// The digest guard: the digest stamped into the front matter settles whether a person wrote into the
// generated part of a skill, so nothing is classified by line shape any more.

// TestDigestStampsAndRoundTrips: every generated skill carries the digest, and regenerating unchanged
// inputs changes nothing, digest included.
func TestDigestStampsAndRoundTrips(t *testing.T) {
	first := mustBuild(t, richSpec, nil)
	digest := digestFieldLine(string(first))
	if digest == "" {
		t.Fatalf("the generated skill carries no saphan.generated-digest:\n%s", first)
	}
	if !digestRe.MatchString(digest) {
		t.Fatalf("the digest field is not sha256 hex: %q", digest)
	}
	second := mustBuild(t, richSpec, first)
	if !bytes.Equal(first, second) {
		t.Fatalf("regenerating changed the bytes:\n%s", firstDifference(first, second))
	}
	third := mustBuild(t, richSpec, second)
	if !bytes.Equal(second, third) {
		t.Fatal("the third generation differs from the second")
	}
}

// TestDigestMatchesTheTextItNames: the stored digest equals the digest of the text outside the hand
// sections with the field itself excluded.
func TestDigestMatchesTheTextItNames(t *testing.T) {
	first := mustBuild(t, richSpec, nil)
	text := string(first)
	lines := strings.Split(text, "\n")
	var without []string
	for _, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), digestFieldName+":") {
			continue
		}
		without = append(without, l)
	}
	want := "sha256:" + digestOf([]byte(strings.Join(without, "\n")))
	if !strings.Contains(text, "  "+digestFieldName+": "+want) {
		t.Fatalf("the stored digest does not match the text it names (got %q)", digestFieldLine(text))
	}
}

// TestPersonEditIsRefusedByLine: a person's line added to the generated part is refused by name,
// naming the line and what to do, and nothing is written.
func TestPersonEditIsRefusedByLine(t *testing.T) {
	first := mustBuild(t, richSpec, nil)
	tampered := string(first) + "\nA note a person wrote in the generated part.\n"
	_, err := build(t, richSpec, []byte(tampered))
	if err == nil {
		t.Fatalf("the person's edit of generated text was accepted")
	}
	for _, w := range []string{"line", "lost", digestFieldName} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("the refusal does not name %q: %v", w, err)
		}
	}
}

// TestHandSectionEditStillRegenerates: a person's edit inside a hand section is not the generated
// part, so regeneration proceeds and keeps it.
func TestHandSectionEditStillRegenerates(t *testing.T) {
	first := mustBuild(t, richSpec, nil)
	sentence := "Pay an invoice, then read it back."
	edited := strings.Replace(string(first), defaultHand("flows"), "## Flows\n\n"+sentence+"\n", 1)
	if edited == string(first) {
		t.Fatal("the default flows text was not found to replace")
	}
	out, err := build(t, richSpec, []byte(edited))
	if err != nil {
		t.Fatalf("a hand-section edit was refused: %v", err)
	}
	if !strings.Contains(string(out), sentence) {
		t.Errorf("the hand-written text was dropped:\n%s", out)
	}
	if third := mustBuild(t, richSpec, out); !bytes.Equal(out, third) {
		t.Fatalf("regenerating changed the bytes:\n%s", firstDifference(out, third))
	}
}

// TestMissingDigestRefusesToMigrate: a file from before this change (no digest field) is refused
// with a message naming the stamp command.
func TestMissingDigestRefusesToMigrate(t *testing.T) {
	first := mustBuild(t, richSpec, nil)
	lines := strings.Split(string(first), "\n")
	var without []string
	for _, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), digestFieldName+":") {
			continue
		}
		without = append(without, l)
	}
	_, err := build(t, richSpec, []byte(strings.Join(without, "\n")))
	if err == nil {
		t.Fatalf("an unstamped skill was regenerated blindly")
	}
	for _, w := range []string{digestFieldName, "--digest", "baseline"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("the refusal does not name %q: %v", w, err)
		}
	}
}

// TestStampUntouchedStampsCleanly is the negative control for stamping after a person's edit:
// an untouched file from before the guard stamps and regenerates with no change at all.
func TestStampUntouchedStampsCleanly(t *testing.T) {
	first := mustBuild(t, richSpec, nil)
	stamped, err := StampDigest(withoutDigestField(first))
	if err != nil {
		t.Fatalf("stamping an untouched unstamped file failed: %v", err)
	}
	second, err := build(t, richSpec, stamped)
	if err != nil {
		t.Fatalf("regenerating the stamped untouched file failed: %v", err)
	}
	if !bytes.Equal(stamped, second) {
		t.Fatalf("regenerating changed the stamped untouched file:\n%s", firstDifference(stamped, second))
	}
}

// TestDigestExcludesOneFieldLine holds that every line spelled saphan.generated-digest:
// anywhere used to be left out of the digest, so a person's such line was dropped silently.
// Only the one front-matter field line at its generated position is excluded now; every other
// such line is digested, so regenerating a file that carries one is refused by name.
func TestDigestExcludesOneFieldLine(t *testing.T) {
	first := mustBuild(t, richSpec, nil)
	cases := map[string]struct {
		added string
		at    string // "body": before the Errors section; "field": after the stored digest field
	}{
		"body":     {added: "saphan.generated-digest: remember to bump this", at: "body"},
		"indented": {added: "  saphan.generated-digest: my own note", at: "body"},
		"field":    {added: "  saphan.generated-digest: my own note", at: "field"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var tampered string
			switch c.at {
			case "body":
				tampered = insertBeforeLine(string(first), "## Errors and what to do", c.added)
			case "field":
				tampered = insertAfterDigestField(string(first), c.added)
			default:
				t.Fatal("bad case")
			}
			_, err := build(t, richSpec, []byte(tampered))
			if err == nil {
				t.Fatalf("the line %q was left out of the digest and dropped silently", c.added)
			}
			if !strings.Contains(err.Error(), "line ") {
				t.Errorf("the refusal names no line: %v", err)
			}
		})
	}
}

// TestStampDigestCliShape is the unit shape of `openapi-mock skill --digest`: it stamps an unstamped
// skill, is a no-op when already stamped, and refuses a skill whose hand sections cannot be read.
func TestStampDigestCliShape(t *testing.T) {
	first := mustBuild(t, richSpec, nil)
	stamped, err := StampDigest(first)
	if err != nil {
		t.Fatalf("stamping a fresh skill failed: %v", err)
	}
	if !strings.Contains(string(stamped), "  saphan.generated-digest: sha256:") {
		t.Fatalf("stamping did not add the digest field:\n%s", stamped)
	}
	again, err := StampDigest(stamped)
	if err != nil {
		t.Fatalf("restamping failed: %v", err)
	}
	if !bytes.Equal(stamped, again) {
		t.Fatalf("restamping changed the bytes:\n%s", firstDifference(stamped, again))
	}
	broken := append([]byte(string(first)), []byte("<!-- hand:end nowhere -->\n")...)
	if _, err := StampDigest(broken); err == nil {
		t.Fatalf("stamping a skill with unreadable hand sections was accepted")
	}
}

// withoutDigestField returns text with every saphan.generated-digest line removed: a file from
// before this change.
func withoutDigestField(text []byte) []byte {
	var kept []string
	for _, l := range strings.Split(string(text), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), digestFieldName+":") {
			continue
		}
		kept = append(kept, l)
	}
	return []byte(strings.Join(kept, "\n"))
}

// insertBeforeLine adds added right before the first line equal to marker.
func insertBeforeLine(text, marker, added string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if l == marker {
			lines = append(lines, "")
			copy(lines[i+1:], lines[i:])
			lines[i] = added
			return strings.Join(lines, "\n")
		}
	}
	return text + "\n" + added
}

// insertAfterDigestField adds added right after the first saphan.generated-digest field line.
func insertAfterDigestField(text, added string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), digestFieldName+":") {
			lines = append(lines, "")
			copy(lines[i+2:], lines[i+1:])
			lines[i+1] = added
			return strings.Join(lines, "\n")
		}
	}
	return text + "\n" + added
}

// digestFieldLine returns the stored saphan.generated-digest line of a skill text.
func digestFieldLine(text string) string {
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), digestFieldName+":") {
			return l
		}
	}
	return ""
}

var digestRe = regexp.MustCompile(`^  saphan\.generated-digest: sha256:[0-9a-f]{64}$`)

// TestDigestLostLineStatesTheSentenceOnce holds that every digestLostLine refusal states
// "saphan.generated-digest no longer matches the file" exactly once. Without the fix the inline
// literal and digestStale(field) say it twice.
func TestDigestLostLineStatesTheSentenceOnce(t *testing.T) {
	if got := strings.Count(digestLostLine(7, "old", "new", digestFieldName).Error(), "no longer matches the file"); got != 1 {
		t.Fatalf("digestLostLine states the sentence %d times, want exactly 1", got)
	}
}

// TestDigestFieldValueNeedsTwoSpaces is OW1's control: digestFieldValue shares frontMatterClose and
// matches exactly the two-space prefix the other readers use; a field-spelled line with any other
// indent in the front matter is not the stored field.
func TestDigestFieldValueNeedsTwoSpaces(t *testing.T) {
	text := []byte("---\nname: x\nlicense: Apache-2.0\nmetadata:\n  saphan.origin: mock-studio/mocks/openapi\nsaphan.generated-digest: sha256:decoy\n  saphan.generated-digest: sha256:real\n---\n")
	if got := digestFieldValue(text); got != "real" {
		t.Fatalf("digestFieldValue returned %q, want the front-matter field's %q", got, "real")
	}
}
