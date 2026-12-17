package live

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"browserd/internal/automation"
	"browserd/internal/recorder"
)

func TestLiveViewInputHooksFeedRecorderAndCompilePlaybook(t *testing.T) {
	mgr := NewManager(DefaultConfig(), nil)
	recMgr := recorder.NewManager()

	taskID := "task-manual-rec-1"
	if _, err := recMgr.Start(recorder.StartOptions{
		TaskID:     taskID,
		Domain:     "demo.example.com",
		Action:     "submit_form",
		InitialURL: "https://demo.example.com/form",
		SampleInputs: map[string]any{
			"title": "Hello Manual Demo",
		},
	}); err != nil {
		t.Fatalf("recMgr.Start: %v", err)
	}

	mgr.SetInputHooks(
		func(_ context.Context, tid string, _ TargetSession, evt InputEvent, x, y float64) any {
			if !recMgr.IsRecording(tid) {
				return nil
			}
			if evt.Type == "click" && x < 200 {
				return &automation.Target{CSS: "#title-input"}
			}
			if evt.Type == "click" {
				return &automation.Target{CSS: "#save-btn"}
			}
			return &automation.Target{CSS: "#title-input"}
		},
		func(_ context.Context, tid string, _ TargetSession, evt InputEvent, _ float64, _ float64, pre any) {
			if !recMgr.IsRecording(tid) {
				return
			}
			tgt, _ := pre.(*automation.Target)
			switch evt.Type {
			case "click":
				recMgr.Record(tid, recorder.RecordedEvent{Action: "click", URL: "https://demo.example.com/form", Target: tgt})
			case "insert_text":
				recMgr.Record(tid, recorder.RecordedEvent{Action: "type", URL: "https://demo.example.com/form", Target: tgt, InputValue: evt.Text})
			}
		},
	)

	fake := newMockTarget()
	fake.pageURL = "https://demo.example.com/form"
	fake.pageTitle = "Demo Form"
	fake.vw = 1000
	fake.vh = 800
	info, err := mgr.OpenForTask(context.Background(), taskID, "default", fake)
	if err != nil {
		t.Fatalf("OpenForTask: %v", err)
	}

	// Simulate manual operator: click title -> type sample -> click save
	if err := mgr.DispatchInput(context.Background(), info.Token, InputEvent{Type: "click", NX: 0.1, NY: 0.2}); err != nil {
		t.Fatalf("click title: %v", err)
	}
	if err := mgr.DispatchInput(context.Background(), info.Token, InputEvent{Type: "insert_text", Text: "Hello Manual Demo"}); err != nil {
		t.Fatalf("insert_text: %v", err)
	}
	if err := mgr.DispatchInput(context.Background(), info.Token, InputEvent{Type: "click", NX: 0.5, NY: 0.8}); err != nil {
		t.Fatalf("click save: %v", err)
	}

	sess, err := recMgr.Stop(taskID)
	if err != nil {
		t.Fatalf("recMgr.Stop: %v", err)
	}
	compiled, err := recorder.Compile(sess, nil, recorder.StopOptions{ExtractOutputURL: "result_url"})
	if err != nil {
		t.Fatalf("recorder.Compile: %v", err)
	}
	if !compiled.Valid {
		t.Fatalf("expected valid compiled playbook, errors=%v", compiled.ValidationErrors)
	}
	if _, ok := compiled.Template.Inputs["title"]; !ok {
		t.Fatalf("expected reverse-parameterized 'title' input, got %+v", compiled.Template.Inputs)
	}
}


type testRecAdapter struct {
	mgr *recorder.Manager
}

func (a *testRecAdapter) Status(taskID string) RecordingState {
	s := a.mgr.Status(taskID)
	return RecordingState{Active: s.Active, Paused: s.Paused, EventCount: s.EventCount, Domain: s.Domain, Action: s.Action}
}

func (a *testRecAdapter) SetPaused(taskID string, paused bool, currentURL string) (RecordingState, error) {
	s, err := a.mgr.SetPaused(taskID, paused, currentURL)
	return RecordingState{Active: s.Active, Paused: s.Paused, EventCount: s.EventCount, Domain: s.Domain, Action: s.Action}, err
}

func (a *testRecAdapter) Reset(taskID string, currentURL string) (RecordingState, error) {
	s, err := a.mgr.ResetEvents(taskID, currentURL)
	return RecordingState{Active: s.Active, Paused: s.Paused, EventCount: s.EventCount, Domain: s.Domain, Action: s.Action}, err
}

func TestLiveViewRecordControls_StandbyPauseResetAndOptionalUI(t *testing.T) {
	mgr := NewManager(DefaultConfig(), nil)
	recMgr := recorder.NewManager()
	mgr.SetRecordingController(&testRecAdapter{mgr: recMgr})

	taskID := "task-standby-1"
	if _, err := recMgr.Start(recorder.StartOptions{
		TaskID:      taskID,
		Domain:      "demo.example.com",
		Action:      "save_draft",
		InitialURL:  "https://demo.example.com/",
		StartPaused: true,
	}); err != nil {
		t.Fatalf("recMgr.Start: %v", err)
	}

	// Default OpenForTask hides record controls in UI
	fakePlain := newMockTarget()
	plainInfo, err := mgr.OpenForTask(context.Background(), "task-plain", "default", fakePlain)
	if err != nil {
		t.Fatalf("OpenForTask: %v", err)
	}
	rrPlain := httptest.NewRecorder()
	mgr.ServeStandaloneUI(rrPlain, plainInfo.Token)
	if !strings.Contains(rrPlain.Body.String(), "const RECORD_CONTROLS = false;") {
		t.Fatalf("expected RECORD_CONTROLS = false for default live session")
	}

	// OpenForTaskWithOptions(RecordControls: true) shows record controls
	fake := newMockTarget()
	fake.pageURL = "https://demo.example.com/editor"
	info, err := mgr.OpenForTaskWithOptions(context.Background(), taskID, "default", fake, OpenOptions{RecordControls: true})
	if err != nil {
		t.Fatalf("OpenForTaskWithOptions: %v", err)
	}
	rrRec := httptest.NewRecorder()
	mgr.ServeStandaloneUI(rrRec, info.Token)
	if !strings.Contains(rrRec.Body.String(), "const RECORD_CONTROLS = true;") {
		t.Fatalf("expected RECORD_CONTROLS = true when enabled")
	}

	// While paused, Record() is ignored
	recMgr.Record(taskID, recorder.RecordedEvent{Action: "click", URL: fake.pageURL})
	if st, err := mgr.HandleRecordControl(context.Background(), info.Token, "status"); err != nil || !st.Paused || st.EventCount != 0 {
		t.Fatalf("expected paused with 0 events, got st=%+v err=%v", st, err)
	}

	// Start recording -> captures events and updates InitialURL
	if st, err := mgr.HandleRecordControl(context.Background(), info.Token, "start"); err != nil || st.Paused {
		t.Fatalf("expected active recording after start, got st=%+v err=%v", st, err)
	}
	recMgr.Record(taskID, recorder.RecordedEvent{Action: "click", URL: fake.pageURL})
	if st := recMgr.Status(taskID); st.EventCount != 1 {
		t.Fatalf("expected 1 event after start, got %d", st.EventCount)
	}

	// Reset clears events and returns to standby paused state
	if st, err := mgr.HandleRecordControl(context.Background(), info.Token, "reset"); err != nil || !st.Paused || st.EventCount != 0 {
		t.Fatalf("expected paused with 0 events after reset, got st=%+v err=%v", st, err)
	}
}
