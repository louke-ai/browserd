package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"browserd/internal/cdp"
	"browserd/internal/domprune"
	"browserd/internal/kinematics"
	"browserd/internal/stealth"
	"browserd/internal/runtimepaths"
)

// DialogPolicy controls how native JS alert/confirm/prompt/beforeunload dialogs are handled.
type DialogPolicy struct {
	Mode              string // "dismiss" (default) or "accept"
	PromptText        string
	BlockBeforeUnload bool // When false (default), beforeunload dialogs are always accepted so tabs can close cleanly.
}

type tabEntry struct {
	targetID    string
	alias       string
	client      *cdp.Client
	unsubDialog func()
}

// ErrStaleRef indicates a ref index no longer matches the current page snapshot or detached from DOM.
var ErrStaleRef = errors.New("E_STALE_REF")

// Session represents an active browser context attached to a task (supporting multi-tab, frames, and dialogs).
type Session struct {
	TaskID          string
	Profile         string
	CDPClient       *cdp.Client
	lastURL         string
	CurrentMousePos kinematics.Point
	LastPruned      *domprune.PruneResult
	LastMarks       map[int]domprune.VisualMark
	lastRefSource   string // "ax" or "som"
	snapshotSeq     int64

	browser         *BrowserInstance
	stealthCfg      stealth.Config
	tabs             []*tabEntry
	activeTabIdx     int
	activeFrameID    string
	activeFrameLabel string
	activeContextID  int64
	dialogMu        sync.RWMutex
	dialogPolicy    DialogPolicy
	mu              sync.Mutex
}

func newSession(taskID string, browser *BrowserInstance, targetID string, client *cdp.Client) *Session {
	return newSessionWithOptions(taskID, DefaultProfile, stealth.DefaultConfig(), browser, targetID, client)
}

func newSessionWithOptions(taskID, profile string, stealthCfg stealth.Config, browser *BrowserInstance, targetID string, client *cdp.Client) *Session {
	if strings.TrimSpace(profile) == "" {
		profile = DefaultProfile
	}
	s := &Session{
		TaskID:          taskID,
		Profile:         profile,
		CDPClient:       client,
		CurrentMousePos: kinematics.Point{X: 100, Y: 100},
		browser:         browser,
		stealthCfg:      stealthCfg,
		dialogPolicy:    DialogPolicy{Mode: "dismiss"},
	}
	entry := &tabEntry{
		targetID: targetID,
		alias:    "main",
		client:   client,
	}
	s.tabs = []*tabEntry{entry}
	s.activeTabIdx = 0
	s.attachDialogHandler(entry)
	s.applyStealthToClient(client)
	return s
}

func (s *Session) applyStealthToClient(client *cdp.Client) {
	if client == nil || s.stealthCfg.EffectiveLevel() == stealth.LevelOff {
		return
	}
	var ver cdp.BrowserVersion
	if s.browser != nil {
		ver = s.browser.Version
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = stealth.ApplyToTarget(ctx, client, ver, s.stealthCfg, s.Profile)
}

// ProbeStealth runs a read-only anti-detection fingerprint diagnostic against the active page target.
func (s *Session) ProbeStealth(ctx context.Context) (*stealth.ProbeReport, error) {
	s.mu.Lock()
	client := s.CDPClient
	cfg := s.stealthCfg
	s.mu.Unlock()
	if client == nil {
		return nil, fmt.Errorf("session has no active CDP client")
	}
	return stealth.ProbeTarget(ctx, client, cfg)
}

// ActiveClient returns the currently active tab's CDP client safely.
func (s *Session) ActiveClient() *cdp.Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.CDPClient
}

// CaptureJPEG captures a JPEG screenshot of the current viewport (used as live view initial frame fallback).
func (s *Session) CaptureJPEG(ctx context.Context, quality int) (string, error) {
	if quality < 10 || quality > 100 {
		quality = 65
	}
	s.mu.Lock()
	client := s.CDPClient
	s.mu.Unlock()
	if client == nil {
		return "", fmt.Errorf("session has no active CDP client")
	}
	var res struct {
		Data string `json:"data"`
	}
	if err := client.Call(ctx, "Page.captureScreenshot", map[string]any{
		"format":  "jpeg",
		"quality": quality,
	}, &res); err != nil {
		return "", err
	}
	return res.Data, nil
}

// StartScreencast initiates CDP Page.startScreencast on the active tab and returns the frame event channel.
func (s *Session) StartScreencast(ctx context.Context, quality, maxWidth, maxHeight, everyNthFrame int) (<-chan json.RawMessage, func(), error) {
	// Ensure the target tab is focused/active so Chromium's compositor emits screencast frames.
	_ = s.Activate(ctx)

	s.mu.Lock()
	client := s.CDPClient
	s.mu.Unlock()
	if client == nil {
		return nil, nil, fmt.Errorf("session has no active CDP client")
	}
	ch, unsub := client.Subscribe("Page.screencastFrame")
	params := map[string]any{
		"format":        "jpeg",
		"quality":       quality,
		"maxWidth":      maxWidth,
		"maxHeight":     maxHeight,
		"everyNthFrame": everyNthFrame,
	}
	if err := client.Call(ctx, "Page.startScreencast", params, nil); err != nil {
		unsub()
		return nil, nil, fmt.Errorf("start screencast: %w", err)
	}
	stop := func() {
		unsub()
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = client.Call(stopCtx, "Page.stopScreencast", nil, nil)
	}
	return ch, stop, nil
}

// AckScreencastFrame acknowledges a delivered CDP screencast frame to keep frames flowing.
func (s *Session) AckScreencastFrame(ctx context.Context, sessionID int) error {
	client := s.ActiveClient()
	if client == nil {
		return fmt.Errorf("session has no active CDP client")
	}
	return client.Call(ctx, "Page.screencastFrameAck", map[string]any{"sessionId": sessionID}, nil)
}

// DispatchRawMouseEvent dispatches a CDP Input.dispatchMouseEvent directly and updates CurrentMousePos.
func (s *Session) DispatchRawMouseEvent(ctx context.Context, params map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.CDPClient == nil {
		return fmt.Errorf("session has no active CDP client")
	}
	if x, ok := params["x"].(float64); ok {
		if y, okY := params["y"].(float64); okY {
			s.CurrentMousePos = kinematics.Point{X: x, Y: y}
		}
	}
	return s.CDPClient.Call(ctx, "Input.dispatchMouseEvent", params, nil)
}

// DispatchRawKeyEvent dispatches a CDP Input.dispatchKeyEvent directly.
func (s *Session) DispatchRawKeyEvent(ctx context.Context, params map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.CDPClient == nil {
		return fmt.Errorf("session has no active CDP client")
	}
	return s.CDPClient.Call(ctx, "Input.dispatchKeyEvent", params, nil)
}

// InsertText inserts arbitrary UTF-8 text (including IME/CJK/OTP strings) into the currently focused element.
func (s *Session) InsertText(ctx context.Context, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.CDPClient == nil {
		return fmt.Errorf("session has no active CDP client")
	}
	return s.CDPClient.Call(ctx, "Input.insertText", map[string]any{"text": text}, nil)
}

// CurrentPageMeta fetches current URL, title, and CSS layout viewport size without Runtime.enable.
func (s *Session) CurrentPageMeta(ctx context.Context) (pageURL, title string, width, height float64) {
	client := s.ActiveClient()
	if client == nil {
		return s.PageURL(), "", 0, 0
	}
	pageURL, _ = client.EvalStringInContext(ctx, 0, `window.location.href || ""`)
	title, _ = client.EvalStringInContext(ctx, 0, `document.title || ""`)
	var metrics struct {
		CSSLayoutViewport struct {
			ClientWidth  float64 `json:"clientWidth"`
			ClientHeight float64 `json:"clientHeight"`
		} `json:"cssLayoutViewport"`
		LayoutViewport struct {
			ClientWidth  float64 `json:"clientWidth"`
			ClientHeight float64 `json:"clientHeight"`
		} `json:"layoutViewport"`
	}
	if err := client.Call(ctx, "Page.getLayoutMetrics", nil, &metrics); err == nil {
		width = metrics.CSSLayoutViewport.ClientWidth
		height = metrics.CSSLayoutViewport.ClientHeight
		if width <= 0 || height <= 0 {
			width = metrics.LayoutViewport.ClientWidth
			height = metrics.LayoutViewport.ClientHeight
		}
	}
	if pageURL == "" {
		pageURL = s.PageURL()
	}
	return pageURL, title, width, height
}

func (s *Session) activeClientAndContext() (*cdp.Client, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.CDPClient, s.activeContextID
}

// ActiveFrame returns a human-readable label (CSS selector, URL substring, or CDP frame ID)
// when the session is currently scoped inside a child iframe, or "" when on the main document.
func (s *Session) ActiveFrame() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeFrameID == "" {
		return ""
	}
	if s.activeFrameLabel != "" {
		return s.activeFrameLabel
	}
	return s.activeFrameID
}

// ResetFrame resets the active frame context back to the top-level document.
func (s *Session) ResetFrame() {
	s.mu.Lock()
	s.activeFrameID = ""
	s.activeFrameLabel = ""
	s.activeContextID = 0
	s.mu.Unlock()
}

// SwitchFrame switches execution context into a matching iframe or back to main document.
func (s *Session) SwitchFrame(ctx context.Context, frameSelector, urlContains string, main bool) error {
	if main {
		s.ResetFrame()
		return nil
	}
	s.mu.Lock()
	client := s.CDPClient
	s.mu.Unlock()

	frameID, ctxID, err := client.ResolveFrameContext(ctx, frameSelector, urlContains)
	if err != nil {
		return err
	}
	label := strings.TrimSpace(frameSelector)
	if label == "" {
		label = strings.TrimSpace(urlContains)
	}
	if label == "" {
		label = frameID
	}
	s.mu.Lock()
	s.activeFrameID = frameID
	s.activeFrameLabel = label
	s.activeContextID = ctxID
	s.mu.Unlock()
	return nil
}

// GoHistory navigates backward (delta < 0) or forward (delta > 0) in tab history.
func (s *Session) GoHistory(ctx context.Context, delta int) error {
	s.mu.Lock()
	client := s.CDPClient
	s.activeFrameID = ""
	s.activeFrameLabel = ""
	s.activeContextID = 0
	s.mu.Unlock()

	var hist struct {
		CurrentIndex int `json:"currentIndex"`
		Entries      []struct {
			ID  int    `json:"id"`
			URL string `json:"url"`
		} `json:"entries"`
	}
	if err := client.Call(ctx, "Page.getNavigationHistory", nil, &hist); err != nil {
		return fmt.Errorf("get navigation history: %w", err)
	}
	targetIdx := hist.CurrentIndex + delta
	if targetIdx < 0 || targetIdx >= len(hist.Entries) {
		return fmt.Errorf("navigation history index %d out of range [0,%d)", targetIdx, len(hist.Entries))
	}
	entry := hist.Entries[targetIdx]
	if err := client.Call(ctx, "Page.navigateToHistoryEntry", map[string]any{"entryId": entry.ID}, nil); err != nil {
		return fmt.Errorf("navigate history entry: %w", err)
	}
	s.mu.Lock()
	s.lastURL = entry.URL
	s.mu.Unlock()
	return nil
}

// WaitPageSettle waits until document.readyState is complete/interactive and DOM signature
// remains stable for settleDuration (bounded by timeout).
func (s *Session) WaitPageSettle(ctx context.Context, settleDuration, timeout time.Duration) error {
	if settleDuration <= 0 {
		settleDuration = 500 * time.Millisecond
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	deadline := time.Now().Add(timeout)
	var lastSig string
	var stableSince time.Time
	for {
		client, ctxID := s.activeClientAndContext()
		sig, err := client.GetPageSettleSignature(ctx, ctxID)
		if err == nil && (strings.HasPrefix(sig, "complete|") || strings.HasPrefix(sig, "interactive|")) {
			if sig == lastSig {
				if time.Since(stableSince) >= settleDuration {
					return nil
				}
			} else {
				lastSig = sig
				stableSince = time.Now()
			}
		}
		if time.Now().After(deadline) {
			return nil // Best-effort settle: do not hard-fail on continuously animating pages
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// HumanClickButton performs mouse click at coordinates with configurable button, click count, and human trajectory.
func (s *Session) HumanClickButton(ctx context.Context, targetX, targetY, targetW, targetH float64, button string, clickCount int, human bool) error {
	if button == "" {
		button = "left"
	}
	if clickCount <= 0 {
		clickCount = 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if human {
		targetCenter := kinematics.Point{X: targetX, Y: targetY}
		trajectory := kinematics.GenerateHumanTrajectory(s.CurrentMousePos, targetCenter, targetW, targetH)
		for _, step := range trajectory {
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}
			_ = s.CDPClient.Call(ctx, "Input.dispatchMouseEvent", map[string]any{
				"type": "mouseMoved",
				"x":    step.Point.X,
				"y":    step.Point.Y,
			}, nil)
			s.CurrentMousePos = step.Point
			time.Sleep(step.Delay)
		}
		// Clamp final click point inside the target bounding box so trajectory jitter never misses small controls.
		maxDX := targetW * 0.45
		maxDY := targetH * 0.45
		if maxDX <= 0 || maxDY <= 0 ||
			absDiff(s.CurrentMousePos.X, targetX) > maxDX ||
			absDiff(s.CurrentMousePos.Y, targetY) > maxDY {
			_ = s.CDPClient.Call(ctx, "Input.dispatchMouseEvent", map[string]any{
				"type": "mouseMoved",
				"x":    targetX,
				"y":    targetY,
			}, nil)
			s.CurrentMousePos = targetCenter
		}
	} else {
		_ = s.CDPClient.Call(ctx, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseMoved",
			"x":    targetX,
			"y":    targetY,
		}, nil)
		s.CurrentMousePos = kinematics.Point{X: targetX, Y: targetY}
	}

	for c := 1; c <= clickCount; c++ {
		if err := s.CDPClient.Call(ctx, "Input.dispatchMouseEvent", map[string]any{
			"type":       "mousePressed",
			"button":     button,
			"x":          s.CurrentMousePos.X,
			"y":          s.CurrentMousePos.Y,
			"clickCount": c,
		}, nil); err != nil {
			return fmt.Errorf("mouse down: %w", err)
		}
		time.Sleep(time.Duration(50+time.Now().UnixNano()%30) * time.Millisecond)
		if err := s.CDPClient.Call(ctx, "Input.dispatchMouseEvent", map[string]any{
			"type":       "mouseReleased",
			"button":     button,
			"x":          s.CurrentMousePos.X,
			"y":          s.CurrentMousePos.Y,
			"clickCount": c,
		}, nil); err != nil {
			return fmt.Errorf("mouse up: %w", err)
		}
		if c < clickCount {
			time.Sleep(60 * time.Millisecond)
		}
	}
	return nil
}

// DragBetween drags mouse pointer smoothly from (fromX, fromY) to (toX, toY).
func (s *Session) DragBetween(ctx context.Context, fromX, fromY, toX, toY float64, steps int) error {
	if steps <= 0 {
		steps = 12
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.CDPClient.Call(ctx, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseMoved", "x": fromX, "y": fromY,
	}, nil); err != nil {
		return fmt.Errorf("drag move start: %w", err)
	}
	if err := s.CDPClient.Call(ctx, "Input.dispatchMouseEvent", map[string]any{
		"type": "mousePressed", "button": "left", "x": fromX, "y": fromY, "clickCount": 1,
	}, nil); err != nil {
		return fmt.Errorf("drag press: %w", err)
	}
	for i := 1; i <= steps; i++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		t := float64(i) / float64(steps)
		x := fromX + (toX-fromX)*t
		y := fromY + (toY-fromY)*t
		_ = s.CDPClient.Call(ctx, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseMoved", "button": "left", "buttons": 1, "x": x, "y": y,
		}, nil)
		s.CurrentMousePos = kinematics.Point{X: x, Y: y}
		time.Sleep(18 * time.Millisecond)
	}
	if err := s.CDPClient.Call(ctx, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseReleased", "button": "left", "x": toX, "y": toY, "clickCount": 1,
	}, nil); err != nil {
		return fmt.Errorf("drag release: %w", err)
	}
	return nil
}

// PageURL returns the last URL requested through this session.
func (s *Session) PageURL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastURL
}

// Navigate points the page to targetURL with the default settle delay (1500ms).
func (s *Session) NavigateDefault(ctx context.Context, targetURL string) error {
	return s.NavigateWithWait(ctx, targetURL, 0)
}

// NavigateWithWait points the page to targetURL and waits waitMs milliseconds (default 1500ms, max 15000ms)
// so callers can adapt to fast static pages or slower SPA editors without hardcoding per-site logic.
func (s *Session) NavigateWithWait(ctx context.Context, targetURL string, waitMs int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	params := map[string]interface{}{"url": targetURL}
	if err := s.CDPClient.Call(ctx, "Page.navigate", params, nil); err != nil {
		return fmt.Errorf("page navigate: %w", err)
	}
	s.lastURL = targetURL
	s.activeFrameID = ""
	s.activeFrameLabel = ""
	s.activeContextID = 0
	s.LastPruned = nil
	s.LastMarks = nil
	s.lastRefSource = ""
	if waitMs <= 0 {
		waitMs = 1500
	}
	if waitMs > 15000 {
		waitMs = 15000
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Duration(waitMs) * time.Millisecond):
	}
	return nil
}

// HumanClick performs an authentic human-like mouse movement and click.
func (s *Session) HumanClick(ctx context.Context, targetX, targetY, targetW, targetH float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	targetCenter := kinematics.Point{X: targetX, Y: targetY}
	trajectory := kinematics.GenerateHumanTrajectory(s.CurrentMousePos, targetCenter, targetW, targetH)

	for _, step := range trajectory {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		moveParams := map[string]interface{}{
			"type": "mouseMoved",
			"x":    step.Point.X,
			"y":    step.Point.Y,
		}
		_ = s.CDPClient.Call(ctx, "Input.dispatchMouseEvent", moveParams, nil)
		s.CurrentMousePos = step.Point
		time.Sleep(step.Delay)
	}

	// Press mouse button with physiological delay (mean ~70ms)
	downParams := map[string]interface{}{
		"type":       "mousePressed",
		"button":     "left",
		"x":          s.CurrentMousePos.X,
		"y":          s.CurrentMousePos.Y,
		"clickCount": 1,
	}
	if err := s.CDPClient.Call(ctx, "Input.dispatchMouseEvent", downParams, nil); err != nil {
		return fmt.Errorf("mouse down: %w", err)
	}

	time.Sleep(time.Duration(60+time.Duration(time.Now().UnixNano()%30)) * time.Millisecond)

	upParams := map[string]interface{}{
		"type":       "mouseReleased",
		"button":     "left",
		"x":          s.CurrentMousePos.X,
		"y":          s.CurrentMousePos.Y,
		"clickCount": 1,
	}
	if err := s.CDPClient.Call(ctx, "Input.dispatchMouseEvent", upParams, nil); err != nil {
		return fmt.Errorf("mouse up: %w", err)
	}

	return nil
}

// HumanClickRef clicks an element by its reference index ([1], [2], ...), resolving
// LastSnapshotID returns the latest AXTree snapshot_id (e.g. "s3"), or "" if none yet.
func (s *Session) LastSnapshotID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.LastPruned == nil {
		return ""
	}
	return s.LastPruned.SnapshotID
}

// ActiveFrameLabel returns the active iframe label/ID, or "" when on the main document.
func (s *Session) ActiveFrameLabel() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeFrameID == "" {
		return ""
	}
	if s.activeFrameLabel != "" {
		return s.activeFrameLabel
	}
	return s.activeFrameID
}

// ValidateSnapshotID checks whether expected matches the current AXTree snapshot_id.
// Empty expected skips validation for backward compatibility.
func (s *Session) ValidateSnapshotID(expected string) error {
	expected = strings.TrimSpace(expected)
	if expected == "" {
		return nil
	}
	cur := s.LastSnapshotID()
	if cur != "" && cur != expected {
		return fmt.Errorf("%w: expected snapshot_id=%q but current page is %q; re-read the latest ax_tree", ErrStaleRef, expected, cur)
	}
	return nil
}

// ClickRef clicks a target by ref index (AXTree or SoM), supporting optional snapshot_id
// staleness validation and fast/human click modes.
func (s *Session) ClickRef(ctx context.Context, ref int, button string, clickCount int, human bool, expectedSnapshotID string) error {
	if err := s.ValidateSnapshotID(expectedSnapshotID); err != nil {
		return err
	}
	if button == "" {
		button = "left"
	}
	if clickCount <= 0 {
		clickCount = 1
	}

	s.mu.Lock()
	src := s.lastRefSource
	if src == "som" && s.LastMarks != nil {
		if mark, ok := s.LastMarks[ref]; ok {
			s.mu.Unlock()
			if human && button == "left" && clickCount == 1 && strings.TrimSpace(mark.Selector) != "" && strings.TrimSpace(mark.Frame) == "" {
				if err := s.ClickSelector(ctx, mark.Selector); err == nil {
					return nil
				}
			}
			return s.HumanClickButton(ctx, mark.X+mark.W/2, mark.Y+mark.H/2, mark.W, mark.H, button, clickCount, human)
		}
		s.mu.Unlock()
		return fmt.Errorf("%w: ref index [%d] not found in current visual marks", ErrStaleRef, ref)
	}
	if s.LastPruned == nil || s.LastPruned.RefMap == nil {
		s.mu.Unlock()
		return fmt.Errorf("%w: no pruned tree or visual marks available; call ax_tree or capture_marks first", ErrStaleRef)
	}
	node, ok := s.LastPruned.RefMap[ref]
	s.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: ref index [%d] not found in current page tree", ErrStaleRef, ref)
	}

	// Fetch physical bounding quads for the backend DOM node
	quads, err := s.CDPClient.GetContentQuads(ctx, node.BackendNodeID)
	if err != nil || len(quads) == 0 {
		_ = s.CDPClient.ScrollIntoViewIfNeeded(ctx, node.BackendNodeID)
		quads, err = s.CDPClient.GetContentQuads(ctx, node.BackendNodeID)
		if err != nil || len(quads) == 0 {
			return fmt.Errorf("%w: element [%d] quads not found or detached from DOM: %v", ErrStaleRef, ref, err)
		}
	}

	box := quads[0]
	return s.HumanClickButton(ctx, box.CenterX, box.CenterY, box.Width, box.Height, button, clickCount, human)
}

// HumanClickRef clicks a target by ref index using human-like mouse kinematics
// against whichever of SoM (capture_marks) or AXTree (ax_tree) was invoked most recently.
func (s *Session) HumanClickRef(ctx context.Context, ref int) error {
	return s.ClickRef(ctx, ref, "left", 1, true, "")
}

// ClickSelector locates an element by CSS selector, scrolls it into view, and clicks it.
func (s *Session) ClickSelector(ctx context.Context, selector string) error {
	backendID, err := s.CDPClient.QuerySelectorBackendNode(ctx, selector)
	if err != nil {
		return err
	}
	quads, err := s.CDPClient.GetContentQuads(ctx, backendID)
	if err != nil || len(quads) == 0 {
		_ = s.CDPClient.ScrollIntoViewIfNeeded(ctx, backendID)
		quads, err = s.CDPClient.GetContentQuads(ctx, backendID)
		if err != nil || len(quads) == 0 {
			return s.CDPClient.Focus(ctx, backendID)
		}
	}
	box := quads[0]
	return s.HumanClick(ctx, box.CenterX, box.CenterY, box.Width, box.Height)
}

// HumanType simulates biological typing for short single-line inputs, and uses a single
// CDP Input.insertText call for long or multi-line text (such as articles or code blocks)
// to preserve exact ordering, UTF-8/newlines, and avoid caret resets in rich-text editors.
func (s *Session) HumanType(ctx context.Context, text string, allowTypos bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	runes := []rune(text)
	if len(runes) > 80 || strings.ContainsAny(text, "\r\n") {
		if err := s.CDPClient.InsertText(ctx, text); err != nil {
			return fmt.Errorf("insert text: %w", err)
		}
		return nil
	}

	events := kinematics.GenerateTypingSequence(text, allowTypos)
	for _, evt := range events {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		if evt.Delay > 0 {
			time.Sleep(evt.Delay)
		}

		params := map[string]interface{}{
			"type":                  evt.Type,
			"key":                   evt.Key,
			"code":                  evt.Code,
			"text":                  evt.Text,
			"unmodifiedText":        evt.UnmodifiedText,
			"windowsVirtualKeyCode": evt.WindowsVirtualKeyCode,
			"nativeVirtualKeyCode":  evt.NativeVirtualKeyCode,
		}
		_ = s.CDPClient.Call(ctx, "Input.dispatchKeyEvent", params, nil)
	}

	return nil
}

// PrunePage captures the accessibility tree and prunes it (<800 tokens), enriching unnamed
// text inputs with DOM placeholder hints and listing any file upload inputs on the page.
func (s *Session) PrunePage(ctx context.Context) (*domprune.PruneResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	nodes, err := s.CDPClient.GetFullAXTree(ctx, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("get ax tree: %w", err)
	}

	pruned := domprune.PruneAXTree(nodes)

	// Enrich unnamed textbox/searchbox lines with DOM placeholder hints if available
	for _, node := range pruned.Nodes {
		if (node.Role == "textbox" || node.Role == "searchbox") && node.Name == "" && node.BackendNodeID > 0 {
			if ph := s.CDPClient.GetNodePlaceholder(ctx, node.BackendNodeID); ph != "" {
				if r := []rune(ph); len(r) > 50 {
					ph = string(r[:47]) + "..."
				}
				oldLine := fmt.Sprintf("[%d] <%s>", node.RefIndex, node.Role)
				newLine := fmt.Sprintf("[%d] <%s> placeholder=%q", node.RefIndex, node.Role, ph)
				pruned.FormattedText = strings.Replace(pruned.FormattedText, oldLine, newLine, 1)
				node.Description = ph
			}
		}
	}

	// Append generic file upload input selectors and embedded iframes if present in the DOM
	var extra strings.Builder
	if fileInputs, fErr := s.CDPClient.QueryFileInputs(ctx); fErr == nil && len(fileInputs) > 0 {
		for _, fi := range fileInputs {
			if fi.Accept != "" {
				extra.WriteString(fmt.Sprintf("[file-input] selector=%q accept=%q\n", fi.Selector, fi.Accept))
			} else {
				extra.WriteString(fmt.Sprintf("[file-input] selector=%q\n", fi.Selector))
			}
		}
	}
	if iframes, iErr := s.CDPClient.QueryIframes(ctx); iErr == nil && len(iframes) > 0 {
		for _, fr := range iframes {
			line := fmt.Sprintf("[iframe] selector=%q", fr.Selector)
			if fr.Title != "" {
				line += fmt.Sprintf(" title=%q", fr.Title)
			}
			if fr.Src != "" {
				line += fmt.Sprintf(" src=%q", fr.Src)
			}
			extra.WriteString(line + "\n")
		}
	}
	if extra.Len() > 0 {
		pruned.FormattedText = pruned.FormattedText + extra.String()
	}

	s.snapshotSeq++
	pruned.SnapshotID = fmt.Sprintf("s%d", s.snapshotSeq)

	// Prepend compact page metadata header (zero extra CDP round-trips)
	var headerParts []string
	headerParts = append(headerParts, fmt.Sprintf("snapshot_id=%s", pruned.SnapshotID))
	if strings.TrimSpace(s.lastURL) != "" {
		headerParts = append(headerParts, fmt.Sprintf("url=%q", s.lastURL))
	}
	if s.activeFrameID != "" {
		af := s.activeFrameLabel
		if af == "" {
			af = s.activeFrameID
		}
		headerParts = append(headerParts, fmt.Sprintf("active_frame=%q", af))
	}
	if len(headerParts) > 0 {
		pruned.FormattedText = "[page] " + strings.Join(headerParts, " ") + "\n" + pruned.FormattedText
	}
	pruned.Digest = domprune.ComputeTextDigest(pruned.FormattedText)
	pruned.EstimatedTokens = len(pruned.FormattedText) / 4
	if pruned.EstimatedTokens < 1 && len(pruned.FormattedText) > 0 {
		pruned.EstimatedTokens = 1
	}

	s.LastPruned = pruned
	s.lastRefSource = "ax"
	return pruned, nil
}

// CaptureScreenshot captures a JPEG screenshot of the current page.
func (s *Session) CaptureScreenshot(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var res struct {
		Data string `json:"data"` // base64 JPEG
	}
	params := map[string]interface{}{
		"format":  "jpeg",
		"quality": 75,
	}
	if err := s.CDPClient.Call(ctx, "Page.captureScreenshot", params, &res); err != nil {
		return "", fmt.Errorf("capture screenshot: %w", err)
	}
	return res.Data, nil
}

// DetectCaptcha checks if the current page contains CAPTCHA or anti-bot indicators using default keywords.
func (s *Session) DetectCaptcha(ctx context.Context) (bool, string) {
	return s.DetectCaptchaWithKeywords(ctx, nil)
}

// DetectCaptchaWithKeywords checks if the current page's pruned AXTree contains any of the supplied
// keywords (falling back to a basic default list when customKeywords is empty).
func (s *Session) DetectCaptchaWithKeywords(ctx context.Context, customKeywords []string) (bool, string) {
	pruned, err := s.PrunePage(ctx)
	if err != nil || pruned == nil {
		return false, ""
	}

	keywords := customKeywords
	if len(keywords) == 0 {
		keywords = []string{
			"captcha",
			"geetest",
			"turnstile",
			"verify you are human",
			"\u4eba\u673a\u9a8c\u8bc1",
			"\u5b89\u5168\u9a8c\u8bc1",
			"\u70b9\u51fb\u5b8c\u6210\u9a8c\u8bc1",
			"\u6ed1\u52a8\u9a8c\u8bc1",
		}
	}
	textLower := strings.ToLower(pruned.FormattedText)

	for _, kw := range keywords {
		needle := strings.ToLower(strings.TrimSpace(kw))
		if needle != "" && strings.Contains(textLower, needle) {
			return true, fmt.Sprintf("captcha detected matching keyword %q", kw)
		}
	}
	return false, ""
}

// Replay StepExecutor interface implementation
func findPrunedNode(nodes []*domprune.PrunedNode, role, name string) *domprune.PrunedNode {
	// Pass 1: exact name match (prevents "发布" from matching "发布设置")
	for _, node := range nodes {
		if (role == "" || strings.EqualFold(node.Role, role)) && (name == "" || strings.EqualFold(strings.TrimSpace(node.Name), strings.TrimSpace(name))) {
			return node
		}
	}
	// Pass 2: substring fallback
	if name != "" {
		lowerName := strings.ToLower(strings.TrimSpace(name))
		for _, node := range nodes {
			if (role == "" || strings.EqualFold(node.Role, role)) && strings.Contains(strings.ToLower(node.Name), lowerName) {
				return node
			}
		}
	}
	return nil
}

func (s *Session) ExecuteClick(ctx context.Context, role, name, selector string) error {
	if strings.TrimSpace(selector) != "" {
		return s.ClickSelector(ctx, selector)
	}
	pruned, err := s.PrunePage(ctx)
	if err != nil {
		return err
	}
	if node := findPrunedNode(pruned.Nodes, role, name); node != nil {
		return s.HumanClickRef(ctx, node.RefIndex)
	}
	return fmt.Errorf("click target %s:%s not found in pruned AX tree", role, name)
}

func (s *Session) ExecuteType(ctx context.Context, role, name, selector, text string) error {
	return s.ExecuteTypeWithOptions(ctx, role, name, selector, text, false, false)
}

// ExecuteTypeWithOptions focuses the target element, optionally clears it (Ctrl+A + Backspace),
// optionally loads UTF-8 text from a local file, and types/inserts the text.
func (s *Session) ExecuteTypeWithOptions(ctx context.Context, role, name, selector, text string, clearFirst, fromFile bool) error {
	if fromFile {
		cleanPath := filepath.Clean(strings.TrimSpace(text))
		if !filepath.IsAbs(cleanPath) {
			return fmt.Errorf("type from_file requires an absolute local file path")
		}
		info, err := os.Stat(cleanPath)
		if err != nil {
			return fmt.Errorf("inspect type file: %w", err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("type from_file requires a regular file")
		}
		raw, err := os.ReadFile(cleanPath)
		if err != nil {
			return fmt.Errorf("read type file: %w", err)
		}
		text = string(raw)
	}
	if strings.TrimSpace(selector) != "" {
		if err := s.ClickSelector(ctx, selector); err != nil {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	} else if role != "" || name != "" {
		pruned, err := s.PrunePage(ctx)
		if err != nil {
			return err
		}
		node := findPrunedNode(pruned.Nodes, role, name)
		if node == nil {
			return fmt.Errorf("type target %s:%s not found in pruned AX tree", role, name)
		}
		if err := s.HumanClickRef(ctx, node.RefIndex); err != nil {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
	if clearFirst {
		if err := s.ExecutePressKey(ctx, "Control+a"); err != nil {
			return fmt.Errorf("clear_first select all: %w", err)
		}
		if err := s.ExecutePressKey(ctx, "Backspace"); err != nil {
			return fmt.Errorf("clear_first backspace: %w", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return s.HumanType(ctx, text, false)
}

// ExecuteWaitForSelector polls the DOM until selector satisfies state ("attached", "visible", "hidden").
func (s *Session) ExecuteWaitForSelector(ctx context.Context, selector, state string, timeout time.Duration) error {
	if strings.TrimSpace(selector) == "" {
		return fmt.Errorf("wait_for_selector requires a CSS selector")
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if timeout > 30*time.Second {
		timeout = 30 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		s.mu.Lock()
		ok, err := s.CDPClient.IsSelectorState(ctx, selector, state)
		s.mu.Unlock()
		if err == nil && ok {
			return nil
		}
		if time.Now().After(deadline) {
			if state == "" {
				state = "attached"
			}
			return fmt.Errorf("wait_for_selector timed out after %v waiting for %q to be %s", timeout, selector, state)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

type keySpec struct {
	key  string
	code string
	vk   int
	text string
}

func resolveKeySpec(raw string) keySpec {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "enter", "return":
		return keySpec{key: "Enter", code: "Enter", vk: 13, text: "\r"}
	case "escape", "esc":
		return keySpec{key: "Escape", code: "Escape", vk: 27}
	case "tab":
		return keySpec{key: "Tab", code: "Tab", vk: 9}
	case "backspace":
		return keySpec{key: "Backspace", code: "Backspace", vk: 8}
	case "delete", "del":
		return keySpec{key: "Delete", code: "Delete", vk: 46}
	case "space", " ":
		return keySpec{key: " ", code: "Space", vk: 32, text: " "}
	case "arrowup", "up":
		return keySpec{key: "ArrowUp", code: "ArrowUp", vk: 38}
	case "arrowdown", "down":
		return keySpec{key: "ArrowDown", code: "ArrowDown", vk: 40}
	case "arrowleft", "left":
		return keySpec{key: "ArrowLeft", code: "ArrowLeft", vk: 37}
	case "arrowright", "right":
		return keySpec{key: "ArrowRight", code: "ArrowRight", vk: 39}
	case "home":
		return keySpec{key: "Home", code: "Home", vk: 36}
	case "end":
		return keySpec{key: "End", code: "End", vk: 35}
	case "pageup":
		return keySpec{key: "PageUp", code: "PageUp", vk: 33}
	case "pagedown":
		return keySpec{key: "PageDown", code: "PageDown", vk: 34}
	default:
		trimmed := strings.TrimSpace(raw)
		if len(trimmed) == 1 {
			ch := trimmed[0]
			upper := strings.ToUpper(trimmed)
			vk := int(upper[0])
			code := "Key" + upper
			if ch >= '0' && ch <= '9' {
				code = "Digit" + trimmed
			}
			return keySpec{key: trimmed, code: code, vk: vk, text: trimmed}
		}
		return keySpec{key: trimmed, code: trimmed}
	}
}

// ExecutePressKey dispatches a single key or modifier combo (e.g. "Enter", "Escape", "Control+a").
func (s *Session) ExecutePressKey(ctx context.Context, keyCombo string) error {
	if strings.TrimSpace(keyCombo) == "" {
		return fmt.Errorf("press_key requires a non-empty key")
	}
	parts := strings.Split(keyCombo, "+")
	modifiers := 0
	keyPart := parts[len(parts)-1]
	for _, mod := range parts[:len(parts)-1] {
		switch strings.ToLower(strings.TrimSpace(mod)) {
		case "alt":
			modifiers |= 1
		case "control", "ctrl":
			modifiers |= 2
		case "meta", "cmd", "command":
			modifiers |= 4
		case "shift":
			modifiers |= 8
		}
	}
	spec := resolveKeySpec(keyPart)

	s.mu.Lock()
	defer s.mu.Unlock()

	down := map[string]any{
		"type":                  "rawKeyDown",
		"key":                   spec.key,
		"code":                  spec.code,
		"modifiers":             modifiers,
		"windowsVirtualKeyCode": spec.vk,
		"nativeVirtualKeyCode":  spec.vk,
	}
	if spec.text != "" && modifiers == 0 {
		down["type"] = "keyDown"
		down["text"] = spec.text
		down["unmodifiedText"] = spec.text
	}
	if err := s.CDPClient.Call(ctx, "Input.dispatchKeyEvent", down, nil); err != nil {
		return fmt.Errorf("press_key down %q: %w", keyCombo, err)
	}
	up := map[string]any{
		"type":                  "keyUp",
		"key":                   spec.key,
		"code":                  spec.code,
		"modifiers":             modifiers,
		"windowsVirtualKeyCode": spec.vk,
		"nativeVirtualKeyCode":  spec.vk,
	}
	if err := s.CDPClient.Call(ctx, "Input.dispatchKeyEvent", up, nil); err != nil {
		return fmt.Errorf("press_key up %q: %w", keyCombo, err)
	}
	return nil
}

// ExecuteScroll scrolls a selector into view or scrolls the window ("top", "bottom", or pixels).
func (s *Session) ExecuteScroll(ctx context.Context, selector, target string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.CDPClient.Scroll(ctx, selector, target)
}

// ExecuteHover moves the mouse cursor over an element without clicking it.
func (s *Session) ExecuteHover(ctx context.Context, role, name, selector string) error {
	var backendID int64
	if strings.TrimSpace(selector) != "" {
		var err error
		backendID, err = s.CDPClient.QuerySelectorBackendNode(ctx, selector)
		if err != nil {
			return err
		}
	} else {
		pruned, err := s.PrunePage(ctx)
		if err != nil {
			return err
		}
		node := findPrunedNode(pruned.Nodes, role, name)
		if node == nil {
			return fmt.Errorf("hover target %s:%s not found in pruned AX tree", role, name)
		}
		backendID = node.BackendNodeID
	}
	quads, err := s.CDPClient.GetContentQuads(ctx, backendID)
	if err != nil || len(quads) == 0 {
		_ = s.CDPClient.ScrollIntoViewIfNeeded(ctx, backendID)
		quads, err = s.CDPClient.GetContentQuads(ctx, backendID)
		if err != nil || len(quads) == 0 {
			return fmt.Errorf("hover target quads not found: %w", err)
		}
	}
	box := quads[0]
	s.mu.Lock()
	defer s.mu.Unlock()
	s.CurrentMousePos = kinematics.Point{X: box.CenterX, Y: box.CenterY}
	return s.CDPClient.Call(ctx, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseMoved",
		"x":    box.CenterX,
		"y":    box.CenterY,
	}, nil)
}

// ExecuteSelectOption selects a value or visible text option in a <select> element.
func (s *Session) ExecuteSelectOption(ctx context.Context, selector, value string) error {
	if strings.TrimSpace(selector) == "" {
		return fmt.Errorf("select_option requires a CSS selector")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.CDPClient.SelectOption(ctx, selector, value)
}

// ExecuteAssert verifies a generic page condition ("exists", "visible", "hidden", "text_contains", "url_contains").
func (s *Session) ExecuteAssert(ctx context.Context, assertType, selector, expected string) error {
	kind := strings.ToLower(strings.TrimSpace(assertType))
	if kind == "" {
		if expected != "" && selector == "" {
			kind = "text_contains"
		} else {
			kind = "exists"
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch kind {
	case "exists", "attached", "visible", "hidden":
		if strings.TrimSpace(selector) == "" {
			return fmt.Errorf("assert %q requires a CSS selector", kind)
		}
		st := kind
		if st == "exists" {
			st = "attached"
		}
		ok, err := s.CDPClient.IsSelectorState(ctx, selector, st)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("assert failed: selector %q is not %s", selector, kind)
		}
		return nil
	case "text_contains":
		actual, err := s.CDPClient.ExtractValue(ctx, selector, "text")
		if err != nil {
			return err
		}
		if !strings.Contains(actual, expected) {
			return fmt.Errorf("assert text_contains failed: expected %q not found", expected)
		}
		return nil
	case "url_contains":
		actual, err := s.CDPClient.ExtractValue(ctx, "", "url")
		if err != nil {
			return err
		}
		if !strings.Contains(actual, expected) {
			return fmt.Errorf("assert url_contains failed: url %q does not contain %q", actual, expected)
		}
		return nil
	default:
		return fmt.Errorf("unsupported assert state %q", assertType)
	}
}

// ExecuteExtract extracts text, value, url, or a DOM attribute from the current page.
func (s *Session) ExecuteExtract(ctx context.Context, selector, attribute string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.CDPClient.ExtractValue(ctx, selector, attribute)
}

func (s *Session) ExecuteWait(ctx context.Context, duration time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(duration):
		return nil
	}
}

func (s *Session) ExecuteNavigate(ctx context.Context, url string) error {
	return s.NavigateDefault(ctx, url)
}

// downloadURLForUpload fetches a remote http/https file into a temporary local file
// so CDP DOM.setFileInputFiles can upload it seamlessly.
func downloadURLForUpload(ctx context.Context, rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("invalid upload_file URL: %q", rawURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", fmt.Errorf("build upload_file download request: %w", err)
	}
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download upload_file URL: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("download upload_file URL returned HTTP %d", resp.StatusCode)
	}

	ext := strings.ToLower(filepath.Ext(u.Path))
	if ext == "" || len(ext) > 8 {
		if ct := resp.Header.Get("Content-Type"); ct != "" {
			if mediaType, _, _ := mime.ParseMediaType(ct); mediaType != "" {
				switch mediaType {
				case "image/png":
					ext = ".png"
				case "image/jpeg":
					ext = ".jpg"
				case "image/webp":
					ext = ".webp"
				case "image/gif":
					ext = ".gif"
				default:
					if exts, _ := mime.ExtensionsByType(mediaType); len(exts) > 0 {
						ext = exts[0]
					}
				}
			}
		}
	}
	if ext == "" {
		ext = ".png"
	}

	paths, err := runtimepaths.FromEnv()
	if err != nil {
		return "", fmt.Errorf("resolve browser upload cache: %w", err)
	}
	cacheDir := filepath.Join(paths.Cache, "browser", "uploads")
	if err := os.MkdirAll(cacheDir, 0755); err != nil {
		return "", fmt.Errorf("create upload cache dir: %w", err)
	}
	// Clean stale cached uploads (>10m old) without racing current async page reads
	if entries, err := os.ReadDir(cacheDir); err == nil {
		cutoff := time.Now().Add(-10 * time.Minute)
		for _, entry := range entries {
			if info, err := entry.Info(); err == nil && info.ModTime().Before(cutoff) {
				_ = os.Remove(filepath.Join(cacheDir, entry.Name()))
			}
		}
	}

	tmpFile, err := os.CreateTemp(cacheDir, "upload-*"+ext)
	if err != nil {
		return "", fmt.Errorf("create temp upload file: %w", err)
	}
	const maxDownloadBytes = 25 << 20 // 25 MiB
	if _, err := io.Copy(tmpFile, io.LimitReader(resp.Body, maxDownloadBytes+1)); err != nil {
		tmpFile.Close()
		_ = os.Remove(tmpFile.Name())
		return "", fmt.Errorf("save temp upload file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpFile.Name())
		return "", fmt.Errorf("close temp upload file: %w", err)
	}
	return tmpFile.Name(), nil
}

func (s *Session) ExecuteUploadFile(ctx context.Context, selector, path string) error {
	if strings.TrimSpace(selector) == "" {
		return fmt.Errorf("upload_file requires a CSS selector")
	}
	trimmed := strings.TrimSpace(path)
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		downloaded, err := downloadURLForUpload(ctx, trimmed)
		if err != nil {
			return err
		}
		path = downloaded
	} else {
		if !filepath.IsAbs(trimmed) {
			return fmt.Errorf("upload_file requires an absolute local file path or http/https URL")
		}
		path = filepath.Clean(trimmed)
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("inspect local upload file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("upload_file requires a regular file")
	}
	if captcha, _ := s.DetectCaptcha(ctx); captcha {
		return fmt.Errorf("upload_file stopped because the page requires human verification")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.CDPClient.SetFileInput(ctx, selector, path)
}
