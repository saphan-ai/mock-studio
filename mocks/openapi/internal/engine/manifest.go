// Package engine is the mock: the control surface of the mock adapter specification, one HTTP listener per
// scope, and the events, settings and refusals around them. It serves whatever an oas.Document declares.
package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/saphan-ai/mock-studio/mocks/openapi/internal/oas"
)

// Contract is the mock adapter version this engine implements.
const Contract = "mocks.adapter/v1"

// EngineVersion identifies the engine in the manifest's version.
const EngineVersion = "0.1.0"

// Names of the settings every generated mock declares.
const (
	SettingStatusCode = "status_code"
	SettingDelayMS    = "delay_ms"
	SettingFailRate   = "fail_rate"
	// OperationStatusPrefix starts the name of each per-operation status setting.
	OperationStatusPrefix = "operation_status."
	// OperationExamplePrefix starts the name of each per-operation example setting.
	OperationExamplePrefix = "operation_example."
	// ExampleReset is the value of an example setting that answers with the first example; no example may use it as a key.
	ExampleReset = "reset"
)

// Bounds of the settings; each one is declared as a minimum or maximum in the manifest.
const (
	MinStatus      = 0
	MaxStatus      = 599
	MinForceStatus = 200 // statuses below this cannot be forced: a 1xx is not a final answer
	MaxDelayMS     = 60000
	FaultStatus    = 503 // what fail_rate answers
	maxVersionLen  = 64
	maxDescription = 512
	maxFieldName   = 63
)

var (
	namePattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)
	fieldNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,62}$`)
	controlPattern   = regexp.MustCompile(`^https?://[^\s/?#]+$`)
	camelBoundary    = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	notFieldChars    = regexp.MustCompile(`[^a-z0-9_.-]+`)
)

// Manifest is the mocks.manifest.json document (spec §2).
type Manifest struct {
	Contract    string        `json:"contract"`
	Name        string        `json:"name"`
	Version     string        `json:"version"`
	Description string        `json:"description,omitempty"`
	Protocols   []string      `json:"protocols"`
	Control     ControlRef    `json:"control"`
	Settings    []SettingDecl `json:"settings"`
	SafeFields  []string      `json:"safe_fields"`
	Conformance Conformance   `json:"conformance"`
}

// ControlRef locates the control endpoint.
type ControlRef struct {
	URL string `json:"url"`
}

// SettingDecl declares one setting (spec §2.1).
type SettingDecl struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Type        string   `json:"type"`
	Default     any      `json:"default"`
	Allowed     []any    `json:"allowed,omitempty"`
	Minimum     *float64 `json:"minimum,omitempty"`
	Maximum     *float64 `json:"maximum,omitempty"`
	Scope       string   `json:"scope"`
	Effect      *Effect  `json:"effect,omitempty"`
}

// Effect is the conformance hint of a setting.
type Effect struct {
	Protocol string       `json:"protocol"`
	Value    any          `json:"value"`
	Expect   EffectExpect `json:"expect"`
}

// EffectExpect is what the probe shows once the effect value is set.
type EffectExpect struct {
	HTTPStatus int `json:"http_status"`
}

// Conformance tells the suite how to exercise a listener (spec §2.2).
type Conformance struct {
	Probe ProbeSet `json:"probe"`
}

// ProbeSet holds the probe per protocol; this engine serves HTTP only.
type ProbeSet struct {
	HTTP ProbeHTTP `json:"http"`
}

// ProbeHTTP is one harmless request of the document's own API.
type ProbeHTTP struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Body   string `json:"body,omitempty"`
}

// Config is everything a mock is told at start.
type Config struct {
	Name       string
	ControlURL string   // the base URL the manifest advertises for the control endpoint
	SafeFields []string // payload fields that may be exported in clear; empty by default
}

// Validate refuses a configuration the manifest could not carry.
func (c Config) Validate() error {
	if !namePattern.MatchString(c.Name) {
		return fmt.Errorf("the mock name %q does not match %s", c.Name, namePattern)
	}
	if !controlPattern.MatchString(c.ControlURL) {
		return fmt.Errorf("the control URL %q is not a scheme, host and port with no path (for example http://127.0.0.1:9100)", c.ControlURL)
	}
	seen := map[string]bool{}
	for _, f := range c.SafeFields {
		switch {
		case !fieldNamePattern.MatchString(f):
			return fmt.Errorf("the safe field %q does not match %s", f, fieldNamePattern)
		case IsSecretName(f):
			return fmt.Errorf("the safe field %q is named like a credential; a credential is never exported in clear", f)
		case seen[f]:
			return fmt.Errorf("the safe field %q is given twice", f)
		}
		seen[f] = true
	}
	return nil
}

// settingName turns an operationId into the setting that overrides its status.
func settingName(id string, taken map[string]bool) string {
	return operationSettingName(OperationStatusPrefix, id, taken)
}

// operationSettingName turns an operationId into a setting name under the prefix, unique among the taken names.
func operationSettingName(prefix, id string, taken map[string]bool) string {
	s := strings.ToLower(camelBoundary.ReplaceAllString(id, "${1}_${2}"))
	s = strings.Trim(notFieldChars.ReplaceAllString(s, "_"), "_.-")
	if s == "" {
		s = "operation"
	}
	room := maxFieldName - len(prefix) - 4 // leaves room for a numeric suffix
	if len(s) > room {
		s = s[:room]
	}
	name := prefix + s
	for n := 2; taken[name]; n++ {
		name = fmt.Sprintf("%s%s_%d", prefix, s, n)
	}
	taken[name] = true
	return name
}

// exampleDecl declares the setting that picks one of an operation's named examples. The value reset, which is also the
// default, answers with the first one as the document's own order of names gives it.
func exampleDecl(name string, op *oas.Operation, keys []string) SettingDecl {
	allowed := make([]any, 0, len(keys)+1)
	allowed = append(allowed, ExampleReset)
	for _, k := range keys {
		allowed = append(allowed, k)
	}
	desc := fmt.Sprintf("Answer %s %s (operationId %s) with the named example set here instead of the first; %s answers as the document does. Examples: %s.",
		op.Method, op.Template, op.ID, ExampleReset, strings.Join(keys, ", "))
	return SettingDecl{
		Name: name, Type: "string", Default: ExampleReset, Allowed: allowed, Scope: "run",
		Description: truncateRunes(desc, maxDescription),
	}
}

// truncateRunes cuts s to at most n bytes without splitting a character.
func truncateRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func ptr(f float64) *float64 { return &f }

// appendScenarios adds each boolean scenario the document declares. The name has to be free:
// the generated settings already occupy status_code, delay_ms and fail_rate, and the operation_status. and
// operation_example. prefixes are reserved for the settings generated from the document's operations.
func appendScenarios(m *Manifest, doc *oas.Document, probeOp *oas.Operation, taken map[string]bool) error {
	for _, sc := range doc.Scenarios {
		if !fieldNamePattern.MatchString(sc.Name) || taken[sc.Name] ||
			strings.HasPrefix(sc.Name, OperationStatusPrefix) || strings.HasPrefix(sc.Name, OperationExamplePrefix) {
			return fmt.Errorf("the scenario setting %q is not a free setting name matching %s", sc.Name, fieldNamePattern)
		}
		taken[sc.Name] = true
		desc := sc.Description
		if desc == "" {
			desc = fmt.Sprintf("When on, the named operations answer %d, the status the document declares for this setting.", sc.Status)
		}
		decl := SettingDecl{
			Name: sc.Name, Description: truncate(desc, maxDescription), Type: "boolean", Default: false, Scope: "run",
		}
		for _, id := range sc.Operations {
			if id == probeOp.ID {
				decl.Effect = &Effect{Protocol: "http", Value: true, Expect: EffectExpect{HTTPStatus: sc.Status}}
				break
			}
		}
		m.Settings = append(m.Settings, decl)
	}
	return nil
}

// BuildManifest derives the manifest a mock serves from the document and the configuration. The same inputs give the
// same bytes, so `manifest` and the served manifest are one document.
func BuildManifest(doc *oas.Document, cfg Config) (*Manifest, map[string]string, map[string]string, error) {
	if err := cfg.Validate(); err != nil {
		return nil, nil, nil, err
	}
	probe, probeOp, err := buildProbe(doc)
	if err != nil {
		return nil, nil, nil, err
	}
	version := doc.Version
	if version == "" {
		version = "0.0.0"
	}
	suffix := "+openapi-mock." + EngineVersion
	if len(version)+len(suffix) > maxVersionLen {
		version = version[:maxVersionLen-len(suffix)]
	}
	m := &Manifest{
		Contract:    Contract,
		Name:        cfg.Name,
		Version:     version + suffix,
		Description: truncate(strings.TrimSpace(doc.Title+" (mock served from its OpenAPI document)"), maxDescription),
		Protocols:   []string{"http"},
		Control:     ControlRef{URL: cfg.ControlURL},
		SafeFields:  append([]string{}, cfg.SafeFields...),
		Conformance: Conformance{Probe: ProbeSet{HTTP: probe}},
	}
	forced503 := &Effect{Protocol: "http", Value: float64(FaultStatus), Expect: EffectExpect{HTTPStatus: FaultStatus}}
	m.Settings = []SettingDecl{
		{
			Name: SettingStatusCode, Type: "integer", Default: float64(0), Minimum: ptr(MinStatus), Maximum: ptr(MaxStatus), Scope: "run",
			Description: "Answer every call that reaches an operation with this HTTP status; 0 turns it off. Values from 1 to 199 are not final statuses and act as 0.",
			Effect:      forced503,
		},
		{
			Name: SettingDelayMS, Type: "integer", Default: float64(0), Minimum: ptr(0), Maximum: ptr(MaxDelayMS), Scope: "run",
			Description: "Wait this many milliseconds before answering any call; 0 turns it off.",
		},
		{
			Name: SettingFailRate, Type: "number", Default: float64(0), Minimum: ptr(0), Maximum: ptr(1), Scope: "run",
			Description: "The share of calls, from 0 to 1, answered 503 and recorded as fault.injected; 0 turns it off.",
			Effect:      &Effect{Protocol: "http", Value: float64(1), Expect: EffectExpect{HTTPStatus: FaultStatus}},
		},
	}
	names := map[string]string{}        // operationId → status setting name
	exampleNames := map[string]string{} // operationId → example setting name, for operations with named examples
	taken := map[string]bool{SettingStatusCode: true, SettingDelayMS: true, SettingFailRate: true}
	if err := appendScenarios(m, doc, probeOp, taken); err != nil {
		return nil, nil, nil, err
	}
	for _, op := range doc.Ops {
		name := settingName(op.ID, taken)
		names[op.ID] = name
		decl := SettingDecl{
			Name: name, Type: "integer", Default: float64(0), Minimum: ptr(MinStatus), Maximum: ptr(MaxStatus), Scope: "run",
			Description: fmt.Sprintf("Answer %s %s (operationId %s) with this HTTP status; 0 turns it off. It wins over %s.", op.Method, op.Template, op.ID, SettingStatusCode),
		}
		if op == probeOp {
			decl.Effect = forced503
		}
		m.Settings = append(m.Settings, decl)
		keys := op.ExampleKeys()
		if len(keys) == 0 {
			continue
		}
		for _, k := range keys {
			if k == "" {
				return nil, nil, nil, fmt.Errorf("operation %s has an example with an empty name; an empty value is not one the control API accepts, so such an example could never be chosen; give the example a name", op.ID)
			}
			if k == ExampleReset {
				return nil, nil, nil, fmt.Errorf("operation %s has an example named %q; that name is reserved for the setting value that returns to the first example, so rename the example", op.ID, ExampleReset)
			}
		}
		exampleName := operationSettingName(OperationExamplePrefix, op.ID, taken)
		exampleNames[op.ID] = exampleName
		m.Settings = append(m.Settings, exampleDecl(exampleName, op, keys))
	}
	return m, names, exampleNames, nil
}

// JSON renders the manifest as the bytes of mocks.manifest.json.
func (m *Manifest) JSON() []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		panic(err) // the manifest holds only strings, numbers and slices; encoding cannot fail
	}
	return buf.Bytes()
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// decl finds a declared setting by name.
func (m *Manifest) decl(name string) (SettingDecl, bool) {
	for _, s := range m.Settings {
		if s.Name == name {
			return s, true
		}
	}
	return SettingDecl{}, false
}

// ErrNoProbe is returned when a document offers nothing the suite can probe.
var ErrNoProbe = errors.New("the document declares no operation the suite can probe with GET, POST, PUT or DELETE")
