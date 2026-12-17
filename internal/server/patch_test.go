package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"browserd/internal/automation"
	"browserd/internal/recorder"
)

func seedTestPlaybook(t *testing.T, dir string) *automation.Store {
	t.Helper()
	store, err := automation.NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	prof := &automation.DomainProfile{
		SchemaVersion: automation.SchemaVersion,
		Domain:        "example.com",
		Version:       1,
		Locators: map[string]automation.Target{
			"submit_btn": {CSS: "#submit"},
		},
	}
	if err := store.PutDomainProfile(prof); err != nil {
		t.Fatalf("PutDomainProfile: %v", err)
	}
	tmpl := &automation.Template{
		SchemaVersion: automation.SchemaVersion,
		ID:            "example.com/submit_form",
		Domain:        "example.com",
		Action:        "submit_form",
		Version:       1,
		Inputs: map[string]automation.InputSpec{
			"name": {Type: "string", Required: true, Title: "名称"},
		},
		Steps: []automation.Step{
			{
				ID:   "open_page",
				Op:   "navigate",
				With: json.RawMessage(`{"url":"https://example.com/form"}`),
			},
			{
				ID:   "click_submit",
				Op:   "click",
				With: json.RawMessage(`{"target":{"ref":"submit_btn"}}`),
			},
		},
	}
	if err := store.PutTemplate(tmpl); err != nil {
		t.Fatalf("PutTemplate: %v", err)
	}
	return store
}

func invokeAction(t *testing.T, srv *Server, payload map[string]any) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"task_id": "test-task",
		"input":   payload,
	})
	req := httptest.NewRequest(http.MethodPost, "/execute", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	srv.handleExecute(rec, req)
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v (raw=%s)", err, rec.Body.String())
	}
	return resp
}

func TestGetAndPatchPlaybook_WithOptionalPlatformConfigAndBackup(t *testing.T) {
	dir := t.TempDir()
	store := seedTestPlaybook(t, dir)
	srv := &Server{
		engine: automation.NewEngine(store, automation.DefaultRegistry()),
	}

	// 1. playbook(op=get)
	getResp := invokeAction(t, srv, map[string]any{
		"action":       "playbook",
		"op":           "get",
		"domain":       "example.com",
		"playbook_key": "submit_form",
	})
	if ok, _ := getResp["completed"].(bool); !ok {
		t.Fatalf("expected get_playbook completed=true, got %+v", getResp)
	}
	getOut := getResp["output"].(map[string]any)
	if valid, _ := getOut["valid"].(bool); !valid {
		t.Fatalf("expected valid=true, got %+v", getOut)
	}

	// 2. playbook(op=patch): add optional boolean checkbox input + domain locator + conditional check step before click_submit
	patchResp := invokeAction(t, srv, map[string]any{
		"action":       "playbook",
		"op":           "patch",
		"domain":       "example.com",
		"playbook_key": "submit_form",
		"ops": []map[string]any{
			{
				"op":   "upsert_input",
				"name": "enable_notify",
				"input": map[string]any{
					"type":         "boolean",
					"required":     false,
					"title":        "开启通知",
					"group":        "platform_options",
					"control_type": "checkbox",
				},
			},
			{
				"op":    "upsert_locator",
				"scope": "domain",
				"name":  "opt_enable_notify",
				"target": map[string]any{
					"css": "#chk_notify",
				},
			},
			{
				"op":             "insert_step",
				"position":       "before",
				"anchor_step_id": "click_submit",
				"step": map[string]any{
					"id":   "opt_set_notify",
					"op":   "check",
					"desc": "按需设置通知开关（未传保持默认）",
					"when": map[string]any{
						"type": "var_defined",
						"var":  "inputs.enable_notify",
					},
					"with": map[string]any{
						"target":  map[string]any{"ref": "opt_enable_notify"},
						"checked": "{{inputs.enable_notify}}",
					},
				},
			},
		},
	})
	if ok, _ := patchResp["completed"].(bool); !ok {
		t.Fatalf("expected patch_playbook completed=true, got %+v", patchResp)
	}
	patchOut := patchResp["output"].(map[string]any)
	if valid, _ := patchOut["valid"].(bool); !valid {
		t.Fatalf("expected patched playbook valid=true, got %+v", patchOut)
	}

	// Verify backup created in .backups/
	backupEntries, err := os.ReadDir(filepath.Join(dir, backupsSubdir))
	if err != nil || len(backupEntries) == 0 {
		t.Fatalf("expected backup files in .backups/, err=%v count=%d", err, len(backupEntries))
	}

	// Verify hot-reloaded template has 3 steps in exact order
	reloaded, ok := store.GetTemplate("example.com", "submit_form")
	if !ok || len(reloaded.Steps) != 3 {
		t.Fatalf("expected 3 steps after patch, got %v", reloaded)
	}
	if reloaded.Steps[1].ID != "opt_set_notify" || reloaded.Steps[2].ID != "click_submit" {
		t.Fatalf("unexpected step order: %+v", reloaded.Steps)
	}
	if reloaded.Inputs["enable_notify"].Group != "platform_options" {
		t.Fatalf("expected input group=platform_options, got %+v", reloaded.Inputs["enable_notify"])
	}

	// 3. Invalid patch (referencing non-existent locator) must be rejected without touching disk
	badResp := invokeAction(t, srv, map[string]any{
		"action":       "playbook",
		"op":           "patch",
		"domain":       "example.com",
		"playbook_key": "submit_form",
		"ops": []map[string]any{
			{
				"op":       "insert_step",
				"position": "end",
				"step": map[string]any{
					"id":   "bad_step",
					"op":   "click",
					"with": map[string]any{"target": map[string]any{"ref": "missing_locator_xyz"}},
				},
			},
		},
	})
	badOut := badResp["output"].(map[string]any)
	if valid, _ := badOut["valid"].(bool); valid {
		t.Fatalf("expected invalid patch to be rejected, got %+v", badOut)
	}
	afterBad, _ := store.GetTemplate("example.com", "submit_form")
	if len(afterBad.Steps) != 3 {
		t.Fatalf("expected invalid patch not to modify stored template, got %d steps", len(afterBad.Steps))
	}
}

func TestRecorderCompilesExtractWithOutputKey(t *testing.T) {
	sess := &recorder.RecordingSession{
		Domain:          "example.com",
		Action:          "fetch_status",
		AutoMergeDomain: true,
		Events: []recorder.RecordedEvent{
			{Action: "navigate", InputValue: "https://example.com/orders/123", URL: "https://example.com/orders/123"},
			{
				Action: "extract",
				Target: &automation.Target{CSS: ".order-status"},
				Options: map[string]any{
					"output_key": "order_status",
					"source":     "text",
				},
			},
		},
	}
	res, err := recorder.Compile(sess, nil, recorder.StopOptions{})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if !res.Valid {
		t.Fatalf("expected compiled extract playbook to be valid, errors=%v", res.ValidationErrors)
	}
	if res.Template.Outputs["order_status"] != "{{vars.order_status}}" {
		t.Fatalf("expected output order_status, got %+v", res.Template.Outputs)
	}
	foundExtract := false
	for _, st := range res.Template.Steps {
		if st.Op == "extract" {
			foundExtract = true
		}
	}
	if !foundExtract {
		t.Fatalf("expected extract step in compiled template, got %+v", res.Template.Steps)
	}
}

func TestPatchSetDefaultsAndWriteAgentAssistResult(t *testing.T) {
	dir := t.TempDir()
	store, err := automation.NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	tmpl := &automation.Template{
		SchemaVersion: automation.SchemaVersion,
		ID:            "demo-save-v1",
		Domain:        "demo.com",
		Action:        "save_draft",
		Version:       1,
		Steps: []automation.Step{
			{ID: "open_1", Op: "navigate", With: json.RawMessage(`{"url":"https://demo.com/edit"}`)},
		},
	}
	if err := store.PutTemplate(tmpl); err != nil {
		t.Fatalf("PutTemplate: %v", err)
	}

	srv := &Server{engine: automation.NewEngine(store, nil)}
	rec := httptest.NewRecorder()
	srv.handlePatchPlaybook(rec, BrowserActionInput{
		Action:      "playbook",
		Op:          "patch",
		Domain:      "demo.com",
		PlaybookKey: "save_draft",
		Ops: []PlaybookPatchOp{
			{
				Op:    "set_defaults",
				Scope: "template",
				Defaults: &automation.DefaultsConfig{
					StepTimeoutMs: 12000,
					DialogPolicy:  &automation.DialogPolicy{Mode: "dismiss"},
				},
			},
		},
	})
	var patchResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &patchResp); err != nil {
		t.Fatalf("decode patch response: %v", err)
	}
	out := patchResp["output"].(map[string]any)
	if valid, _ := out["valid"].(bool); !valid {
		t.Fatalf("expected valid set_defaults patch, got %+v", out)
	}
	updated, ok := store.GetTemplate("demo.com", "save_draft")
	if !ok || updated.Defaults == nil || updated.Defaults.StepTimeoutMs != 12000 || updated.Defaults.DialogPolicy == nil || updated.Defaults.DialogPolicy.Mode != "dismiss" {
		t.Fatalf("expected updated defaults persisted, got %+v", updated)
	}

	// Verify writeAutomationResult exposes requires_agent_assist without triggering human_assist
	rec2 := httptest.NewRecorder()
	writeAutomationResult(rec2, automation.RunResult{
		Status:              automation.StatusAgentAssist,
		Success:             false,
		RequiresAgentAssist: true,
		FailedStepID:        "click_save",
		Message:             "duplicate title detected",
		Error:               "duplicate title detected",
		Guard:               &automation.GuardResult{Name: "dup_title", Code: "duplicate_title", Action: "agent_assist"},
	}, nil)
	var runResp map[string]any
	if err := json.Unmarshal(rec2.Body.Bytes(), &runResp); err != nil {
		t.Fatalf("decode run response: %v", err)
	}
	if completed, _ := runResp["completed"].(bool); completed {
		t.Fatalf("expected completed=false on agent_assist, got %+v", runResp)
	}
	runOut := runResp["output"].(map[string]any)
	if runOut["status"] != "agent_assist" || runOut["requires_agent_assist"] != true || runOut["failed_step_id"] != "click_save" {
		t.Fatalf("unexpected agent_assist output envelope: %+v", runOut)
	}
	if _, hasHuman := runOut["requires_human_assist"]; hasHuman {
		t.Fatalf("agent_assist must not set requires_human_assist: %+v", runOut)
	}
}
