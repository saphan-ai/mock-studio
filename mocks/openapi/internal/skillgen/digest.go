package skillgen

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// digestFieldName is the front-matter field under saphan.* metadata in which the generator records,
// on every generation, a digest of the generated text outside the hand sections.
const digestFieldName = "saphan.generated-digest"

// keptLine is one line of the generated part of a skill, with its 1-based line number.
type keptLine struct {
	at   int
	text string
}

// digestOf returns the sha256 (hex) of the text the generator wrote outside the hand sections:
// line endings normalised to LF, each hand-section block (begin marker, contents, end marker)
// excluded, and exactly one saphan.generated-digest line excluded: the first
// `  saphan.generated-digest:` line between the opening `---` (line 1) and the closing `---`.
// Every other line is digested, whatever its spelling — a person's line can never be left out of
// the digest just because it looks like the field. The same text is digested when it is stamped
// and when an existing file is re-checked, so the two digests match exactly when no person wrote
// into the generated part between the two generations.
//
// The exclusion rule lives in digestLines; digestOf hashes the joined .text of its kept lines.
func digestOf(text []byte) string {
	sum := sha256.Sum256([]byte(strings.Join(linesText(digestLines(text)), "\n")))
	return hex.EncodeToString(sum[:])
}

// linesText is the text of each kept line, in order: the text digestOf hashes.
func linesText(kept []keptLine) []string {
	out := make([]string, len(kept))
	for i, l := range kept {
		out[i] = l.text
	}
	return out
}

// frontMatterClose reports the index of the line that closes the front matter: the first "---"
// after the opening line at position 0, when the file opens with "---". It is -1 when the file
// does not open with "---" or the front matter is never closed. A "---" pair in the body is a
// horizontal rule, not front matter: once the front matter is closed, a body line is never re-read
// as front matter. digestFieldValue and stampDigest share this one bound.
func frontMatterClose(lines []string) int {
	if len(lines) == 0 || lines[0] != "---" {
		return -1
	}
	for i := 1; i < len(lines); i++ {
		if lines[i] == "---" {
			return i
		}
	}
	return -1
}

// digestFieldValue reads the stored digest from the front matter of an existing skill: the value
// of the saphan.generated-digest field (the "sha256:" prefix is decorative), or the empty string
// when the field is absent (a file from before this change). Only the front matter is read: it
// closes at the first closing "---", so a body horizontal-rule pair never re-opens it and a body
// field-spelled line is never mistaken for the stored value. It shares the frontMatterClose bound
// and the same "  "+digestFieldName+":" prefix test as digestLines and stampDigest.
func digestFieldValue(text []byte) string {
	t := strings.ReplaceAll(string(text), "\r\n", "\n")
	lines := strings.Split(t, "\n")
	close := frontMatterClose(lines)
	if close < 0 {
		return ""
	}
	for i := 1; i < close; i++ {
		if !strings.HasPrefix(lines[i], "  "+digestFieldName+":") {
			continue
		}
		value := strings.TrimSpace(strings.TrimPrefix(lines[i], "  "+digestFieldName+":"))
		const prefix = "sha256:"
		if strings.HasPrefix(value, prefix) {
			return value[len(prefix):]
		}
		return value
	}
	return ""
}

// digestLines returns the lines of the generated part of a skill (hand sections and the digest field
// excluded), each with its 1-based line number in the file. Only the one front-matter field line at
// its generated position is excluded: the first indented saphan.generated-digest line between the
// opening "---" (line 1) and the closing "---". digestOf hashes the joined .text of these lines.
func digestLines(text []byte) []keptLine {
	t := strings.ReplaceAll(string(text), "\r\n", "\n")
	lines := strings.Split(t, "\n")
	var out []keptLine
	open := ""
	inFront := len(lines) > 0 && lines[0] == "---"
	fieldSkipped := false
	for i, l := range lines {
		at := i + 1
		if open == "" {
			if m := markerRe.FindStringSubmatch(l); m != nil && m[1] == "begin" {
				open = m[2]
				continue
			}
			if inFront && !fieldSkipped && strings.HasPrefix(l, "  "+digestFieldName+":") {
				fieldSkipped = true
				continue
			}
			if i > 0 && inFront && l == "---" {
				inFront = false
			}
			out = append(out, keptLine{at: at, text: l})
			continue
		}
		if m := markerRe.FindStringSubmatch(l); m != nil && m[1] == "end" && m[2] == open {
			open = ""
		}
	}
	return out
}

// firstDigestDifference reports the first line at which the existing skill's generated part differs
// from the regeneration's, with the line number in the existing skill and both lines. It returns -1
// when the existing part is a prefix of the regeneration (nothing of the file would be lost line by
// line) or the two are identical.
func firstDigestDifference(existing, output []keptLine) (line int, old, new string) {
	n := len(existing)
	if len(output) < n {
		n = len(output)
	}
	for i := 0; i < n; i++ {
		if existing[i].text != output[i].text {
			return existing[i].at, existing[i].text, output[i].text
		}
	}
	if len(existing) > len(output) {
		return existing[n].at, existing[n].text, ""
	}
	return -1, "", ""
}

// FirstDigestDifference reports the first line at which the existing skill's generated part differs
// from the regeneration's: the 1-based line number in the existing skill, the existing line and the
// generated line. It returns -1 when the two are identical (or the existing part is a prefix of the
// regeneration, meaning nothing of the file would be lost line by line).
func FirstDigestDifference(existing, output []byte) (line int, old, new string) {
	return firstDigestDifference(digestLines(existing), digestLines(output))
}

// digestStale names the digest field in the refusal sentence shared by the regenerate refusal and
// the stamp refusal: the stored digest no longer matches the file.
func digestStale(field string) string {
	return fmt.Sprintf("%s no longer matches the file", field)
}

// digestLostLine is the refusal the regenerate path and DigestStamp share: line `line` of the
// existing skill would be lost, holding `old`, while the inputs now generate `new`. One helper so
// the sentence is written in one place: digestStale(field) supplies the field-stale clause, so the
// sentence states it exactly once.
func digestLostLine(line int, old, new, field string) error {
	return fmt.Errorf("line %d of the existing skill would be lost: it holds %q, but the inputs now generate %q; a person edited generated text outside the hand sections (%s); move the text into a hand section (<!-- hand:begin NAME --> … <!-- hand:end NAME -->), delete it and rerun; nothing was written", line, clip(old), clip(new), digestStale(field))
}

// guardDigest decides whether regenerating the existing skill would lose text a person wrote.
//   - the file holds no digest: it predates the guard; refuse and name the stamp command.
//   - the digest over the file's generated text no longer matches the stored one: a person edited
//     generated text; refuse by name, naming the first differing line against the regeneration where
//     it can be told, and what to do.
//   - equal: nothing outside the hand sections was written by a person; regenerate any document
//     change freely, with no line classification at all.
func guardDigest(existing, output []byte) error {
	if strings.TrimSpace(string(existing)) == "" {
		return nil
	}
	stored := digestFieldValue(existing)
	current := digestOf(existing)
	if stored == "" {
		return fmt.Errorf("this skill was generated before the digest guard: no %s field in its front matter, so regenerating it could silently discard text a person wrote outside the hand sections; stamp it once with `openapi-mock skill --digest --spec <spec> --manifest <manifest> --out <skill>` to record the current text as the baseline, then generate again; nothing was written", digestFieldName)
	}
	if stored == current {
		return nil
	}
	if line, old, new := firstDigestDifference(digestLines(existing), digestLines(output)); line >= 0 {
		return digestLostLine(line, old, new, digestFieldName)
	}
	return fmt.Errorf("the existing skill's generated text no longer matches what the inputs generate (%s): a person edited text outside the hand sections; move the text into a hand section, delete it and rerun; nothing was written", digestStale(digestFieldName))
}

// DigestStamp is what `skill --digest` does: it stamps existing only when the file's generated
// lines equal the regeneration's from --spec/--manifest, and refuses otherwise, naming the first
// differing line with the same sentence as the regenerate refusal. A stamp that records a person's
// edit as the baseline would be silently dropped by the next regenerate, so the stamp must refuse
// what a regenerate would refuse.
func DigestStamp(existing []byte, in Input) ([]byte, error) {
	text, err := generatedText(in)
	if err != nil {
		return nil, err
	}
	if line, old, new := FirstDigestDifference(existing, text); line >= 0 {
		return nil, digestLostLine(line, old, new, digestFieldName)
	}
	return StampDigest(existing)
}

// stampDigest writes (or replaces) the saphan.generated-digest field of a generated skill in the
// front matter. digestOf is taken over the text passed in, so the placeholder line written by
// frontMatter must be present (Generate guarantees it). Line endings are normalised to LF like
// digestLines and digestFieldValue, so a CRLF file keeps the same bound: the closing "---" of the
// front matter (lines 1..the closing "---") and the existing-field search both see LF lines. A
// line spelled like the field that a person wrote into a hand section below is never the field to
// replace, so stamping a file from before the guard never overwrites a hand-section line. When the
// field is absent it is inserted at the front-matter close, as before.
func stampDigest(text []byte, digest string) ([]byte, error) {
	line := "  " + digestFieldName + ": sha256:" + digest
	t := strings.Split(strings.ReplaceAll(string(text), "\r\n", "\n"), "\n")
	// the closing "---" of the front matter: the first one after the opening line at position 0
	close := frontMatterClose(t)
	if close < 0 {
		return nil, fmt.Errorf("the generated skill has no front matter to stamp the digest into; nothing was written")
	}
	for i := 1; i < close; i++ {
		if strings.HasPrefix(t[i], "  "+digestFieldName+":") {
			t[i] = line
			return []byte(strings.Join(t, "\n")), nil
		}
	}
	t = append(t, "")
	copy(t[close+1:], t[close:])
	t[close] = line
	return []byte(strings.Join(t, "\n")), nil
}

// StampDigest is the one-time migration step for skills that predate the digest guard: it records
// the skill's current generated text (outside the hand sections) as the baseline, so later
// regenerations can tell person-written edits from generated text. It refuses a skill whose hand
// sections the generator cannot read exactly.
func StampDigest(existing []byte) ([]byte, error) {
	if _, err := extractHand(existing); err != nil {
		return nil, err
	}
	return stampDigest(existing, digestOf(existing))
}
