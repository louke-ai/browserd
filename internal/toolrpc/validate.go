package toolrpc

import (
	"encoding/json"
	"fmt"
	"strings"
)

var validRisks = map[string]bool{
	"L0": true,
	"L1": true,
	"L2": true,
	"L3": true,
}

// ValidateDescriptor verifies that a tool's ToolDescriptor satisfies Louke Tools
// architectural invariants: naming convention, complete JSON Schemas on every action,
// valid risk levels, valid test case action references, and unique config keys.
func ValidateDescriptor(desc ToolDescriptor) error {
	name := strings.TrimSpace(desc.Name)
	if name == "" {
		return fmt.Errorf("tool name is required")
	}
	if !strings.HasPrefix(name, "lok-") {
		return fmt.Errorf("tool name %q must start with \"lok-\"", name)
	}
	if strings.HasPrefix(name, "lok-louke-") {
		return fmt.Errorf("tool name %q must not duplicate \"louke-\" after \"lok-\"", name)
	}
	if strings.TrimSpace(desc.Version) == "" {
		return fmt.Errorf("tool %q version is required", name)
	}
	if len(desc.Actions) == 0 {
		return fmt.Errorf("tool %q must expose at least one action", name)
	}
	for actName, spec := range desc.Actions {
		if strings.TrimSpace(actName) == "" {
			return fmt.Errorf("tool %q contains empty action name", name)
		}
		if !validRisks[strings.TrimSpace(spec.Risk)] {
			return fmt.Errorf("tool %q action %q has invalid risk %q (expected L0|L1|L2|L3)", name, actName, spec.Risk)
		}
		if err := validateJSONSchemaObject(spec.InputSchema, fmt.Sprintf("tool %q action %q input_schema", name, actName)); err != nil {
			return err
		}
		if err := validateJSONSchemaObject(spec.OutputSchema, fmt.Sprintf("tool %q action %q output_schema", name, actName)); err != nil {
			return err
		}
	}
	for i, tc := range desc.TestCases {
		if strings.TrimSpace(tc.Name) == "" {
			return fmt.Errorf("tool %q test_cases[%d] name is required", name, i)
		}
		if _, ok := desc.Actions[tc.Action]; !ok {
			return fmt.Errorf("tool %q test_cases[%d] (%s) references unknown action %q", name, i, tc.Name, tc.Action)
		}
	}
	seenCfg := make(map[string]bool, len(desc.ConfigRequirements))
	for i, cfg := range desc.ConfigRequirements {
		key := strings.TrimSpace(cfg.Key)
		if key == "" {
			return fmt.Errorf("tool %q config_requirements[%d] key is required", name, i)
		}
		if seenCfg[key] {
			return fmt.Errorf("tool %q has duplicate config_requirement key %q", name, key)
		}
		seenCfg[key] = true
		if len(cfg.ValueSchema) > 0 {
			if err := validateJSONSchemaObject(cfg.ValueSchema, fmt.Sprintf("tool %q config %q value_schema", name, key)); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateJSONSchemaObject(raw json.RawMessage, label string) error {
	if len(raw) == 0 {
		return fmt.Errorf("%s is required", label)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return fmt.Errorf("%s is not valid JSON object: %w", label, err)
	}
	if len(obj) == 0 {
		return fmt.Errorf("%s must not be empty object", label)
	}
	return nil
}
