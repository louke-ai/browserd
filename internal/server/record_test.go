package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"browserd/internal/automation"
	"browserd/internal/recorder"
)

func execLegacyAction(t *testing.T, h http.Handler, taskID string, input map[string]any) map[string]any {
	t.Helper()
	rawInput, err := json.Marshal(input)
	if err != nil {
		t.Fatalf("marshal input: %v", err)
	}
	body, err := json.Marshal(ExecuteRequest{
		TaskID: taskID,
		StepID: "step-1",
		Input:  rawInput,
	})
	if err != nil {
		t.Fatalf("marshal execute request: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/execute", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return resp
}

func TestRecordActionsStartStatusStopAndSave(t *testing.T) {
	playbooksDir := t.TempDir()
	store, err := automation.NewStore(playbooksDir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	engine := automation.NewEngine(store, nil)
	srv := NewServer(0, nil, engine)
	h := srv.Handler()

	// 1. Start recording
	startResp := execLegacyAction(t, h, "task-rec-1", map[string]any{
		"action":       "record",
		"op":           "start",
		"domain":       "demo.example.com",
		"playbook_key": "create_item",
		"sample_inputs": map[string]any{
			"name": "Widget Alpha",
		},
	})
	if completed, _ := startResp["completed"].(bool); !completed {
		t.Fatalf("record_start failed: %+v", startResp)
	}

	// 2. Inject recorded events directly into server recorder manager (simulating live browser steps)
	srv.recMgr.Record("task-rec-1", recorder.RecordedEvent{
		Action:     "navigate",
		URL:        "https://demo.example.com/new",
		InputValue: "https://demo.example.com/new",
	})
	srv.recMgr.Record("task-rec-1", recorder.RecordedEvent{
		Action:        "type",
		Target:        &automation.Target{CSS: `input[name="item_name"]`},
		SuggestedName: "item_name",
		InputValue:    "Widget Alpha",
	})

	// 3. Check status
	statusResp := execLegacyAction(t, h, "task-rec-1", map[string]any{
		"action": "record",
		"op":     "status",
	})
	out, _ := statusResp["output"].(map[string]any)
	recSummary, _ := out["recording"].(map[string]any)
	if active, _ := recSummary["active"].(bool); !active {
		t.Fatalf("expected active recording in status: %+v", statusResp)
	}

	// 4. Stop and save to disk
	stopResp := execLegacyAction(t, h, "task-rec-1", map[string]any{
		"action":             "record",
		"op":                 "stop",
		"save":               true,
		"extract_output_url": "item_url",
	})
	if completed, _ := stopResp["completed"].(bool); !completed {
		t.Fatalf("record_stop failed: %+v", stopResp)
	}
	stopOut, _ := stopResp["output"].(map[string]any)
	tplPath, _ := stopOut["saved_template_path"].(string)
	domPath, _ := stopOut["saved_domain_path"].(string)
	if tplPath == "" || domPath == "" {
		t.Fatalf("expected saved paths in record_stop output: %+v", stopOut)
	}
	if _, err := os.Stat(tplPath); err != nil {
		t.Fatalf("saved template missing: %v", err)
	}
	if _, err := os.Stat(domPath); err != nil {
		t.Fatalf("saved domain profile missing: %v", err)
	}

	// 5. Validate entire playbooks directory via automation.ValidateDir
	report, err := automation.ValidateDir(playbooksDir, nil)
	if err != nil || !report.Valid {
		t.Fatalf("ValidateDir failed: err=%v report=%+v", err, report)
	}
}

func TestRecordStopDiscard(t *testing.T) {
	srv := NewServer(0, nil, nil)
	h := srv.Handler()

	_ = execLegacyAction(t, h, "task-discard", map[string]any{
		"action":       "record",
		"op":           "start",
		"playbook_key": "tmp",
	})
	resp := execLegacyAction(t, h, "task-discard", map[string]any{
		"action":  "record",
		"op":      "stop",
		"discard": true,
	})
	if completed, _ := resp["completed"].(bool); !completed {
		t.Fatalf("discard failed: %+v", resp)
	}
	if srv.recMgr.IsRecording("task-discard") {
		t.Fatal("expected recording cleared after discard")
	}
}
