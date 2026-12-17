package live

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type mockTarget struct {
	mu           sync.Mutex
	framesCh     chan json.RawMessage
	stopped      bool
	acked        []int
	mouseEvents  []map[string]any
	keyEvents    []map[string]any
	insertedText []string
	navigatedURL string
	historyDelta int
	reloaded     bool
	pageURL       string
	pageTitle     string
	vw, vh        float64
	activateCount int
	captureCount  int
}

func newMockTarget() *mockTarget {
	return &mockTarget{
		framesCh:  make(chan json.RawMessage, 8),
		pageURL:   "https://example.test/login",
		pageTitle: "Login",
		vw:        1280,
		vh:        800,
	}
}

func (m *mockTarget) Activate(_ context.Context) error {
	m.mu.Lock()
	m.activateCount++
	m.mu.Unlock()
	return nil
}

func (m *mockTarget) StartScreencast(_ context.Context, _, _, _, _ int) (<-chan json.RawMessage, func(), error) {
	return m.framesCh, func() {
		m.mu.Lock()
		m.stopped = true
		m.mu.Unlock()
	}, nil
}

func (m *mockTarget) AckScreencastFrame(_ context.Context, sessionID int) error {
	m.mu.Lock()
	m.acked = append(m.acked, sessionID)
	m.mu.Unlock()
	return nil
}

func (m *mockTarget) CaptureJPEG(_ context.Context, _ int) (string, error) {
	m.mu.Lock()
	m.captureCount++
	m.mu.Unlock()
	return "ZmFrZS1qcGVn", nil
}

func (m *mockTarget) DispatchRawMouseEvent(_ context.Context, params map[string]any) error {
	m.mu.Lock()
	m.mouseEvents = append(m.mouseEvents, params)
	m.mu.Unlock()
	return nil
}

func (m *mockTarget) DispatchRawKeyEvent(_ context.Context, params map[string]any) error {
	m.mu.Lock()
	m.keyEvents = append(m.keyEvents, params)
	m.mu.Unlock()
	return nil
}

func (m *mockTarget) InsertText(_ context.Context, text string) error {
	m.mu.Lock()
	m.insertedText = append(m.insertedText, text)
	m.mu.Unlock()
	return nil
}

func (m *mockTarget) CurrentPageMeta(_ context.Context) (string, string, float64, float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pageURL, m.pageTitle, m.vw, m.vh
}

func (m *mockTarget) Navigate(_ context.Context, targetURL, _ string, _ int) error {
	m.mu.Lock()
	m.navigatedURL = targetURL
	m.mu.Unlock()
	return nil
}

func (m *mockTarget) GoHistory(_ context.Context, delta int) error {
	m.mu.Lock()
	m.historyDelta = delta
	m.mu.Unlock()
	return nil
}

func (m *mockTarget) Reload(_ context.Context, _ bool, _ string, _ int) error {
	m.mu.Lock()
	m.reloaded = true
	m.mu.Unlock()
	return nil
}

func (m *mockTarget) SwitchTabByCriteria(_ context.Context, _ string, _ *int, _, _ string, _, _ bool) error {
	return nil
}

func TestManagerLifecycleAndRevocation(t *testing.T) {
	var touched []string
	mgr := NewManager(Config{SessionTTL: 5 * time.Minute}, func(taskID string) {
		touched = append(touched, taskID)
	})
	target := newMockTarget()

	info1, err := mgr.OpenForTask(context.Background(), "task-1", "ops", target)
	if err != nil {
		t.Fatalf("OpenForTask failed: %v", err)
	}
	if !strings.HasPrefix(info1.Token, "live_") || info1.Protocol != "louke-live-sse" {
		t.Fatalf("unexpected info: %+v", info1)
	}

	// Same task reuses token.
	info2, err := mgr.OpenForTask(context.Background(), "task-1", "ops", target)
	if err != nil {
		t.Fatalf("second OpenForTask failed: %v", err)
	}
	if info2.Token != info1.Token {
		t.Fatalf("expected reused token %q, got %q", info1.Token, info2.Token)
	}

	// Revoke by task removes token.
	if !mgr.RevokeByTask("task-1") {
		t.Fatalf("expected RevokeByTask to return true")
	}
	if _, ok := mgr.LookupInfo(info1.Token); ok {
		t.Fatalf("expected revoked token to be unavailable")
	}

	// Revoke by profile removes all matching sessions.
	info3, _ := mgr.OpenForTask(context.Background(), "task-2", "prof-x", target)
	if n := mgr.RevokeByProfile("prof-x"); n != 1 {
		t.Fatalf("expected RevokeByProfile=1, got %d", n)
	}
	if _, ok := mgr.LookupInfo(info3.Token); ok {
		t.Fatalf("expected profile-revoked token to be unavailable")
	}
	_ = touched
}

func TestNormalizedToViewportAndDispatchInput(t *testing.T) {
	x, y := NormalizedToViewport(0.5, 0.25, 1000, 800)
	if x != 500 || y != 200 {
		t.Fatalf("expected (500,200), got (%v,%v)", x, y)
	}
	cx, cy := NormalizedToViewport(-0.2, 1.5, 1000, 800)
	if cx != 0 || cy != 800 {
		t.Fatalf("expected clamped (0,800), got (%v,%v)", cx, cy)
	}

	var touchCount int
	mgr := NewManager(Config{SessionTTL: time.Minute}, func(string) { touchCount++ })
	target := newMockTarget()
	info, err := mgr.OpenForTask(context.Background(), "task-in", "default", target)
	if err != nil {
		t.Fatalf("OpenForTask failed: %v", err)
	}

	if err := mgr.DispatchInput(context.Background(), info.Token, InputEvent{Type: "click", NX: 0.5, NY: 0.5}); err != nil {
		t.Fatalf("click failed: %v", err)
	}
	if err := mgr.DispatchInput(context.Background(), info.Token, InputEvent{Type: "insert_text", Text: "验证码1234"}); err != nil {
		t.Fatalf("insert_text failed: %v", err)
	}
	if err := mgr.DispatchInput(context.Background(), info.Token, InputEvent{Type: "press_key", Key: "Enter"}); err != nil {
		t.Fatalf("press_key failed: %v", err)
	}
	if err := mgr.DispatchInput(context.Background(), info.Token, InputEvent{Type: "navigate", URL: "javascript:alert(1)"}); err == nil {
		t.Fatalf("expected javascript: URL to be rejected")
	}
	if touchCount < 3 {
		t.Fatalf("expected task lease touch on inputs, got %d", touchCount)
	}
	if len(target.mouseEvents) != 3 { // move + press + release
		t.Fatalf("expected 3 mouse events, got %d", len(target.mouseEvents))
	}
	if target.mouseEvents[1]["x"] != float64(640) || target.mouseEvents[1]["y"] != float64(400) {
		t.Fatalf("unexpected click coords: %+v", target.mouseEvents[1])
	}
	if len(target.insertedText) != 1 || target.insertedText[0] != "验证码1234" {
		t.Fatalf("unexpected insertedText: %v", target.insertedText)
	}
	if len(target.keyEvents) != 2 || target.keyEvents[0]["windowsVirtualKeyCode"] != 13 {
		t.Fatalf("unexpected keyEvents: %+v", target.keyEvents)
	}
}

func TestStreamSSEFramesAckAndStopOnDisconnect(t *testing.T) {
	mgr := NewManager(Config{MaxFPS: 15, Quality: 65, SessionTTL: time.Minute}, nil)
	target := newMockTarget()
	info, err := mgr.OpenForTask(context.Background(), "task-sse", "default", target)
	if err != nil {
		t.Fatalf("OpenForTask failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	rec := httptest.NewRecorder()
	done := make(chan error, 1)
	go func() {
		done <- mgr.StreamSSE(ctx, rec, info.Token)
	}()

	// Push one CDP screencast frame.
	frameJSON, _ := json.Marshal(map[string]any{
		"data":      "aGVsbG8=",
		"sessionId": 77,
		"metadata": map[string]any{
			"deviceWidth":     1280,
			"deviceHeight":    720,
			"pageScaleFactor": 1,
		},
	})
	target.framesCh <- frameJSON

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		target.mu.Lock()
		ackedCount := len(target.acked)
		target.mu.Unlock()
		if ackedCount > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("StreamSSE returned error: %v", err)
	}

	target.mu.Lock()
	stopped := target.stopped
	acked := append([]int(nil), target.acked...)
	target.mu.Unlock()
	if !stopped {
		t.Fatalf("expected Page.stopScreencast on client disconnect")
	}
	if len(acked) != 1 || acked[0] != 77 {
		t.Fatalf("expected screencastFrameAck for sessionId 77, got %v", acked)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "event: ready") || !strings.Contains(body, "event: frame") || !strings.Contains(body, "aGVsbG8=") {
		t.Fatalf("unexpected SSE body: %s", body)
	}

	// Standalone UI smoke check.
	uiRec := httptest.NewRecorder()
	mgr.ServeStandaloneUI(uiRec, info.Token)
	if uiRec.Code != http.StatusOK || !strings.Contains(uiRec.Body.String(), info.Token) {
		t.Fatalf("unexpected standalone UI response: code=%d", uiRec.Code)
	}
}

func TestStreamSSEActivatesAndRefreshesAfterInputWhenScreencastIdle(t *testing.T) {
	mgr := NewManager(DefaultConfig(), nil)
	target := newMockTarget()
	info, err := mgr.OpenForTask(context.Background(), "task-unfocused", "default", target)
	if err != nil {
		t.Fatalf("OpenForTask: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rec := httptest.NewRecorder()
	done := make(chan error, 1)
	go func() {
		done <- mgr.StreamSSE(ctx, rec, info.Token)
	}()

	// Wait until StreamSSE starts and calls Activate on startup.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		target.mu.Lock()
		ac := target.activateCount
		target.mu.Unlock()
		if ac > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Simulate remote text input while Chromium screencast is idle (e.g. tab lost focus).
	if err := mgr.DispatchInput(context.Background(), info.Token, InputEvent{
		Type: "insert_text",
		Text: "hello",
	}); err != nil {
		t.Fatalf("DispatchInput insert_text: %v", err)
	}

	// Wait for the 250ms post-input snapshot fallback to push a fresh JPEG frame.
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		target.mu.Lock()
		cc := target.captureCount
		target.mu.Unlock()
		if cc > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("StreamSSE returned error: %v", err)
	}

	target.mu.Lock()
	ac := target.activateCount
	cc := target.captureCount
	target.mu.Unlock()
	if ac == 0 {
		t.Fatalf("expected Activate to be called for live session, got 0")
	}
	if cc == 0 {
		t.Fatalf("expected CaptureJPEG snapshot fallback after input when screencast is idle, got 0")
	}
	if !strings.Contains(rec.Body.String(), "ZmFrZS1qcGVn") {
		t.Fatalf("expected SSE stream to emit fallback JPEG frame, got: %s", rec.Body.String())
	}
}

type fakeLeaseGuard struct {
	mu           sync.Mutex
	busy         bool
	holder       string
	reason       string
	opHolder     string
	releaseCount int
}

func (g *fakeLeaseGuard) ProfileBusyOwner(_, excludeTaskID string) (string, string, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.busy && g.holder != excludeTaskID {
		return g.holder, g.reason, true
	}
	return "", "", false
}

func (g *fakeLeaseGuard) TryAcquireOperatorLease(_, taskID string, ttl time.Duration) (string, string, time.Time, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.busy && g.holder != taskID {
		return g.holder, g.reason, time.Time{}, false
	}
	g.opHolder = taskID
	return "", "", time.Now().Add(ttl), true
}

func (g *fakeLeaseGuard) ReleaseOperatorLease(_, taskID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.opHolder == taskID {
		g.opHolder = ""
	}
	g.releaseCount++
}

func TestLiveBidirectionalLeaseGuardAndSSEBusyResume(t *testing.T) {
	mgr := NewManager(DefaultConfig(), nil)
	guard := &fakeLeaseGuard{busy: true, holder: "task-csdn", reason: "automation"}
	mgr.SetLeaseGuard(guard)

	target := newMockTarget()
	info, err := mgr.OpenForTask(context.Background(), "task-juejin", "default", target)
	if err != nil {
		t.Fatalf("OpenForTask: %v", err)
	}

	// 1. While profile is busy with task-csdn, DispatchInput must fail with ErrProfileBusy without activating or dispatching.
	err = mgr.DispatchInput(context.Background(), info.Token, InputEvent{Type: "click", NX: 0.5, NY: 0.5})
	if !errors.Is(err, ErrProfileBusy) {
		t.Fatalf("expected ErrProfileBusy while task-csdn active, got: %v", err)
	}
	target.mu.Lock()
	if target.activateCount != 0 || len(target.mouseEvents) != 0 {
		target.mu.Unlock()
		t.Fatalf("expected 0 Activate and 0 mouse events when blocked, got activate=%d mouse=%d", target.activateCount, len(target.mouseEvents))
	}
	target.mu.Unlock()

	// 2. Start StreamSSE while busy: must emit status{busy:true} without activating or starting screencast.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := httptest.NewRecorder()
	done := make(chan error, 1)
	go func() {
		done <- mgr.StreamSSE(ctx, rec, info.Token)
	}()

	time.Sleep(120 * time.Millisecond)
	target.mu.Lock()
	if target.activateCount != 0 {
		target.mu.Unlock()
		t.Fatalf("expected StreamSSE not to Activate tab while busy, got %d", target.activateCount)
	}
	target.mu.Unlock()

	// 3. Release task-csdn: within ~1.2s StreamSSE must transition to idle, Activate tab, and push snapshot frame.
	guard.mu.Lock()
	guard.busy = false
	guard.mu.Unlock()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		target.mu.Lock()
		ac := target.activateCount
		cc := target.captureCount
		target.mu.Unlock()
		if ac > 0 && cc > 0 {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}

	// 4. Interactive input now succeeds and acquires operator lease; release_control releases it.
	if err := mgr.DispatchInput(context.Background(), info.Token, InputEvent{Type: "insert_text", Text: "otp123"}); err != nil {
		t.Fatalf("DispatchInput after free: %v", err)
	}
	guard.mu.Lock()
	holderAfterInput := guard.opHolder
	guard.mu.Unlock()
	if holderAfterInput != "task-juejin" {
		t.Fatalf("expected operator lease held by task-juejin, got %q", holderAfterInput)
	}

	if err := mgr.DispatchInput(context.Background(), info.Token, InputEvent{Type: "release_control"}); err != nil {
		t.Fatalf("DispatchInput release_control: %v", err)
	}
	guard.mu.Lock()
	holderAfterRelease := guard.opHolder
	guard.mu.Unlock()
	if holderAfterRelease != "" {
		t.Fatalf("expected operator lease cleared after release_control, got %q", holderAfterRelease)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("StreamSSE returned error: %v", err)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "event: status") || !strings.Contains(body, `"busy":true`) || !strings.Contains(body, `"busy":false`) {
		t.Fatalf("expected SSE busy->free status transitions, got: %s", body)
	}
}
