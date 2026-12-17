package toolrpc

import (
	"encoding/json"
	"testing"
)

func TestToolDescriptorSerializesConfigRequirements(t *testing.T) {
	desc := ToolDescriptor{
		I18n: map[string]LocalizedText{"en": {Title: "HTTP client", Description: "Send HTTP requests"}},
		Actions: map[string]ActionSpec{"request": {
			Title: "Request", Description: "Issue a request",
			I18n: map[string]LocalizedText{"en": {Title: "Send request", Description: "Send an HTTP request"}},
		}},
		ConfigRequirements: []ConfigRequirement{{Key: "DATABASE_URL", Required: true, Secret: true, Source: "env", I18n: map[string]LocalizedText{"en": {Title: "Database URL"}}, ValueSchema: json.RawMessage(`{"type":"array"}`), UISchema: json.RawMessage(`{"widget":"schema"}`)}},
	}
	raw, err := json.Marshal(desc)
	if err != nil {
		t.Fatal(err)
	}
	var decoded ToolDescriptor
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.ConfigRequirements) != 1 || decoded.ConfigRequirements[0].Key != "DATABASE_URL" || !decoded.ConfigRequirements[0].Secret || string(decoded.ConfigRequirements[0].ValueSchema) != `{"type":"array"}` || string(decoded.ConfigRequirements[0].UISchema) != `{"widget":"schema"}` {
		t.Fatalf("config requirements were lost: %s", raw)
	}
	if decoded.I18n["en"].Title != "HTTP client" || decoded.Actions["request"].I18n["en"].Title != "Send request" || decoded.ConfigRequirements[0].I18n["en"].Title != "Database URL" {
		t.Fatalf("localized metadata was lost: %s", raw)
	}

	var legacy ToolDescriptor
	if err := json.Unmarshal([]byte(`{"name":"legacy","version":"1.0.0","protocol_version":1,"actions":{},"config_requirements":[{"key":"OLD_SETTING","required":true}]}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if len(legacy.I18n) != 0 || len(legacy.ConfigRequirements) != 1 || len(legacy.ConfigRequirements[0].ValueSchema) != 0 {
		t.Fatalf("legacy descriptor was not preserved: %#v", legacy)
	}
}
