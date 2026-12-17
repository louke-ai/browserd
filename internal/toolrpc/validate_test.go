package toolrpc

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidateDescriptor(t *testing.T) {
	validSchema := json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`)
	base := ToolDescriptor{
		Name:    "lok-sample",
		Version: "1.0.0",
		Actions: map[string]ActionSpec{
			"echo": {
				Title:        "Echo",
				Description:  "Echo input",
				Risk:         "L0",
				InputSchema:  validSchema,
				OutputSchema: validSchema,
			},
		},
		TestCases: []ToolTestCase{
			{Name: "basic", Action: "echo", Input: json.RawMessage(`{"text":"hi"}`)},
		},
		ConfigRequirements: []ConfigRequirement{
			{Key: "LOK_SAMPLE_TOKEN", Secret: true},
		},
	}

	if err := ValidateDescriptor(base); err != nil {
		t.Fatalf("expected valid descriptor, got %v", err)
	}

	badPrefix := base
	badPrefix.Name = "sample"
	if err := ValidateDescriptor(badPrefix); err == nil || !strings.Contains(err.Error(), "lok-") {
		t.Fatalf("expected prefix error, got %v", err)
	}

	dupLouke := base
	dupLouke.Name = "lok-louke-sample"
	if err := ValidateDescriptor(dupLouke); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("expected duplicate louke error, got %v", err)
	}

	badTC := base
	badTC.TestCases = []ToolTestCase{{Name: "missing", Action: "nonexistent"}}
	if err := ValidateDescriptor(badTC); err == nil || !strings.Contains(err.Error(), "unknown action") {
		t.Fatalf("expected unknown action error, got %v", err)
	}

	dupCfg := base
	dupCfg.ConfigRequirements = []ConfigRequirement{{Key: "A"}, {Key: "A"}}
	if err := ValidateDescriptor(dupCfg); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("expected duplicate config key error, got %v", err)
	}
}
