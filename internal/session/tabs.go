package session

import (
	"context"
	"fmt"
	"strings"
	"time"

	"browserd/internal/cdp"
)

// TabInfo summarizes one tracked tab in a task session.
type TabInfo struct {
	Index    int    `json:"index"`
	Alias    string `json:"alias,omitempty"`
	TargetID string `json:"target_id,omitempty"`
	Active   bool   `json:"active"`
}

// ListTabs returns metadata for all tabs tracked by this task session.
func (s *Session) ListTabs() []TabInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.tabs) == 0 {
		if s.CDPClient == nil {
			return []TabInfo{}
		}
		return []TabInfo{{Index: 0, Alias: "main", Active: true}}
	}
	out := make([]TabInfo, 0, len(s.tabs))
	for i, t := range s.tabs {
		out = append(out, TabInfo{
			Index:    i,
			Alias:    t.alias,
			TargetID: t.targetID,
			Active:   i == s.activeTabIdx,
		})
	}
	return out
}

// SnapshotPageTargetIDs returns the set of currently open Chromium page target IDs.
// Best-effort: returns nil when the browser debug port is unavailable (e.g. unit tests).
func (s *Session) SnapshotPageTargetIDs(ctx context.Context) map[string]bool {
	s.mu.Lock()
	browser := s.browser
	s.mu.Unlock()
	if browser == nil || browser.DebugPort <= 0 {
		return nil
	}
	debugURL := fmt.Sprintf("http://127.0.0.1:%d", browser.DebugPort)
	targets, err := cdp.DiscoverTargets(ctx, debugURL)
	if err != nil {
		return nil
	}
	ids := make(map[string]bool, len(targets))
	for _, tgt := range targets {
		if tgt.Type == "page" && tgt.ID != "" {
			ids[tgt.ID] = true
		}
	}
	return ids
}

// DetectNewPageTabs returns metadata for any Chromium page target opened since beforeIDs
// was captured (e.g. via <a target="_blank"> or window.open during a click).
func (s *Session) DetectNewPageTabs(ctx context.Context, beforeIDs map[string]bool) []map[string]string {
	if beforeIDs == nil {
		return nil
	}
	s.mu.Lock()
	browser := s.browser
	s.mu.Unlock()
	if browser == nil || browser.DebugPort <= 0 {
		return nil
	}
	debugURL := fmt.Sprintf("http://127.0.0.1:%d", browser.DebugPort)
	targets, err := cdp.DiscoverTargets(ctx, debugURL)
	if err != nil {
		return nil
	}
	var opened []map[string]string
	for _, tgt := range targets {
		if tgt.Type != "page" || tgt.ID == "" || beforeIDs[tgt.ID] {
			continue
		}
		opened = append(opened, map[string]string{
			"target_id": tgt.ID,
			"url":       tgt.URL,
			"title":     tgt.Title,
		})
	}
	return opened
}

// TabCount returns the number of tabs currently tracked by this task session.
func (s *Session) TabCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.tabs) == 0 && s.CDPClient != nil {
		return 1
	}
	return len(s.tabs)
}

func (s *Session) controlDial(ctx context.Context) (*cdp.Client, int, error) {
	s.mu.Lock()
	browser := s.browser
	s.mu.Unlock()
	if browser == nil || browser.WSURL == "" {
		return nil, 0, fmt.Errorf("browser control connection unavailable for multi-tab operations")
	}
	control, err := cdp.Dial(ctx, browser.WSURL)
	if err != nil {
		return nil, 0, fmt.Errorf("dial browser control CDP: %w", err)
	}
	return control, browser.DebugPort, nil
}

// NewTab opens a new browser tab inside this task's browser instance and makes it active.
func (s *Session) NewTab(ctx context.Context, rawURL, alias string) error {
	if strings.TrimSpace(rawURL) == "" {
		rawURL = "about:blank"
	}
	control, debugPort, err := s.controlDial(ctx)
	if err != nil {
		return err
	}
	defer control.Close()

	var target struct {
		ID string `json:"targetId"`
	}
	if err := control.Call(ctx, "Target.createTarget", map[string]string{"url": rawURL}, &target); err != nil {
		return fmt.Errorf("create new tab: %w", err)
	}
	if target.ID == "" {
		return fmt.Errorf("create new tab returned empty targetId")
	}
	client, err := cdp.Dial(ctx, fmt.Sprintf("ws://127.0.0.1:%d/devtools/page/%s", debugPort, target.ID))
	if err != nil {
		_ = control.Call(ctx, "Target.closeTarget", map[string]string{"targetId": target.ID}, nil)
		return fmt.Errorf("connect new tab CDP: %w", err)
	}
	entry := &tabEntry{
		targetID: target.ID,
		alias:    strings.TrimSpace(alias),
		client:   client,
	}
	s.attachDialogHandler(entry)
	s.applyStealthToClient(client)

	s.mu.Lock()
	s.tabs = append(s.tabs, entry)
	s.activeTabIdx = len(s.tabs) - 1
	s.CDPClient = client
	s.lastURL = rawURL
	s.activeFrameID = ""
	s.activeContextID = 0
	s.LastPruned = nil
	s.mu.Unlock()

	_ = control.Call(ctx, "Target.activateTarget", map[string]string{"targetId": target.ID}, nil)
	return nil
}

// WaitNewTab polls browser targets until a new page target not previously tracked appears.
func (s *Session) WaitNewTab(ctx context.Context, timeout time.Duration, alias string, autoSwitch bool) error {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	s.mu.Lock()
	browser := s.browser
	known := make(map[string]bool, len(s.tabs))
	for _, t := range s.tabs {
		if t.targetID != "" {
			known[t.targetID] = true
		}
	}
	s.mu.Unlock()
	if browser == nil || browser.DebugPort <= 0 {
		return fmt.Errorf("browser debug port unavailable for wait_new tab")
	}

	debugURL := fmt.Sprintf("http://127.0.0.1:%d", browser.DebugPort)
	deadline := time.Now().Add(timeout)
	for {
		targets, err := cdp.DiscoverTargets(ctx, debugURL)
		if err == nil {
			for _, tgt := range targets {
				if tgt.Type != "page" || tgt.ID == "" || known[tgt.ID] {
					continue
				}
				wsURL := tgt.WebSocketDebuggerURL
				if wsURL == "" {
					wsURL = fmt.Sprintf("ws://127.0.0.1:%d/devtools/page/%s", browser.DebugPort, tgt.ID)
				}
				client, dialErr := cdp.Dial(ctx, wsURL)
				if dialErr != nil {
					return fmt.Errorf("connect discovered tab %s: %w", tgt.ID, dialErr)
				}
				entry := &tabEntry{
					targetID: tgt.ID,
					alias:    strings.TrimSpace(alias),
					client:   client,
				}
				s.attachDialogHandler(entry)
				s.applyStealthToClient(client)

				s.mu.Lock()
				s.tabs = append(s.tabs, entry)
				if autoSwitch {
					s.activeTabIdx = len(s.tabs) - 1
					s.CDPClient = client
					s.lastURL = tgt.URL
					s.activeFrameID = ""
					s.activeContextID = 0
					s.LastPruned = nil
				}
				s.mu.Unlock()

				if autoSwitch {
					if ctrl, _, cErr := s.controlDial(ctx); cErr == nil {
						_ = ctrl.Call(ctx, "Target.activateTarget", map[string]string{"targetId": tgt.ID}, nil)
						_ = ctrl.Close()
					}
				}
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out after %v waiting for new tab", timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// SwitchTabByCriteria switches the active tab by alias, zero-based index, urlContains, titleContains, latest, or main.
func (s *Session) SwitchTabByCriteria(ctx context.Context, alias string, index *int, urlContains, titleContains string, latest, main bool) error {
	s.mu.Lock()
	tabs := append([]*tabEntry(nil), s.tabs...)
	s.mu.Unlock()

	if len(tabs) == 0 {
		return fmt.Errorf("no tracked tabs in session")
	}

	matchIdx := -1
	switch {
	case main:
		matchIdx = 0
	case latest:
		matchIdx = len(tabs) - 1
	case strings.TrimSpace(alias) != "":
		for i, t := range tabs {
			if strings.EqualFold(t.alias, strings.TrimSpace(alias)) {
				matchIdx = i
				break
			}
		}
	case index != nil:
		idx := *index
		if idx < 0 {
			idx = len(tabs) + idx
		}
		if idx >= 0 && idx < len(tabs) {
			matchIdx = idx
		}
	case strings.TrimSpace(urlContains) != "" || strings.TrimSpace(titleContains) != "":
		wantURL := strings.ToLower(strings.TrimSpace(urlContains))
		wantTitle := strings.ToLower(strings.TrimSpace(titleContains))
		for i, t := range tabs {
			u, _ := t.client.EvalStringInContext(ctx, 0, `window.location.href || ""`)
			title, _ := t.client.EvalStringInContext(ctx, 0, `document.title || ""`)
			urlOK := wantURL == "" || strings.Contains(strings.ToLower(u), wantURL)
			titleOK := wantTitle == "" || strings.Contains(strings.ToLower(title), wantTitle)
			if urlOK && titleOK {
				matchIdx = i
				break
			}
		}
	default:
		return fmt.Errorf("tab.switch requires alias, index, url_contains, title_contains, latest, or main")
	}

	if matchIdx < 0 || matchIdx >= len(tabs) {
		return fmt.Errorf("matching tab not found")
	}

	chosen := tabs[matchIdx]
	if ctrl, _, err := s.controlDial(ctx); err == nil {
		_ = ctrl.Call(ctx, "Target.activateTarget", map[string]string{"targetId": chosen.targetID}, nil)
		_ = ctrl.Close()
	}

	s.mu.Lock()
	s.activeTabIdx = matchIdx
	s.CDPClient = chosen.client
	s.activeFrameID = ""
	s.activeContextID = 0
	s.LastPruned = nil
	s.mu.Unlock()
	return nil
}

// Activate brings the session's active tab to the foreground via CDP Target.activateTarget
// and Page.bringToFront so Chromium renders it actively and never throttles timers/rAF.
func (s *Session) Activate(ctx context.Context) error {
	s.mu.Lock()
	var targetID string
	var client *cdp.Client
	if s.activeTabIdx >= 0 && s.activeTabIdx < len(s.tabs) {
		entry := s.tabs[s.activeTabIdx]
		targetID = entry.targetID
		client = entry.client
	}
	if client == nil {
		client = s.CDPClient
	}
	s.mu.Unlock()

	if targetID != "" {
		actCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		if ctrl, _, err := s.controlDial(actCtx); err == nil {
			_ = ctrl.Call(actCtx, "Target.activateTarget", map[string]string{"targetId": targetID}, nil)
			_ = ctrl.Close()
		}
		cancel()
	}
	if client != nil {
		frontCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := client.Call(frontCtx, "Page.bringToFront", nil, nil)
		cancel()
		return err
	}
	return nil
}

// clearBeforeUnload best-effort clears window.onbeforeunload on a tab so closing never stalls.
func clearBeforeUnload(ctx context.Context, client *cdp.Client) {
	if client == nil {
		return
	}
	evalCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	_, _ = client.EvalStringInContext(evalCtx, 0, `(function(){try{window.onbeforeunload=null;}catch(e){}return "";})()`)
}

// closeTargetWithFallback sends Target.closeTarget and falls back to Page.close if needed.
func closeTargetWithFallback(ctx context.Context, ctrl *cdp.Client, targetID string, pageClient *cdp.Client) {
	closed := false
	if ctrl != nil && targetID != "" {
		var res struct {
			Success bool `json:"success"`
		}
		tCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := ctrl.Call(tCtx, "Target.closeTarget", map[string]string{"targetId": targetID}, &res)
		cancel()
		if err == nil && res.Success {
			closed = true
		}
	}
	if !closed && pageClient != nil {
		pCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_ = pageClient.Call(pCtx, "Page.close", nil, nil)
		cancel()
	}
}

// CloseTab closes the tab specified by alias (or the current tab if alias is empty).
// Refuses to close the last remaining tab so the session stays alive.
func (s *Session) CloseTab(ctx context.Context, alias string) error {
	s.mu.Lock()
	if len(s.tabs) <= 1 {
		s.mu.Unlock()
		return fmt.Errorf("cannot close the only remaining tab in task session")
	}
	closeIdx := s.activeTabIdx
	if strings.TrimSpace(alias) != "" {
		closeIdx = -1
		for i, t := range s.tabs {
			if strings.EqualFold(t.alias, strings.TrimSpace(alias)) {
				closeIdx = i
				break
			}
		}
		if closeIdx < 0 {
			s.mu.Unlock()
			return fmt.Errorf("tab with alias %q not found", alias)
		}
	}
	target := s.tabs[closeIdx]
	s.tabs = append(s.tabs[:closeIdx], s.tabs[closeIdx+1:]...)
	if s.activeTabIdx >= len(s.tabs) {
		s.activeTabIdx = len(s.tabs) - 1
	} else if closeIdx < s.activeTabIdx {
		s.activeTabIdx--
	}
	next := s.tabs[s.activeTabIdx]
	s.CDPClient = next.client
	s.activeFrameID = ""
	s.activeContextID = 0
	s.LastPruned = nil
	s.mu.Unlock()

	clearBeforeUnload(ctx, target.client)
	if ctrl, _, err := s.controlDial(ctx); err == nil {
		closeTargetWithFallback(ctx, ctrl, target.targetID, target.client)
		if next.targetID != "" {
			_ = ctrl.Call(ctx, "Target.activateTarget", map[string]string{"targetId": next.targetID}, nil)
		}
		_ = ctrl.Close()
	} else {
		closeTargetWithFallback(ctx, nil, target.targetID, target.client)
	}
	if target.unsubDialog != nil {
		target.unsubDialog()
	}
	_ = target.client.Close()
	return nil
}

// CloseOwnedTabs actively closes every Chrome tab owned by this session via CDP Target.closeTarget
// (with beforeunload cleared and Page.close fallback), then tears down all WebSocket connections.
// When keepWarmBlank is true and closing these tabs would leave the Chrome instance with zero pages,
// a lightweight about:blank sentinel tab is created first so the warm browser stays alive.
func (s *Session) CloseOwnedTabs(ctx context.Context, keepWarmBlank bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	// Ensure any beforeunload dialog triggered during close is accepted.
	s.ApplyDialogPolicy(DialogPolicy{Mode: "accept", BlockBeforeUnload: false})

	s.mu.Lock()
	tabs := s.tabs
	s.tabs = nil
	client := s.CDPClient
	browser := s.browser
	s.mu.Unlock()

	if len(tabs) == 0 && client == nil {
		return nil
	}

	ownedIDs := make(map[string]bool, len(tabs))
	for _, t := range tabs {
		if t.targetID != "" {
			ownedIDs[t.targetID] = true
		}
		clearBeforeUnload(ctx, t.client)
	}

	ctrl, debugPort, ctrlErr := s.controlDial(ctx)
	if ctrlErr == nil {
		defer ctrl.Close()
		if keepWarmBlank && browser != nil && browser.Alive() && debugPort > 0 {
			probeCtx, probeCancel := context.WithTimeout(ctx, 2*time.Second)
			targets, discErr := cdp.DiscoverTargets(probeCtx, fmt.Sprintf("http://127.0.0.1:%d", debugPort))
			probeCancel()
			if discErr == nil {
				remainingPages := 0
				for _, tgt := range targets {
					if tgt.Type == "page" && !ownedIDs[tgt.ID] {
						remainingPages++
					}
				}
				if remainingPages == 0 {
					createCtx, createCancel := context.WithTimeout(ctx, 2*time.Second)
					_ = ctrl.Call(createCtx, "Target.createTarget", map[string]string{"url": "about:blank"}, nil)
					createCancel()
				}
			}
		}
	}

	closedClients := make(map[*cdp.Client]bool, len(tabs)+1)
	for _, t := range tabs {
		if ctrlErr == nil {
			closeTargetWithFallback(ctx, ctrl, t.targetID, t.client)
		} else {
			closeTargetWithFallback(ctx, nil, t.targetID, t.client)
		}
		if t.unsubDialog != nil {
			t.unsubDialog()
		}
		if t.client != nil && !closedClients[t.client] {
			_ = t.client.Close()
			closedClients[t.client] = true
		}
	}
	if client != nil && !closedClients[client] {
		_ = client.Close()
	}
	return nil
}

// CloseAllTabs closes all CDP connections owned by this session without closing Chrome targets.
func (s *Session) CloseAllTabs() {
	s.mu.Lock()
	tabs := s.tabs
	s.tabs = nil
	client := s.CDPClient
	s.mu.Unlock()

	closed := make(map[*cdp.Client]bool)
	for _, t := range tabs {
		if t.unsubDialog != nil {
			t.unsubDialog()
		}
		if t.client != nil && !closed[t.client] {
			_ = t.client.Close()
			closed[t.client] = true
		}
	}
	if client != nil && !closed[client] {
		_ = client.Close()
	}
}
