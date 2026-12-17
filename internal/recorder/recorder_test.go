package recorder

import (
	"encoding/json"
	"strings"
	"testing"

	"browserd/internal/automation"
)

func TestManagerLifecycle(t *testing.T) {
	mgr := NewManager()

	if mgr.IsRecording("task-1") {
		t.Fatal("expected task-1 not recording initially")
	}

	sess, err := mgr.Start(StartOptions{
		TaskID:  "task-1",
		Profile: "default",
		Action:  "save_draft",
		SampleInputs: map[string]any{
			"title": "Sample Title",
		},
	})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if sess.ID == "" || sess.Action != "save_draft" {
		t.Fatalf("unexpected session: %+v", sess)
	}
	if !mgr.IsRecording("task-1") {
		t.Fatal("expected task-1 recording after Start")
	}
	if _, err := mgr.Start(StartOptions{TaskID: "task-1"}); err == nil {
		t.Fatal("expected duplicate Start to fail")
	}

	mgr.Record("task-1", RecordedEvent{
		Action:     "navigate",
		URL:        "https://www.example.com/editor",
		InputValue: "https://www.example.com/editor",
	})

	status := mgr.Status("task-1")
	if !status.Active || status.EventCount != 1 || status.Domain != "example.com" {
		t.Fatalf("unexpected status: %+v", status)
	}

	stopped, err := mgr.Stop("task-1")
	if err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if len(stopped.Events) != 1 || stopped.Domain != "example.com" {
		t.Fatalf("unexpected stopped session: %+v", stopped)
	}
	if mgr.IsRecording("task-1") {
		t.Fatal("expected task-1 not recording after Stop")
	}
}

func TestCompileCoalesceParameterizeAndMergeDomain(t *testing.T) {
	mgr := NewManager()
	_, err := mgr.Start(StartOptions{
		TaskID: "task-compile",
		Action: "save_draft",
		SampleInputs: map[string]any{
			"title":   "Real Sample Title",
			"article": "This is a real sample body.",
			"cover":   `F:\tmp\cover_16_9.png`,
		},
	})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	titleTarget := &automation.Target{
		Any: []automation.Locator{
			{AX: &automation.AXLocator{Role: "textbox", Name: "Title", Exact: true}},
			{CSS: `input[placeholder="Title"]`},
		},
	}
	bodyTarget := &automation.Target{
		CSS: `[contenteditable="true"]`,
	}
	coverTarget := &automation.Target{
		CSS: `input[type="file"][accept="image/*"]`,
	}
	saveBtnTarget := &automation.Target{
		AX: &automation.AXLocator{Role: "button", Name: "Save Draft", Exact: true},
	}

	// 1. Navigate
	mgr.Record("task-compile", RecordedEvent{
		Action:     "navigate",
		URL:        "https://creator.example.org/write",
		InputValue: "https://creator.example.org/write",
	})
	// 2. Read-only observation (must be filtered out)
	mgr.Record("task-compile", RecordedEvent{Action: "ax_tree"})
	// 3. Click title + Type title (must be coalesced into single type)
	mgr.Record("task-compile", RecordedEvent{
		Action:        "click",
		Target:        titleTarget,
		SuggestedName: "textbox_title",
	})
	mgr.Record("task-compile", RecordedEvent{
		Action:        "type",
		Target:        titleTarget,
		SuggestedName: "textbox_title",
		InputValue:    "Real Sample Title", // reverse-matched from SampleInputs
		Options:       map[string]any{"clear_first": true},
	})
	// 4. Type body with explicit param_name (overrides/binds directly)
	mgr.Record("task-compile", RecordedEvent{
		Action:        "type",
		Target:        bodyTarget,
		SuggestedName: "editor",
		ParamName:     "body_text",
		InputValue:    "Modified rich text body",
	})
	// 5. Upload cover (reverse-matched by path/basename)
	mgr.Record("task-compile", RecordedEvent{
		Action:      "upload_file",
		Target:      coverTarget,
		InputValues: []string{`F:/tmp/cover_16_9.png`},
	})
	// 6. Click save button (already exists in existingDomain -> must reuse ref name)
	mgr.Record("task-compile", RecordedEvent{
		Action:        "click",
		Target:        saveBtnTarget,
		SuggestedName: "button_save_draft",
	})

	sess, err := mgr.Stop("task-compile")
	if err != nil {
		t.Fatalf("Stop failed: %v", err)
	}

	existingDomain := &automation.DomainProfile{
		SchemaVersion: automation.SchemaVersion,
		Domain:        "creator.example.org",
		Version:       1,
		Locators: map[string]automation.Target{
			"existing_save_btn": *saveBtnTarget,
		},
	}

	res, err := Compile(sess, existingDomain, StopOptions{
		ExtractOutputURL: "draft_url",
	})
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	if !res.Valid {
		t.Fatalf("expected valid compiled playbook, got errors: %v", res.ValidationErrors)
	}
	if res.Domain != "creator.example.org" {
		t.Fatalf("expected inferred domain creator.example.org, got %q", res.Domain)
	}

	// Verify steps: navigate -> wait_ready -> type(title) -> type(body) -> upload_file(cover) -> click(save) -> extract(draft_url)
	ops := make([]string, 0, len(res.Template.Steps))
	for _, st := range res.Template.Steps {
		ops = append(ops, st.Op)
	}
	wantOps := []string{"navigate", "wait", "type", "type", "upload_file", "click", "extract"}
	if strings.Join(ops, ",") != strings.Join(wantOps, ",") {
		t.Fatalf("unexpected compiled ops:\ngot:  %v\nwant: %v", ops, wantOps)
	}

	// Verify parameterization
	if _, ok := res.Template.Inputs["title"]; !ok {
		t.Fatalf("expected title in inputs: %+v", res.Template.Inputs)
	}
	if _, ok := res.Template.Inputs["body_text"]; !ok {
		t.Fatalf("expected body_text in inputs: %+v", res.Template.Inputs)
	}
	if spec, ok := res.Template.Inputs["cover"]; !ok || spec.Type != "file" {
		t.Fatalf("expected cover(file) in inputs: %+v", res.Template.Inputs)
	}

	// Verify reused existing locator ref on click step
	clickWith := string(res.Template.Steps[5].With)
	if !strings.Contains(clickWith, `"ref":"existing_save_btn"`) {
		t.Fatalf("expected click step to reuse existing_save_btn, got: %s", clickWith)
	}

	// Verify output declaration
	if res.Template.Outputs["draft_url"] != "{{vars.draft_url}}" {
		t.Fatalf("unexpected outputs: %+v", res.Template.Outputs)
	}

	// Verify default resilience policy (capture_on_failure=true, dialog_policy=dismiss, no blind global retry)
	if res.Template.Defaults == nil || res.Template.Defaults.CaptureOnFailure == nil || !*res.Template.Defaults.CaptureOnFailure {
		t.Fatalf("expected CaptureOnFailure=true in compiled defaults, got: %+v", res.Template.Defaults)
	}
	if res.Template.Defaults.DialogPolicy == nil || res.Template.Defaults.DialogPolicy.Mode != "dismiss" {
		t.Fatalf("expected DialogPolicy=dismiss in compiled defaults, got: %+v", res.Template.Defaults)
	}
	if res.Template.Defaults.Retry != nil {
		t.Fatalf("expected no blind global retry on compiled template, got: %+v", res.Template.Defaults.Retry)
	}

	// Verify serialized JSON round-trips cleanly
	if _, err := json.MarshalIndent(res.Template, "", "  "); err != nil {
		t.Fatalf("marshal template failed: %v", err)
	}
}
