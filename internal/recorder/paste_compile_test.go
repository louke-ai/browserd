package recorder

import (
	"testing"

	"browserd/internal/automation"
)

func TestCompilePasteActionProducesValidPlaybook(t *testing.T) {
	mgr := NewManager()
	_, err := mgr.Start(StartOptions{
		TaskID:       "t-paste-1",
		Domain:       "example.com",
		Action:       "paste_draft",
		SampleInputs: map[string]any{"body_file": "/tmp/post.md"},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	mgr.Record("t-paste-1", RecordedEvent{
		Action:     "navigate",
		InputValue: "https://example.com/write",
	})
	mgr.Record("t-paste-1", RecordedEvent{
		Action:     "paste",
		ParamName:  "body_file",
		InputValue: "/tmp/post.md",
		FromFile:   true,
		Target:     &automation.Target{CSS: `[contenteditable="true"]`},
		Options:    map[string]any{"clear_first": true},
	})
	sess, err := mgr.Stop("t-paste-1")
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	res, err := Compile(sess, nil, StopOptions{})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if !res.Valid {
		t.Fatalf("expected valid compiled playbook, got errors: %v", res.ValidationErrors)
	}
	if _, ok := res.Template.Inputs["body_file"]; !ok {
		t.Fatalf("expected body_file input declared, got %+v", res.Template.Inputs)
	}
	foundPaste := false
	for _, st := range res.Template.Steps {
		if st.Op == "paste" {
			foundPaste = true
			break
		}
	}
	if !foundPaste {
		t.Fatalf("expected compiled paste step in %+v", res.Template.Steps)
	}
}
