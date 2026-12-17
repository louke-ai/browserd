package session

import "testing"

func TestSessionActiveFrameLifecycle(t *testing.T) {
	s := &Session{}
	if got := s.ActiveFrame(); got != "" {
		t.Fatalf("expected empty active frame on main document, got %q", got)
	}

	// Simulate entering an iframe with CSS selector label
	s.activeFrameID = "frame-42"
	s.activeFrameLabel = "#Editor_Edit_EditorBody_ifr"
	if got := s.ActiveFrame(); got != "#Editor_Edit_EditorBody_ifr" {
		t.Fatalf("expected selector label, got %q", got)
	}

	// Fallback to frameID when label is empty
	s.activeFrameLabel = ""
	if got := s.ActiveFrame(); got != "frame-42" {
		t.Fatalf("expected frameID fallback, got %q", got)
	}

	// ResetFrame clears both ID and label
	s.activeFrameLabel = "#Editor_Edit_EditorBody_ifr"
	s.ResetFrame()
	if got := s.ActiveFrame(); got != "" {
		t.Fatalf("expected empty active frame after ResetFrame, got %q", got)
	}
}
