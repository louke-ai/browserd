package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"browserd/internal/automation"
	"browserd/internal/live"
)

func TestServerDescribe(t *testing.T) {
	srv := NewServer(9223, nil, nil)
	req := httptest.NewRequest("GET", "/describe", nil)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)

	resp := w.Result()
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	var desc map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&desc); err != nil {
		t.Fatalf("decode describe response: %v", err)
	}

	if desc["name"] != "lok-browser" {
		t.Fatalf("expected name 'lok-browser', got %v", desc["name"])
	}
	if desc["version"] != "2.0.0" {
		t.Fatalf("expected version '2.0.0', got %v", desc["version"])
	}

	actionRisks, ok := desc["action_risks"].(map[string]interface{})
	if !ok || actionRisks["navigate"] != "L0" || actionRisks["click"] != "L1" {
		t.Fatalf("action_risks malformed: %+v", desc["action_risks"])
	}
}

func TestServerSelfTest(t *testing.T) {
	handler := NewServer(0, nil, nil).Handler()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/test", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /test returned %d", w.Code)
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/test", strings.NewReader("{}")))
	var result OfflineSelfTestResult
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || !result.Success || result.Ref != ToolName+"@"+ToolVersion {
		t.Fatalf("POST /test returned %d with result %+v", w.Code, result)
	}
}

func TestServerPreview(t *testing.T) {
	srv := NewServer(9223, nil, nil)
	reqBody := `{"task_id":"task-123","input":{"action":"navigate","url":"https://example.com"}}`
	req := httptest.NewRequest("POST", "/preview", strings.NewReader(reqBody))
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)

	resp := w.Result()
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	var plan map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&plan); err != nil {
		t.Fatalf("decode preview response: %v", err)
	}

	summary, ok := plan["summary"].(string)
	if !ok || !strings.Contains(summary, "https://example.com") {
		t.Fatalf("summary unexpected: %v", summary)
	}
}

func TestServerExecuteOfflineMock(t *testing.T) {
	srv := NewServer(9223, nil, nil) // nil pool -> runs in offline mock mode
	reqBody := `{"task_id":"task-123","input":{"action":"navigate","url":"https://example.com"}}`
	req := httptest.NewRequest("POST", "/execute", bytes.NewBufferString(reqBody))
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)

	resp := w.Result()
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	var res map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		t.Fatalf("decode execute response: %v", err)
	}
	if completed, ok := res["completed"].(bool); !ok || !completed {
		t.Fatalf("expected completed=true in offline mock: %+v", res)
	}
}

func TestFileUploadRequiresJSONContentType(t *testing.T) {
	store, err := automation.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.PutTemplate(&automation.Template{
		SchemaVersion: automation.SchemaVersion,
		ID:            "example-attach",
		Domain:        "example.com",
		Action:        "attach",
		Version:       1,
		Steps: []automation.Step{{
			ID:   "upload",
			Op:   "upload_file",
			With: json.RawMessage(`{"target":{"css":"input[type=file]"},"paths":["{{inputs.file}}"]}`),
		}},
	}); err != nil {
		t.Fatal(err)
	}
	engine := automation.NewEngine(store, nil)
	handler := NewServer(0, nil, engine).Handler()
	for _, body := range []string{
		`{"input":{"action":"upload_file"}}`,
		`{"input":{"action":"replay","domain":"example.com","template_key":"attach"}}`,
	} {
		for contentType, want := range map[string]int{"text/plain": http.StatusUnsupportedMediaType, "application/json; charset=utf-8": http.StatusOK} {
			req := httptest.NewRequest(http.MethodPost, "/execute", strings.NewReader(body))
			req.Header.Set("Content-Type", contentType)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Code != want {
				t.Errorf("%s with %s returned %d, want %d", body, contentType, w.Code, want)
			}
		}
	}
}

func TestServerVerifyOfflineMock(t *testing.T) {
	srv := NewServer(9223, nil, nil)
	reqBody := `{"task_id":"task-123","input":{},"prev_output":{}}`
	req := httptest.NewRequest("POST", "/verify", bytes.NewBufferString(reqBody))
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)

	resp := w.Result()
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	var res map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		t.Fatalf("decode verify response: %v", err)
	}
	if res["status"] != "pass" {
		t.Fatalf("expected status=pass, got %v", res["status"])
	}
}

func TestServerCancel(t *testing.T) {
	srv := NewServer(9223, nil, nil)
	reqBody := `{"task_id":"task-123","job_id":"job-456"}`
	req := httptest.NewRequest("POST", "/cancel", bytes.NewBufferString(reqBody))
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)

	resp := w.Result()
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}
}

func TestWriteAutomationResultFormatsGuardAndOutputs(t *testing.T) {
	// 1. Human assist guard result
	w1 := httptest.NewRecorder()
	writeAutomationResult(w1, automation.RunResult{
		Status:              automation.StatusHumanAssist,
		Success:             false,
		RequiresHumanAssist: true,
		Guard: &automation.GuardResult{
			Name:    "login_required",
			Code:    "login_required",
			Action:  "human_assist",
			Hook:    automation.HookAfterNavigate,
			Message: "please sign in",
		},
		Message:     "please sign in",
		Error:       "please sign in",
		Diagnostics: &automation.Diagnostics{CurrentURL: "https://zhihu.com/signin"},
	}, &live.SessionInfo{
		Token:      "live_test123",
		Protocol:   "louke-live-sse",
		StreamPath: "/live/live_test123/stream",
		InputPath:  "/live/live_test123/input",
	})
	var body1 map[string]any
	if err := json.Unmarshal(w1.Body.Bytes(), &body1); err != nil {
		t.Fatal(err)
	}
	out1, _ := body1["output"].(map[string]any)
	if body1["completed"] != false || out1["requires_human_assist"] != true || out1["guard_code"] != "login_required" {
		t.Fatalf("unexpected human_assist HTTP body: %+v", body1)
	}
	if _, ok := out1["live_session"].(map[string]any); !ok {
		t.Fatalf("expected live_session metadata in human_assist output: %+v", out1)
	}

	// 2. Succeeded result with outputs
	w2 := httptest.NewRecorder()
	writeAutomationResult(w2, automation.RunResult{
		Status:  automation.StatusSucceeded,
		Success: true,
		Outputs: map[string]any{"draft_url": "https://zhuanlan.zhihu.com/p/1/edit"},
	}, nil)
	var body2 map[string]any
	if err := json.Unmarshal(w2.Body.Bytes(), &body2); err != nil {
		t.Fatal(err)
	}
	out2, _ := body2["output"].(map[string]any)
	outs2, _ := out2["outputs"].(map[string]any)
	if body2["completed"] != true || outs2["draft_url"] != "https://zhuanlan.zhihu.com/p/1/edit" {
		t.Fatalf("unexpected succeeded HTTP body: %+v", body2)
	}
}
