package oas

import (
	"fmt"
	"strings"
)

// ScenarioSetting is a boolean scenario a document declares. It stays off until a caller
// turns it on; the named operations then answer with Status, using the response the
// document declares for that status.
type ScenarioSetting struct {
	Name        string
	Description string
	Status      int
	Operations  []string
}

// readScenarios records x-scenario-settings. A document that omits the field declares none.
func (d *Document) readScenarios(top map[string]any) error {
	raw, ok := top["x-scenario-settings"]
	if !ok || raw == nil {
		return nil
	}
	list, ok := raw.([]any)
	if !ok {
		return fmt.Errorf("/x-scenario-settings must be an array of settings")
	}
	byID := make(map[string]*Operation, len(d.Ops))
	for _, op := range d.Ops {
		byID[op.ID] = op
	}
	seenName := map[string]bool{}
	seenOp := map[string]string{}
	for i, item := range list {
		sc, err := scenarioAt(item, i, byID, seenName, seenOp)
		if err != nil {
			return err
		}
		d.Scenarios = append(d.Scenarios, sc)
	}
	return nil
}

func scenarioAt(item any, index int, byID map[string]*Operation, seenName map[string]bool, seenOp map[string]string) (ScenarioSetting, error) {
	where := fmt.Sprintf("/x-scenario-settings/%d", index)
	m, ok := item.(map[string]any)
	if !ok {
		return ScenarioSetting{}, fmt.Errorf("%s must be an object", where)
	}
	name, _ := m["name"].(string)
	if name == "" {
		return ScenarioSetting{}, fmt.Errorf("%s has no name", where)
	}
	if seenName[name] {
		return ScenarioSetting{}, fmt.Errorf("%s reuses the setting name %q", where, name)
	}
	status, ok := scenarioStatus(m["status"])
	if !ok {
		return ScenarioSetting{}, fmt.Errorf("%s status must be an integer from 400 to 599", where)
	}
	rawOps, ok := m["operations"].([]any)
	if !ok || len(rawOps) == 0 {
		return ScenarioSetting{}, fmt.Errorf("%s operations must name at least one operationId", where)
	}
	ids, err := scenarioOps(where, name, status, rawOps, byID, seenOp)
	if err != nil {
		return ScenarioSetting{}, err
	}
	seenName[name] = true
	desc, _ := m["description"].(string)
	return ScenarioSetting{Name: name, Description: strings.TrimSpace(desc), Status: status, Operations: ids}, nil
}

func scenarioOps(where, name string, status int, raw []any, byID map[string]*Operation, seenOp map[string]string) ([]string, error) {
	ids := make([]string, 0, len(raw))
	for _, item := range raw {
		id, _ := item.(string)
		op := byID[id]
		if id == "" || op == nil {
			return nil, fmt.Errorf("%s names %q, which is not an operationId of this document", where, id)
		}
		if !op.declaresStatus(status) {
			return nil, fmt.Errorf("%s operation %s does not declare status %d", where, id, status)
		}
		if prev := seenOp[id]; prev != "" {
			return nil, fmt.Errorf("%s operation %s is already named by setting %q", where, id, prev)
		}
		seenOp[id] = name
		ids = append(ids, id)
	}
	return ids, nil
}

func scenarioStatus(v any) (int, bool) {
	f, ok := v.(float64)
	if !ok || f != float64(int(f)) {
		return 0, false
	}
	n := int(f)
	if n < 400 || n > 599 {
		return 0, false
	}
	return n, true
}

// declaresStatus reports whether the operation has an exact response for status (not a class, not default).
func (op *Operation) declaresStatus(status int) bool {
	for _, r := range op.Responses {
		if r.Code == status && r.Status != "default" && !strings.HasSuffix(strings.ToUpper(r.Status), "XX") {
			return true
		}
	}
	return false
}
