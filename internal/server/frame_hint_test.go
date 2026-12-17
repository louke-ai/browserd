package server

import (
	"strings"
	"testing"
)

func TestActiveFrameHintAndErrorFormatting(t *testing.T) {
	// Main document: zero extra fields and unmodified error
	outMain := map[string]interface{}{"status": "ok"}
	attachActiveFrameHint(outMain, "")
	if _, exists := outMain["active_frame"]; exists {
		t.Fatalf("did not expect active_frame on main document: %+v", outMain)
	}
	if got := formatActiveFrameError("target not found", ""); got != "target not found" {
		t.Fatalf("unexpected error on main document: %q", got)
	}

	// Inside iframe: attach active_frame + hint and annotate error
	outIframe := map[string]interface{}{"status": "ok"}
	attachActiveFrameHint(outIframe, "#Editor_Edit_EditorBody_ifr")
	if outIframe["active_frame"] != "#Editor_Edit_EditorBody_ifr" {
		t.Fatalf("expected active_frame label, got %+v", outIframe)
	}
	hint, _ := outIframe["active_frame_hint"].(string)
	if !strings.Contains(hint, "frame_switch(main=true)") {
		t.Fatalf("expected frame_switch(main=true) hint, got %q", hint)
	}

	errMsg := formatActiveFrameError("extract target not found", "#Editor_Edit_EditorBody_ifr")
	if !strings.Contains(errMsg, "active_frame=#Editor_Edit_EditorBody_ifr") || !strings.Contains(errMsg, "frame_switch(main=true)") {
		t.Fatalf("expected active_frame context in error, got %q", errMsg)
	}
}
