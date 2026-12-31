package skillgen

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/saphan-ai/mock-studio/mocks/openapi/internal/oas"
)

// describe renders the rules of a schema in a short phrase: "integer, 1 to 100", "string, one of a, b".
func describe(doc *oas.Document, node any) string {
	m, ok := doc.Deref(node).(map[string]any)
	if !ok {
		return "any value"
	}
	var parts []string
	switch t := m["type"].(type) {
	case string:
		parts = append(parts, t)
	case []any:
		var ts []string
		for _, x := range t {
			if s, ok := x.(string); ok {
				ts = append(ts, s)
			}
		}
		parts = append(parts, strings.Join(ts, " or "))
	default:
		switch {
		case m["properties"] != nil:
			parts = append(parts, "object")
		case m["items"] != nil:
			parts = append(parts, "array")
		case m["oneOf"] != nil:
			parts = append(parts, fmt.Sprintf("one of %d shapes", len(m["oneOf"].([]any))))
		case m["anyOf"] != nil:
			parts = append(parts, fmt.Sprintf("any of %d shapes", len(m["anyOf"].([]any))))
		case m["allOf"] != nil:
			parts = append(parts, "all of several shapes")
		}
	}
	if f, ok := m["format"].(string); ok {
		parts = append(parts, f)
	}
	if enum, ok := m["enum"].([]any); ok {
		var vs []string
		for _, v := range enum {
			vs = append(vs, scalarText(v))
		}
		parts = append(parts, "one of "+strings.Join(vs, ", "))
	}
	if c, ok := m["const"]; ok {
		parts = append(parts, "always "+scalarText(c))
	}
	lo, hasLo := num(m["minimum"])
	hi, hasHi := num(m["maximum"])
	switch {
	case hasLo && hasHi:
		parts = append(parts, fmt.Sprintf("%s to %s", fmtNum(lo), fmtNum(hi)))
	case hasLo:
		parts = append(parts, "at least "+fmtNum(lo))
	case hasHi:
		parts = append(parts, "at most "+fmtNum(hi))
	}
	minL, hasMinL := num(m["minLength"])
	maxL, hasMaxL := num(m["maxLength"])
	switch {
	case hasMinL && hasMaxL:
		parts = append(parts, fmt.Sprintf("%s to %s characters", fmtNum(minL), fmtNum(maxL)))
	case hasMinL:
		parts = append(parts, "at least "+fmtNum(minL)+" characters")
	case hasMaxL:
		parts = append(parts, "at most "+fmtNum(maxL)+" characters")
	}
	if p, ok := m["pattern"].(string); ok {
		parts = append(parts, "matching `"+p+"`")
	}
	if items, ok := m["items"]; ok {
		parts = append(parts, "of "+describe(doc, items))
	}
	if len(parts) == 0 {
		return "any value"
	}
	return strings.Join(parts, ", ")
}

func scalarText(v any) string {
	switch x := v.(type) {
	case string:
		return "`" + x + "`"
	case float64:
		return fmtNum(x)
	case bool:
		return strconv.FormatBool(x)
	case nil:
		return "null"
	}
	return "a value"
}

func num(v any) (float64, bool) {
	f, ok := v.(float64)
	return f, ok
}

func fmtNum(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// property is one field of an object schema.
type property struct {
	Name     string
	Required bool
	Text     string
}

// properties lists the fields of an object schema, required ones first by document order of
// "required", then the rest by name, so the order never depends on map iteration.
func properties(doc *oas.Document, node any) (props []property, extraAllowed bool) {
	m, ok := doc.Deref(node).(map[string]any)
	if !ok {
		return nil, true
	}
	req := map[string]bool{}
	var order []string
	if rs, ok := m["required"].([]any); ok {
		for _, r := range rs {
			if s, ok := r.(string); ok && !req[s] {
				req[s] = true
				order = append(order, s)
			}
		}
	}
	ps, _ := m["properties"].(map[string]any)
	var rest []string
	for name := range ps {
		if !req[name] {
			rest = append(rest, name)
		}
	}
	sort.Strings(rest)
	for _, name := range append(order, rest...) {
		text := "any value"
		if p, ok := ps[name]; ok {
			text = describe(doc, p)
		}
		props = append(props, property{Name: name, Required: req[name], Text: text})
	}
	extraAllowed = m["additionalProperties"] != false
	return props, extraAllowed
}

// hasPattern reports whether a schema (or anything inside it) carries a pattern: the mock checks a
// pattern but never generates a value from one, so an example built from such a schema may be refused.
func hasPattern(doc *oas.Document, n any, depth int) bool {
	if depth > 12 {
		return true // a schema this deep (or a reference cycle) is not one to build an example from
	}
	switch x := doc.Deref(n).(type) {
	case map[string]any:
		if _, ok := x["pattern"]; ok {
			return true
		}
		for _, v := range x {
			if hasPattern(doc, v, depth+1) {
				return true
			}
		}
	case []any:
		for _, v := range x {
			if hasPattern(doc, v, depth+1) {
				return true
			}
		}
	}
	return false
}
