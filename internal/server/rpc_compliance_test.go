//go:build !no_rpc

package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"browserd/internal/toolrpc"
)

func TestBuildRPCServerDescriptorCompliance(t *testing.T) {
	srv := NewServer(0, nil, nil)
	rpcSrv := srv.BuildRPCServer()
	desc := rpcSrv.Descriptor()

	if err := toolrpc.ValidateDescriptor(desc); err != nil {
		t.Fatalf("ValidateDescriptor failed: %v", err)
	}

	if desc.Version != "2.0.0" {
		t.Errorf("expected lok-browser version 2.0.0, got %q", desc.Version)
	}

	requiredActions := []string{
		"navigate", "batch", "reload", "go_back", "go_forward",
		"ax_tree", "capture_marks", "screenshot", "detect_captcha",
		"click", "hover", "type", "paste", "press_key", "select_option",
		"check", "drag_drop", "scroll", "upload_file", "page_upload_fetch",
		"wait_for_selector", "assert", "extract", "extract_list",
		"tab", "frame_switch", "cookie", "storage", "dialog_policy",
		"record", "playbook", "replay", "submit", "status", "stealth_probe",
		"live_session", "close",
	}
	if len(desc.Actions) != len(requiredActions) {
		t.Errorf("expected exactly %d consolidated v2.0.0 actions, got %d", len(requiredActions), len(desc.Actions))
	}
	eagerCount := 0
	for _, act := range requiredActions {
		spec, ok := desc.Actions[act]
		if !ok {
			t.Errorf("expected action %q to be exposed in lok-browser ToolRPC descriptor", act)
			continue
		}
		if spec.Group == "" {
			t.Errorf("expected action %q to declare Group", act)
		}
		if !spec.DeferLoad {
			eagerCount++
		}
	}
	if eagerCount > 17 {
		t.Errorf("expected <= 17 eager core actions, got %d", eagerCount)
	}
	// Verify legacy v1 fragmented actions are removed in breaking v2.0.0.
	removedLegacy := []string{"tab_list", "tab_new", "cookie_get", "storage_get", "record_start", "get_playbook", "patch_playbook", "live_session_open", "close_session"}
	for _, oldAct := range removedLegacy {
		if _, exists := desc.Actions[oldAct]; exists {
			t.Errorf("legacy v1 action %q should be removed in v2.0.0", oldAct)
		}
	}
	if len(desc.ConfigRequirements) < 5 {
		t.Errorf("expected stealth & live_view ConfigRequirements, got %d", len(desc.ConfigRequirements))
	}
}

func TestStatusActionViaRPC(t *testing.T) {
	srv := NewServer(0, nil, nil)
	rpcSrv := srv.BuildRPCServer()

	body := `{"jsonrpc":"2.0","id":"1","method":"tool.execute","params":{"action":"status","input":{}}}`
	req := httptest.NewRequest(http.MethodPost, "/rpc", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	rpcSrv.HTTPHandler().ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Result toolrpc.ExecuteResult `json:"result"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal rpc response: %v", err)
	}
	if resp.Result.Outcome != toolrpc.OutcomeCompleted {
		t.Fatalf("expected completed outcome, got %+v", resp.Result)
	}
}

func TestBuildHumanAssistEvidenceIncludesLiveView(t *testing.T) {
	ev := buildHumanAssistEvidence(map[string]any{
		"status":     "human_assist",
		"guard_code": "captcha_detected",
		"reason":     "slider challenge",
		"url":        "https://example.test/verify",
		"live_session": map[string]any{
			"protocol":        "louke-live-sse",
			"stream_path":     "/live/live_1234/stream",
			"input_path":      "/live/live_1234/input",
			"ui_path":         "/live/live_1234/ui",
			"expires_at":      "2026-12-05T13:00:00Z",
			"viewport_width":  1280,
			"viewport_height": 800,
			"current_url":     "https://example.test/verify",
		},
	})
	if len(ev) != 2 {
		t.Fatalf("expected 2 evidence blocks, got %d: %+v", len(ev), ev)
	}
	if ev[0].Type != "live_view" || ev[0].Items["stream_path"] != "/live/live_1234/stream" {
		t.Fatalf("unexpected live_view evidence block: %+v", ev[0])
	}
	if ev[1].Type != "kv" || ev[1].Items["guard_code"] != "captcha_detected" {
		t.Fatalf("unexpected kv evidence block: %+v", ev[1])
	}
}

func TestLiveEndpointsRejectUnknownToken(t *testing.T) {
	srv := NewServer(0, nil, nil)
	defer srv.Close()
	h := srv.Handler()

	recStream := httptest.NewRecorder()
	h.ServeHTTP(recStream, httptest.NewRequest(http.MethodGet, "/live/live_unknown/stream", nil))
	if recStream.Code != http.StatusGone {
		t.Fatalf("expected 410 Gone for unknown stream token, got %d", recStream.Code)
	}

	recInput := httptest.NewRecorder()
	h.ServeHTTP(recInput, httptest.NewRequest(http.MethodPost, "/live/live_unknown/input", bytes.NewBufferString(`{"type":"reload"}`)))
	if recInput.Code != http.StatusGone {
		t.Fatalf("expected 410 Gone for unknown input token, got %d", recInput.Code)
	}

	recUI := httptest.NewRecorder()
	h.ServeHTTP(recUI, httptest.NewRequest(http.MethodGet, "/live/live_unknown/ui", nil))
	if recUI.Code != http.StatusGone {
		t.Fatalf("expected 410 Gone for unknown UI token, got %d", recUI.Code)
	}
}
