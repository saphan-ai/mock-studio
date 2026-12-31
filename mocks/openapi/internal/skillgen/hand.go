package skillgen

import (
	"fmt"
	"regexp"
	"strings"
)

// A hand-written part of a generated SKILL.md sits between two marker lines:
//
//	<!-- hand:begin flows -->
//	…text a person wrote…
//	<!-- hand:end flows -->
//
// The generator copies what is between the markers byte for byte and never edits it. Everything
// outside the markers is rewritten from the OpenAPI document and the manifest. The exact marker
// lines are the only marker shapes the generator knows; nothing else is classified by line shape.
// Whether a person wrote generated text is settled by the digest guard (digest.go), not by
// reading the spelling of lines.

// HandSections are the hand-written parts a skill has, in file order.
var HandSections = []string{"flows", "pitfalls"}

var (
	markerRe = regexp.MustCompile(`^<!-- hand:(begin|end) ([a-z0-9-]+) -->$`)
	endFmt   = "<!-- hand:end %s -->"
)

// neutral keeps a line of document text that renders into prose from being read back as a marker: a line
// that is exactly a marker has its comment opener written as `&lt;!--`, which a reader of the skill sees as
// the same characters. Text the skill executes or compares (a worked call, an output) is never passed here.
func neutral(s string) string {
	if !strings.Contains(s, "<!--") {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if markerRe.MatchString(l) {
			lines[i] = "&lt;" + l[1:]
		}
	}
	return strings.Join(lines, "\n")
}

// clip bounds a line quoted in a refusal.
func clip(s string) string {
	if len(s) > 160 {
		return s[:160] + "…"
	}
	return s
}

// extractHand returns the text between the markers of each hand section of an existing skill. The
// file's CRLF line ends are read as LF. Only a line that is exactly a marker is one: every other line is
// text, kept when it sits inside a section. A marker the generator does not know, an unclosed or a
// duplicated section is an error naming the line. A section whose markers are absent is not an error here:
// the digest guard compares what the file holds with what would be written.
func extractHand(existing []byte) (map[string]string, error) {
	out := map[string]string{}
	known := map[string]bool{}
	for _, n := range HandSections {
		known[n] = true
	}
	var open string
	var openLine int
	var inner strings.Builder
	text := strings.ReplaceAll(string(existing), "\r\n", "\n")
	if strings.Contains(text, "\r") {
		// a marker is only read at the start of a line, and a lone CR does not start one for this reader
		return nil, fmt.Errorf("the existing skill has a carriage return that is not part of a CRLF line end (near %q), so its lines cannot be told apart and a hand-written section could be lost; convert the line ends to LF, then generate again; nothing was written", clip(text[max(strings.IndexByte(text, '\r')-40, 0):]))
	}
	for i, line := range strings.Split(text, "\n") {
		at := i + 1
		m := markerRe.FindStringSubmatch(line)
		if m == nil {
			if open != "" {
				inner.WriteString(line + "\n")
			}
			continue
		}
		kind, name := m[1], m[2]
		if !known[name] {
			return nil, fmt.Errorf("line %d: the existing skill has a hand-written section %q that this generator does not know (it knows %s); the text would be lost, so nothing was written", at, name, strings.Join(HandSections, ", "))
		}
		if kind == "begin" {
			if open != "" {
				return nil, fmt.Errorf("line %d: the hand-written section %q begins before %q (line %d) is closed; nothing was written", at, name, open, openLine)
			}
			if _, dup := out[name]; dup {
				return nil, fmt.Errorf("line %d: the existing skill has the hand-written section %q twice; nothing was written", at, name)
			}
			open, openLine = name, at
			inner.Reset()
			continue
		}
		if open != name {
			return nil, fmt.Errorf("line %d: the end marker of the hand-written section %q has no begin marker before it; nothing was written", at, name)
		}
		out[name] = inner.String()
		open = ""
	}
	if open != "" {
		return nil, fmt.Errorf("line %d: the hand-written section %q is never closed (no %q line); nothing was written", openLine, open, fmt.Sprintf(endFmt, open))
	}
	return out, nil
}

// defaultHand is the text a section starts with when the skill has none yet.
func defaultHand(name string) string {
	switch name {
	case "flows":
		return "## Flows\n\nTODO: write the flows an agent runs against this API, one worked example each. The generator never edits this section.\n"
	default:
		return "## Pitfalls\n\nTODO: write what an agent gets wrong with this API. The generator never edits this section.\n"
	}
}
