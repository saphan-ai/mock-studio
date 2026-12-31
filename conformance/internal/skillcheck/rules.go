package skillcheck

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Refusal codes. They are the public key of a finding: key on the code, never on the sentence.
const (
	CodeFrontMissing     = "front-matter-field-missing"
	CodeFrontWrong       = "front-matter-field-wrong"
	CodeFrontUnreadable  = "front-matter-unreadable"
	CodeSettingNotDecl   = "setting-not-declared"
	CodeOperationNotDecl = "operation-not-declared"
	CodeSettingUndoc     = "setting-undocumented"
	CodeMarkerInvalid    = "example-marker-invalid"
	CodeServeMissing     = "example-serve-missing"
	CodeServeFailed      = "example-serve-failed"
	CodeExampleFailed    = "example-failed"
	CodeOutputMismatch   = "example-output-mismatch"
	CodeExampleUnrun     = "example-unrun"

	CodeTmpdirWithoutDefault = "example-tmpdir-without-default"
)

// Finding is one refusal (or UNRUN) of a skill.
type Finding struct {
	Code    string
	Line    int    // line in SKILL.md, 0 when the finding is about the file
	Subject string // the field, setting, operation or example the finding names
	Message string // first sentence: what was measured, what is refused, what to do next
	Unrun   bool   // an UNRUN is not a refusal and is not a pass: it exits with its own code
}

// Manifest is the part of mocks.manifest.json the skill rules read.
type Manifest struct {
	Contract string `json:"contract"`
	Name     string `json:"name"`
	Control  struct {
		URL string `json:"url"`
	} `json:"control"`
	Settings []struct {
		Name string `json:"name"`
	} `json:"settings"`
	// Operations is the optional x-operations extension: operation names a manifest declares beyond the
	// operation_status.<id> settings an OpenAPI-built mock carries.
	Operations []string `json:"x-operations"`
}

// LoadManifest reads a manifest file.
func LoadManifest(path string) (*Manifest, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("%s is not a JSON manifest: %v", path, err)
	}
	return &m, nil
}

// ControlPort is the port of control.url, or 0.
func (m *Manifest) ControlPort() int {
	u, err := url.Parse(m.Control.URL)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(u.Port())
	return n
}

func (m *Manifest) hasSetting(name string) bool {
	for _, s := range m.Settings {
		if s.Name == name {
			return true
		}
	}
	return false
}

// hasSettingFamily reports whether a declared setting begins with prefix (the part of a template name before "<").
func (m *Manifest) hasSettingFamily(prefix string) bool {
	for _, s := range m.Settings {
		if strings.HasPrefix(s.Name, prefix) {
			return true
		}
	}
	return false
}

// declaresOperation reports whether the manifest declares the operation: an x-operations entry, or
// an operation_status.<snake_case id> setting.
func (m *Manifest) declaresOperation(id string) bool {
	for _, o := range m.Operations {
		if o == id {
			return true
		}
	}
	return m.hasSetting("operation_status." + Snake(id))
}

var camelBreak = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// Snake turns an operationId into the snake_case the openapi mock names its operation_status settings by.
func Snake(id string) string {
	id = camelBreak.ReplaceAllString(id, "${1}_${2}")
	var b strings.Builder
	for _, r := range strings.ToLower(id) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

var (
	skillNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)
	codeSpanRe  = regexp.MustCompile("`([^`]+)`")
)

// Licence every skill in this repository carries.
const Licence = "Apache-2.0"

// frontMatterFindings applies rule (a).
func frontMatterFindings(s *Skill, m *Manifest) []Finding {
	if s.FrontErr != "" {
		return []Finding{{Code: CodeFrontUnreadable, Line: 1, Message: s.FrontErr + "; start the file with a --- front matter block of name, description, license and metadata."}}
	}
	var out []Finding
	missing := func(field, hint string) {
		out = append(out, Finding{Code: CodeFrontMissing, Line: 1, Subject: field,
			Message: fmt.Sprintf("The front matter has no %q field and the skill is refused; add it (%s).", field, hint)})
	}
	wrong := func(field, why string) {
		out = append(out, Finding{Code: CodeFrontWrong, Line: 1, Subject: field,
			Message: fmt.Sprintf("The front matter field %q is wrong and the skill is refused: %s.", field, why)})
	}
	notString := map[string]bool{} // fields already refused as not a string
	str := func(field string) (string, bool) {
		v, ok := s.Front[field]
		if !ok || v == nil {
			return "", false
		}
		t, isStr := v.(string)
		if !isStr {
			wrong(field, "it must be a string")
			notString[field] = true
			return "", true
		}
		return t, true
	}
	if v, ok := str("name"); !ok {
		missing("name", "lower-case words joined by hyphens, 2 to 63 characters")
	} else if !notString["name"] && !skillNameRe.MatchString(v) {
		wrong("name", fmt.Sprintf("%q is not lower-case words joined by hyphens, 2 to 63 characters", v))
	}
	if v, ok := str("description"); !ok {
		missing("description", "one paragraph that says what the mock is for and when to use it")
	} else if strings.TrimSpace(v) == "" {
		wrong("description", "it is empty")
	} else if len(v) > 1024 {
		wrong("description", fmt.Sprintf("it is %d characters; the limit is 1024", len(v)))
	}
	if v, ok := str("license"); !ok {
		missing("license", Licence)
	} else if !notString["license"] && v != Licence {
		wrong("license", fmt.Sprintf("it is %q and every skill of this repository is %s", v, Licence))
	}
	raw, ok := s.Front["metadata"]
	if !ok || raw == nil {
		missing("metadata", "a mapping with saphan.origin")
		return out
	}
	meta, isMap := raw.(map[string]any)
	if !isMap {
		wrong("metadata", "it must be a mapping")
		return out
	}
	if o, ok := meta["saphan.origin"].(string); !ok || strings.TrimSpace(o) == "" {
		if _, present := meta["saphan.origin"]; present {
			wrong("metadata.saphan.origin", "it must be a non-empty string")
		} else {
			missing("metadata.saphan.origin", "where the skill comes from, e.g. mock-studio/mocks/<mock>")
		}
	}
	if m != nil {
		for _, key := range []string{"saphan.contract", "mock.contract"} {
			if v, ok := meta[key]; ok && fmt.Sprint(v) != m.Contract {
				wrong("metadata."+key, fmt.Sprintf("it is %v and the manifest declares %s", v, m.Contract))
			}
		}
		for _, key := range []string{"saphan.mock", "mock.name"} {
			if v, ok := meta[key]; ok && fmt.Sprint(v) != m.Name {
				wrong("metadata."+key, fmt.Sprintf("it is %v and the manifest's name is %s", v, m.Name))
			}
		}
	}
	return out
}

// namesFindings applies rule (b): the settings and operations a skill lists against the manifest.
func namesFindings(s *Skill, m *Manifest) []Finding {
	var out []Finding
	documented := map[string]bool{} // manifest setting -> named in a settings table
	sawSettingsTable := false
	for _, t := range s.Tables {
		if len(t.Header) == 0 {
			continue
		}
		switch strings.ToLower(strings.Trim(t.Header[0], "` ")) {
		case "setting":
			sawSettingsTable = true
			for _, r := range t.Rows {
				for _, name := range spansOf(r.Cells[0]) {
					if prefix, _, tmpl := strings.Cut(name, "<"); tmpl {
						if prefix == "" || (!strings.HasSuffix(prefix, ".") && !strings.HasSuffix(prefix, "_")) {
							out = append(out, Finding{Code: CodeSettingNotDecl, Line: r.Line, Subject: name,
								Message: fmt.Sprintf("The skill names the template %q and the text before its `<` is %q; a template names a family of settings by a non-empty prefix that ends in `.` or `_` (operation_status.<id>), so it would document settings it does not name and the skill is refused; write the prefix or list each setting.", name, prefix)})
							continue
						}
						if !m.hasSettingFamily(prefix) {
							out = append(out, notDeclared(r.Line, name, "setting"))
							continue
						}
						for _, ms := range m.Settings {
							if strings.HasPrefix(ms.Name, prefix) {
								documented[ms.Name] = true
							}
						}
						continue
					}
					if !m.hasSetting(name) {
						out = append(out, notDeclared(r.Line, name, "setting"))
						continue
					}
					documented[name] = true
				}
			}
		case "operation":
			for _, r := range t.Rows {
				for _, name := range spansOf(r.Cells[0]) {
					if !m.declaresOperation(name) {
						out = append(out, Finding{Code: CodeOperationNotDecl, Line: r.Line, Subject: name,
							Message: fmt.Sprintf("The skill names the operation %q and the manifest declares no such operation (no x-operations entry, no setting operation_status.%s), so the skill is refused; remove the row or fix the name.", name, Snake(name))})
					}
				}
			}
		}
	}
	var undoc []string
	for _, ms := range m.Settings {
		if !documented[ms.Name] {
			undoc = append(undoc, ms.Name)
		}
	}
	sort.Strings(undoc)
	for _, name := range undoc {
		why := "add a row for it to a table whose first column is headed `setting`"
		if !sawSettingsTable {
			why = "the skill has no settings table; add one whose first column is headed `setting`"
		}
		out = append(out, Finding{Code: CodeSettingUndoc, Subject: name,
			Message: fmt.Sprintf("The manifest declares the setting %q and the skill never lists it, so the agent cannot learn it and the skill is refused; %s.", name, why)})
	}
	return out
}

// tmpdirRe finds an expansion of TMPDIR; TMPDIRS is another variable.
var tmpdirRe = regexp.MustCompile(`\$(\{[#!]?)?TMPDIR\b`)

// expandsBareTmpdir reports whether text expands TMPDIR in a form other than ${TMPDIR:-<default>}.
func expandsBareTmpdir(text string) bool {
	for _, at := range tmpdirRe.FindAllStringIndex(text, -1) {
		word, ok := strings.CutPrefix(text[at[0]:], "${TMPDIR:-")
		if !ok || word == "" || word[0] == '}' {
			return true
		}
	}
	return false
}

// tmpdirFindings refuses a marked shell block that needs TMPDIR to be set. It reads the text only, so its
// answer is the same in every environment.
func tmpdirFindings(s *Skill) []Finding {
	var out []Finding
	for _, b := range s.Blocks {
		if b.Marker == nil || languages[b.Info] != "sh" || !expandsBareTmpdir(b.Text) {
			continue
		}
		name := b.Marker.Name
		if b.Marker.Serve {
			name = "serve"
		}
		out = append(out, Finding{Code: CodeTmpdirWithoutDefault, Line: b.Line, Subject: name,
			Message: fmt.Sprintf("The example %q (block at line %d) expands TMPDIR without a default and an ordinary login may not set it, so the skill is refused; write ${TMPDIR:-/tmp}.", name, b.Line)})
	}
	return out
}

func notDeclared(line int, name, kind string) Finding {
	return Finding{Code: CodeSettingNotDecl, Line: line, Subject: name,
		Message: fmt.Sprintf("The skill names the %s %q and the manifest declares no such %s, so the skill is refused; remove the row or declare it in the manifest.", kind, name, kind)}
}

// spansOf returns the code spans of a cell, with a trailing parenthesised note removed ("`a` (integer)" is "a").
func spansOf(cell string) []string {
	var out []string
	for _, m := range codeSpanRe.FindAllStringSubmatch(cell, -1) {
		name := strings.TrimSpace(m[1])
		if name != "" {
			out = append(out, name)
		}
	}
	return out
}
