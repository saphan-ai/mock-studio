// Package skillcheck refuses a mock's SKILL.md that tells an agent something its mock does not do.
//
// The rules it enforces are in spec/SKILL_RULES_V1.md. A skill is read as data: nothing in it is
// obeyed except the fenced blocks the skill itself marks as worked examples, and those are run
// against the mock the skill's own serve block starts.
package skillcheck

import (
	"fmt"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Block is one fenced code block of a skill.
type Block struct {
	Line   int    // 1-based line of the opening fence
	Info   string // the fence's info string, e.g. "sh" or "output"
	Text   string // the content between the fences, without the final newline
	Marker *Marker
}

// Marker is the `<!-- example … -->` comment on the line directly above a fence.
type Marker struct {
	Line     int
	Serve    bool
	Name     string
	FromSkil bool // from=skill: the directory of SKILL.md; default is the repository root
	Ports    []int
	Requires []string
	Output   *Block // the `output` fence that follows the example, if any
}

// Table is one Markdown table outside any fence.
type Table struct {
	Line   int
	Header []string
	Rows   []Row
}

// Row is one table row; Cells[0] is the first cell.
type Row struct {
	Line  int
	Cells []string
}

// Skill is the parsed SKILL.md.
type Skill struct {
	Path        string
	Front       map[string]any
	FrontLine   int // line of the closing --- of the front matter; 0 when there is none
	FrontErr    string
	Blocks      []Block
	Tables      []Table
	Raw         string
	markerProbs []Finding
}

var (
	markerRe = regexp.MustCompile(`^<!--\s*example\s+(.*?)\s*-->\s*$`)
	nameRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	fenceRe  = regexp.MustCompile("^(```+|~~~+)\\s*(\\S*)\\s*$")
)

// Parse reads a skill. It never fails: a front matter that cannot be read is recorded in FrontErr and
// reported by the rules, so the other rules still run.
func Parse(path, raw string) *Skill {
	s := &Skill{Path: path, Raw: raw}
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	start := 0
	if len(lines) > 0 && strings.TrimRight(lines[0], " \t") == "---" {
		end := -1
		for i := 1; i < len(lines); i++ {
			if strings.TrimRight(lines[i], " \t") == "---" {
				end = i
				break
			}
		}
		if end < 0 {
			s.FrontErr = "the front matter opens with --- and is never closed"
		} else {
			s.FrontLine = end + 1
			var front map[string]any
			if err := yaml.Unmarshal([]byte(strings.Join(lines[1:end], "\n")), &front); err != nil {
				s.FrontErr = "the front matter is not YAML: " + firstLine(err.Error())
			} else {
				s.Front = front
			}
			start = end + 1
		}
	} else {
		s.FrontErr = "the file does not start with a front matter block (---)"
	}
	s.scan(lines, start)
	return s
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// scan finds the fenced blocks, their markers and the tables.
func (s *Skill) scan(lines []string, start int) {
	for i := start; i < len(lines); i++ {
		line := lines[i]
		if m := fenceRe.FindStringSubmatch(line); m != nil && !strings.Contains(strings.TrimLeft(line, "`~"), "`") {
			fence, info := m[1], m[2]
			j := i + 1
			var body []string
			for ; j < len(lines); j++ {
				if t := strings.TrimRight(lines[j], " \t"); strings.HasPrefix(t, fence[:3]) && strings.Trim(t, fence[:1]) == "" && len(t) >= len(fence) {
					break
				}
				body = append(body, lines[j])
			}
			b := Block{Line: i + 1, Info: info, Text: strings.Join(body, "\n")}
			if i > 0 {
				if mk := markerRe.FindStringSubmatch(lines[i-1]); mk != nil {
					b.Marker = s.parseMarker(i, mk[1])
				}
			}
			s.Blocks = append(s.Blocks, b)
			i = j
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), "|") && i+1 < len(lines) && isSeparator(lines[i+1]) {
			t := Table{Line: i + 1, Header: splitRow(line)}
			j := i + 2
			for ; j < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[j]), "|"); j++ {
				t.Rows = append(t.Rows, Row{Line: j + 1, Cells: splitRow(lines[j])})
			}
			s.Tables = append(s.Tables, t)
			i = j - 1
		}
	}
	s.attachOutputs()
}

func isSeparator(line string) bool {
	t := strings.TrimSpace(line)
	if !strings.HasPrefix(t, "|") || !strings.Contains(t, "-") {
		return false
	}
	return strings.Trim(t, "|-: \t") == ""
}

// splitRow splits a table row into trimmed cells. A pipe inside a code span (`a|b`) does not split.
func splitRow(line string) []string {
	t := strings.TrimSpace(line)
	t = strings.TrimPrefix(t, "|")
	t = strings.TrimSuffix(t, "|")
	var cells []string
	var cur strings.Builder
	inCode := false
	for i := 0; i < len(t); i++ {
		c := t[i]
		switch {
		case c == '\\' && i+1 < len(t) && t[i+1] == '|':
			cur.WriteByte('|')
			i++
		case c == '`':
			inCode = !inCode
			cur.WriteByte(c)
		case c == '|' && !inCode:
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	return append(cells, strings.TrimSpace(cur.String()))
}

// parseMarker reads the attributes after `example`. A malformed marker is recorded as a finding and the
// block it sits on is then not run.
func (s *Skill) parseMarker(fenceIdx int, attrs string) *Marker {
	line := fenceIdx // the marker is on the line above the fence: 1-based index fenceIdx
	m := &Marker{Line: line}
	fields := strings.Fields(attrs)
	bad := func(format string, a ...any) *Marker {
		s.markerProbs = append(s.markerProbs, Finding{Code: CodeMarkerInvalid, Line: line, Message: fmt.Sprintf(format, a...)})
		return nil
	}
	if len(fields) == 0 {
		return bad("the example marker has no name; write <!-- example serve --> or <!-- example <name> -->")
	}
	if fields[0] == "serve" {
		m.Serve = true
	} else {
		if !nameRe.MatchString(fields[0]) {
			return bad("the example name %q is not lower-case words joined by hyphens", fields[0])
		}
		m.Name = fields[0]
	}
	for _, f := range fields[1:] {
		key, val, ok := strings.Cut(f, "=")
		if !ok {
			return bad("the example attribute %q is not key=value", f)
		}
		switch key {
		case "from":
			switch val {
			case "skill":
				m.FromSkil = true
			case "repo":
			default:
				return bad("from=%s is not understood; use from=repo (the default) or from=skill", val)
			}
		case "ports":
			for _, p := range strings.Split(val, ",") {
				var n int
				if _, err := fmt.Sscanf(p, "%d", &n); err != nil || n < 1 || n > 65535 || fmt.Sprint(n) != p {
					return bad("ports=%s: %q is not a port number", val, p)
				}
				m.Ports = append(m.Ports, n)
			}
		case "requires":
			m.Requires = strings.Split(val, ",")
		default:
			return bad("the example attribute %q is not understood; the attributes are from, ports and requires", key)
		}
	}
	return m
}

// attachOutputs pairs each `output` fence with the example fence just before it.
func (s *Skill) attachOutputs() {
	for i := range s.Blocks {
		b := &s.Blocks[i]
		if b.Info != "output" {
			continue
		}
		if i == 0 || s.Blocks[i-1].Marker == nil || s.Blocks[i-1].Marker.Output != nil || s.Blocks[i-1].Marker.Serve ||
			!onlyBlankBetween(s.Raw, s.Blocks[i-1], *b) {
			s.markerProbs = append(s.markerProbs, Finding{Code: CodeMarkerInvalid, Line: b.Line,
				Message: "an output block must follow a marked example (not the serve block) with only blank lines between them"})
			continue
		}
		s.Blocks[i-1].Marker.Output = b
	}
}

// onlyBlankBetween reports whether nothing but blank lines lies between the end of block a and the start of b.
func onlyBlankBetween(raw string, a, b Block) bool {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	endA := a.Line + len(strings.Split(a.Text, "\n")) + 1 // the line of a's closing fence, 1-based
	if a.Text == "" {
		endA = a.Line + 1
	}
	for l := endA + 1; l < b.Line; l++ {
		if strings.TrimSpace(lines[l-1]) != "" {
			return false
		}
	}
	return true
}
