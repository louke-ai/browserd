package server

import (
	"strings"
	"testing"
)

func TestAttachActionChangeSignals(t *testing.T) {
	// Case 1: URL navigated
	out1 := map[string]interface{}{"status": "ok"}
	attachActionChangeSignals(out1, "https://example.com/edit", "https://example.com/draft/42", "ax1", "ax2")
	if out1["url"] != "https://example.com/draft/42" || out1["url_changed"] != true || out1["dom_changed"] != true {
		t.Fatalf("unexpected url-changed output: %+v", out1)
	}
	if _, exists := out1["no_visible_change"]; exists {
		t.Fatalf("did not expect no_visible_change on navigation: %+v", out1)
	}

	// Case 2: Same URL, DOM changed
	out2 := map[string]interface{}{"status": "ok"}
	attachActionChangeSignals(out2, "https://example.com/edit", "https://example.com/edit", "ax1", "ax2")
	if out2["url_changed"] != false || out2["dom_changed"] != true {
		t.Fatalf("unexpected dom-changed output: %+v", out2)
	}
	if _, exists := out2["no_visible_change"]; exists {
		t.Fatalf("did not expect no_visible_change when DOM changed: %+v", out2)
	}

	// Case 3: Neither URL nor AXTree changed -> emit no_visible_change + hint
	out3 := map[string]interface{}{"status": "ok"}
	attachActionChangeSignals(out3, "https://example.com/edit", "https://example.com/edit", "ax1", "ax1")
	if out3["url_changed"] != false || out3["dom_changed"] != false || out3["no_visible_change"] != true {
		t.Fatalf("expected no_visible_change=true, got: %+v", out3)
	}
	hint, _ := out3["hint"].(string)
	if !strings.Contains(hint, "no URL or AXTree change") {
		t.Fatalf("expected actionable hint, got %q", hint)
	}
}
