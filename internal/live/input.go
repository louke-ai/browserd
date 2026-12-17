package live

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"
)

// InputEvent represents one remote operator interaction forwarded to the target browser session.
type InputEvent struct {
	Type       string  `json:"type"`                  // click | dblclick | mouse_down | mouse_up | mouse_move | wheel | key_down | key_up | press_key | insert_text | navigate | go_back | reload | tab_switch
	NX         float64 `json:"nx,omitempty"`          // Normalized X in [0.0, 1.0]
	NY         float64 `json:"ny,omitempty"`          // Normalized Y in [0.0, 1.0]
	Button     string  `json:"button,omitempty"`      // left (default) | right | middle
	ClickCount int     `json:"click_count,omitempty"` // 1 or 2
	Modifiers  int     `json:"modifiers,omitempty"`   // Bitmask: Alt=1, Ctrl=2, Meta=4, Shift=8
	DeltaX     float64 `json:"delta_x,omitempty"`
	DeltaY     float64 `json:"delta_y,omitempty"`
	Key        string  `json:"key,omitempty"`
	Code       string  `json:"code,omitempty"`
	Text       string  `json:"text,omitempty"`
	URL        string  `json:"url,omitempty"`
	TabIndex   *int    `json:"tab_index,omitempty"`
}

// NormalizedToViewport converts normalized [0,1] coordinates into clamped CSS viewport pixels.
func NormalizedToViewport(nx, ny, vw, vh float64) (float64, float64) {
	if vw <= 0 {
		vw = 1280
	}
	if vh <= 0 {
		vh = 800
	}
	if math.IsNaN(nx) || math.IsInf(nx, 0) {
		nx = 0
	}
	if math.IsNaN(ny) || math.IsInf(ny, 0) {
		ny = 0
	}
	if nx < 0 {
		nx = 0
	} else if nx > 1 {
		nx = 1
	}
	if ny < 0 {
		ny = 0
	} else if ny > 1 {
		ny = 1
	}
	return math.Round(nx*vw*100) / 100, math.Round(ny*vh*100) / 100
}

// DispatchInput translates a remote InputEvent into native CDP Input/Page commands on the bound session.
func (m *Manager) DispatchInput(ctx context.Context, token string, evt InputEvent) error {
	m.mu.Lock()
	entry := m.lookupLocked(token)
	m.mu.Unlock()
	if entry == nil {
		return ErrSessionNotFound
	}

	m.touchTask(entry.taskID)
	vw, vh := entry.viewport()
	x, y := NormalizedToViewport(evt.NX, evt.NY, vw, vh)

	btn := strings.ToLower(strings.TrimSpace(evt.Button))
	if btn != "left" && btn != "right" && btn != "middle" {
		btn = "left"
	}

	evtType := strings.ToLower(strings.TrimSpace(evt.Type))
	if evtType == "release_control" {
		m.releaseOperatorLease(entry)
		return nil
	}
	if evtType == "refresh_frame" {
		entry.notifyInput()
		return nil
	}

	// Bidirectional lease guard:
	// - mouse_move only checks whether another task owns the profile (never claims/renews operator lease);
	// - interactive inputs atomically check conflicts and acquire/renew the short sliding operator lease.
	if evtType == "mouse_move" {
		if busyErr := m.checkBusy(entry.profile, entry.taskID); busyErr != nil {
			return busyErr
		}
	} else {
		if busyErr := m.tryAcquireOperatorLease(entry); busyErr != nil {
			return busyErr
		}
		if evtType != "tab_switch" {
			entry.ensureActivated(ctx, false)
		}
	}

	m.mu.Lock()
	beforeHook := m.beforeInput
	afterHook := m.afterInput
	m.mu.Unlock()

	var preState any
	if beforeHook != nil && evtType != "mouse_move" && evtType != "mouse_down" && evtType != "mouse_up" && evtType != "key_down" && evtType != "key_up" {
		preState = beforeHook(ctx, entry.taskID, entry.target, evt, x, y)
	}

	var err error
	switch evtType {
	case "mouse_move":
		return entry.target.DispatchRawMouseEvent(ctx, map[string]any{
			"type":      "mouseMoved",
			"x":         x,
			"y":         y,
			"modifiers": evt.Modifiers,
		})

	case "mouse_down":
		cc := evt.ClickCount
		if cc <= 0 {
			cc = 1
		}
		err = entry.target.DispatchRawMouseEvent(ctx, map[string]any{
			"type":       "mousePressed",
			"button":     btn,
			"x":          x,
			"y":          y,
			"clickCount": cc,
			"modifiers":  evt.Modifiers,
		})

	case "mouse_up":
		cc := evt.ClickCount
		if cc <= 0 {
			cc = 1
		}
		err = entry.target.DispatchRawMouseEvent(ctx, map[string]any{
			"type":       "mouseReleased",
			"button":     btn,
			"x":          x,
			"y":          y,
			"clickCount": cc,
			"modifiers":  evt.Modifiers,
		})

	case "click", "dblclick":
		clicks := 1
		if strings.EqualFold(evt.Type, "dblclick") || evt.ClickCount == 2 {
			clicks = 2
		}
		if err = entry.target.DispatchRawMouseEvent(ctx, map[string]any{
			"type":      "mouseMoved",
			"x":         x,
			"y":         y,
			"modifiers": evt.Modifiers,
		}); err != nil {
			return err
		}
		for c := 1; c <= clicks; c++ {
			if err = entry.target.DispatchRawMouseEvent(ctx, map[string]any{
				"type":       "mousePressed",
				"button":     btn,
				"x":          x,
				"y":          y,
				"clickCount": c,
				"modifiers":  evt.Modifiers,
			}); err != nil {
				return err
			}
			time.Sleep(25 * time.Millisecond)
			if err = entry.target.DispatchRawMouseEvent(ctx, map[string]any{
				"type":       "mouseReleased",
				"button":     btn,
				"x":          x,
				"y":          y,
				"clickCount": c,
				"modifiers":  evt.Modifiers,
			}); err != nil {
				return err
			}
		}

	case "wheel":
		err = entry.target.DispatchRawMouseEvent(ctx, map[string]any{
			"type":      "mouseWheel",
			"x":         x,
			"y":         y,
			"deltaX":    evt.DeltaX,
			"deltaY":    evt.DeltaY,
			"modifiers": evt.Modifiers,
		})

	case "key_down":
		err = dispatchKey(ctx, entry.target, "rawKeyDown", evt)

	case "key_up":
		err = dispatchKey(ctx, entry.target, "keyUp", evt)

	case "press_key":
		if err = dispatchKey(ctx, entry.target, "keyDown", evt); err == nil {
			err = dispatchKey(ctx, entry.target, "keyUp", evt)
		}

	case "insert_text":
		if evt.Text == "" {
			return fmt.Errorf("%w: insert_text requires non-empty text", ErrInvalidInput)
		}
		err = entry.target.InsertText(ctx, evt.Text)

	case "navigate":
		rawURL := strings.TrimSpace(evt.URL)
		if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
			return fmt.Errorf("%w: navigate requires http:// or https:// url", ErrInvalidInput)
		}
		err = entry.target.Navigate(ctx, rawURL, "commit", 0)

	case "go_back":
		err = entry.target.GoHistory(ctx, -1)

	case "reload":
		err = entry.target.Reload(ctx, false, "commit", 0)

	case "tab_switch":
		if evt.TabIndex == nil {
			return fmt.Errorf("%w: tab_switch requires tab_index", ErrInvalidInput)
		}
		err = entry.target.SwitchTabByCriteria(ctx, "", evt.TabIndex, "", "", false, false)
		if err == nil {
			entry.ensureActivated(ctx, true)
			entry.notifyResubscribe()
		}

	default:
		return fmt.Errorf("%w: unsupported input type %q", ErrInvalidInput, evt.Type)
	}

	if err == nil {
		if afterHook != nil && evtType != "mouse_move" && evtType != "mouse_down" && evtType != "mouse_up" && evtType != "key_down" && evtType != "key_up" {
			afterHook(ctx, entry.taskID, entry.target, evt, x, y, preState)
		}
		entry.notifyInput()
	}
	return err
}

func dispatchKey(ctx context.Context, target TargetSession, cdpType string, evt InputEvent) error {
	key := evt.Key
	if key == "" {
		return fmt.Errorf("%w: key event requires 'key'", ErrInvalidInput)
	}
	params := map[string]any{
		"type":      cdpType,
		"key":       key,
		"modifiers": evt.Modifiers,
	}
	if evt.Code != "" {
		params["code"] = evt.Code
	}
	if vk, ok := specialKeyCode(key); ok {
		params["windowsVirtualKeyCode"] = vk
		params["nativeVirtualKeyCode"] = vk
	} else if len([]rune(key)) == 1 {
		r := []rune(key)[0]
		if cdpType == "keyDown" || cdpType == "rawKeyDown" {
			if evt.Modifiers&2 == 0 && evt.Modifiers&4 == 0 && evt.Modifiers&1 == 0 {
				params["text"] = key
				params["unmodifiedText"] = key
			}
		}
		if r >= 'a' && r <= 'z' {
			vk := int(r - 'a' + 'A')
			params["windowsVirtualKeyCode"] = vk
			params["nativeVirtualKeyCode"] = vk
		} else if r >= 'A' && r <= 'Z' || (r >= '0' && r <= '9') {
			params["windowsVirtualKeyCode"] = int(r)
			params["nativeVirtualKeyCode"] = int(r)
		}
	}
	if key == "Enter" && (cdpType == "keyDown" || cdpType == "rawKeyDown") {
		params["text"] = "\r"
		params["unmodifiedText"] = "\r"
	}
	return target.DispatchRawKeyEvent(ctx, params)
}

func specialKeyCode(key string) (int, bool) {
	switch key {
	case "Backspace":
		return 8, true
	case "Tab":
		return 9, true
	case "Enter":
		return 13, true
	case "Escape":
		return 27, true
	case " ":
		return 32, true
	case "PageUp":
		return 33, true
	case "PageDown":
		return 34, true
	case "End":
		return 35, true
	case "Home":
		return 36, true
	case "ArrowLeft":
		return 37, true
	case "ArrowUp":
		return 38, true
	case "ArrowRight":
		return 39, true
	case "ArrowDown":
		return 40, true
	case "Delete":
		return 46, true
	default:
		return 0, false
	}
}
