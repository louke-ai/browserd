package live

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"
)

type cdpScreencastFrame struct {
	Data      string `json:"data"`
	SessionID int    `json:"sessionId"`
	Metadata  struct {
		OffsetTop       float64 `json:"offsetTop"`
		PageScaleFactor float64 `json:"pageScaleFactor"`
		DeviceWidth     float64 `json:"deviceWidth"`
		DeviceHeight    float64 `json:"deviceHeight"`
		ScrollOffsetX   float64 `json:"scrollOffsetX"`
		ScrollOffsetY   float64 `json:"scrollOffsetY"`
	} `json:"metadata"`
}

// FramePayload is emitted as SSE `event: frame`.
type FramePayload struct {
	Seq            uint64  `json:"seq"`
	Mime           string  `json:"mime"`
	DataB64        string  `json:"data_b64"`
	ViewportWidth  float64 `json:"viewport_width"`
	ViewportHeight float64 `json:"viewport_height"`
	PageScale      float64 `json:"page_scale"`
	URL            string  `json:"url,omitempty"`
	Title          string  `json:"title,omitempty"`
}

// StreamSSE upgrades an HTTP response to an SSE stream pushing live JPEG frames via CDP Page.startScreencast.
// Preempts any previously attached stream on the same live token so only one active screencast controller runs.
func (m *Manager) StreamSSE(ctx context.Context, w http.ResponseWriter, token string) error {
	m.mu.Lock()
	entry := m.lookupLocked(token)
	cfg := m.cfg
	var info SessionInfo
	if entry != nil {
		info = m.infoLocked(entry)
	}
	m.mu.Unlock()

	if entry == nil {
		return ErrSessionNotFound
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		return fmt.Errorf("streaming unsupported by response writer")
	}

	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Preempt any prior active viewer for this live token.
	entry.streamMu.Lock()
	if entry.closed {
		entry.streamMu.Unlock()
		return ErrSessionClosed
	}
	prevCancel := entry.activeCancel
	entry.activeCancel = cancel
	entry.streamMu.Unlock()
	if prevCancel != nil {
		prevCancel()
	}

	defer func() {
		m.releaseOperatorLease(entry)
		entry.streamMu.Lock()
		// Clear only if we are still the registered active stream.
		entry.activeCancel = nil
		entry.streamMu.Unlock()
	}()

	var framesCh <-chan json.RawMessage
	var stopScreencast func()
	stopCast := func() {
		if stopScreencast != nil {
			stopScreencast()
			stopScreencast = nil
		}
		framesCh = nil
	}
	defer stopCast()

	startCast := func() error {
		stopCast()
		// Bring target tab to foreground before starting CDP screencast so Chromium compositor emits frames.
		entry.ensureActivated(streamCtx, true)
		ch, stop, err := entry.target.StartScreencast(streamCtx, cfg.Quality, cfg.MaxWidth, cfg.MaxHeight, 1)
		if err != nil {
			return err
		}
		framesCh = ch
		stopScreencast = stop
		return nil
	}

	initialBusy := m.checkBusy(entry.profile, entry.taskID)
	isBusy := initialBusy != nil
	if !isBusy {
		if err := startCast(); err != nil {
			return err
		}
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	writeSSEEvent(w, flusher, "ready", info)
	m.touchTask(entry.taskID)

	buildStatus := func(busyErr *ProfileBusyError) StatusPayload {
		if busyErr != nil {
			return StatusPayload{
				Busy:       true,
				Profile:    entry.profile,
				BusyTaskID: busyErr.HolderTaskID,
				BusyReason: busyErr.Reason,
				Message:    busyErr.Error(),
			}
		}
		exp := entry.operatorLeaseExpiry()
		now := m.now()
		holding := !exp.IsZero() && now.Before(exp)
		var expPtr *time.Time
		if holding {
			t := exp.UTC()
			expPtr = &t
		}
		return StatusPayload{
			Busy:            false,
			Profile:         entry.profile,
			OperatorHolding: holding,
			LeaseExpiresAt:  expPtr,
		}
	}

	lastStatus := buildStatus(initialBusy)
	writeSSEEvent(w, flusher, "status", lastStatus)

	emitStatus := func(next StatusPayload, force bool) {
		sameExp := (lastStatus.LeaseExpiresAt == nil && next.LeaseExpiresAt == nil) ||
			(lastStatus.LeaseExpiresAt != nil && next.LeaseExpiresAt != nil && lastStatus.LeaseExpiresAt.Equal(*next.LeaseExpiresAt))
		if !force &&
			lastStatus.Busy == next.Busy &&
			lastStatus.BusyTaskID == next.BusyTaskID &&
			lastStatus.BusyReason == next.BusyReason &&
			lastStatus.OperatorHolding == next.OperatorHolding &&
			sameExp {
			return
		}
		lastStatus = next
		writeSSEEvent(w, flusher, "status", next)
	}

	minInterval := time.Second / time.Duration(max(cfg.MaxFPS, 1))
	var seq atomic.Uint64
	var lastSent time.Time
	var lastMetaAt time.Time
	gotFirstFrame := false

	firstFrameTimer := time.NewTimer(600 * time.Millisecond)
	defer firstFrameTimer.Stop()

	inputRefreshTimer := time.NewTimer(time.Hour)
	if !inputRefreshTimer.Stop() {
		select {
		case <-inputRefreshTimer.C:
		default:
		}
	}
	defer inputRefreshTimer.Stop()
	inputRefreshPending := false

	busyCheckTicker := time.NewTicker(1 * time.Second)
	defer busyCheckTicker.Stop()

	staleFrameTicker := time.NewTicker(2 * time.Second)
	defer staleFrameTicker.Stop()

	heartbeatTicker := time.NewTicker(15 * time.Second)
	defer heartbeatTicker.Stop()

	expiryTimer := time.NewTimer(max(time.Until(entry.expiresAt), time.Second))
	defer expiryTimer.Stop()

	refreshMeta := func(force bool) (string, string) {
		if !force && time.Since(lastMetaAt) < 2*time.Second {
			entry.streamMu.Lock()
			u, t := entry.currentURL, entry.currentTitle
			entry.streamMu.Unlock()
			return u, t
		}
		metaCtx, metaCancel := context.WithTimeout(streamCtx, 1500*time.Millisecond)
		u, t, vw, vh := entry.target.CurrentPageMeta(metaCtx)
		metaCancel()
		// Only seed viewport dimensions if not yet known from screencast metadata;
		// avoids ping-ponging between CSSLayoutViewport and DeviceWidth/DeviceHeight every 2s.
		curW, curH := entry.viewport()
		if curW <= 0 || curH <= 0 || !gotFirstFrame {
			entry.setViewport(vw, vh, u, t)
		} else {
			entry.setViewport(0, 0, u, t)
		}
		lastMetaAt = time.Now()
		return u, t
	}

	pushSnapshot := func() {
		snapCtx, snapCancel := context.WithTimeout(streamCtx, 3*time.Second)
		b64, snapErr := entry.target.CaptureJPEG(snapCtx, cfg.Quality)
		snapCancel()
		if snapErr == nil && b64 != "" {
			u, t := refreshMeta(true)
			vw, vh := entry.viewport()
			writeSSEEvent(w, flusher, "frame", FramePayload{
				Seq:            seq.Add(1),
				Mime:           "image/jpeg",
				DataB64:        b64,
				ViewportWidth:  vw,
				ViewportHeight: vh,
				PageScale:      1,
				URL:            u,
				Title:          t,
			})
			lastSent = time.Now()
			gotFirstFrame = true
		}
	}

	cancelInputRefresh := func() {
		if !inputRefreshPending {
			return
		}
		inputRefreshPending = false
		if !inputRefreshTimer.Stop() {
			select {
			case <-inputRefreshTimer.C:
			default:
			}
		}
	}

	scheduleInputRefresh := func() {
		cancelInputRefresh()
		inputRefreshTimer.Reset(250 * time.Millisecond)
		inputRefreshPending = true
	}

	syncBusyState := func() {
		busyErr := m.checkBusy(entry.profile, entry.taskID)
		nowBusy := busyErr != nil
		if nowBusy {
			if !isBusy {
				isBusy = true
				cancelInputRefresh()
				stopCast()
			}
			emitStatus(buildStatus(busyErr), false)
			return
		}
		if isBusy {
			isBusy = false
			if err := startCast(); err == nil {
				pushSnapshot()
			}
		}
		emitStatus(buildStatus(nil), false)
	}

	for {
		select {
		case <-streamCtx.Done():
			return nil

		case <-expiryTimer.C:
			writeSSEEvent(w, flusher, "closed", map[string]any{"reason": "expired"})
			m.RevokeByToken(entry.token)
			return nil

		case <-busyCheckTicker.C:
			syncBusyState()

		case <-staleFrameTicker.C:
			// Recover automatically if Chromium paused screencast frames (e.g. after an OS file chooser dialog closes).
			if !isBusy && gotFirstFrame && time.Since(lastSent) >= 2*time.Second {
				pushSnapshot()
			}

		case <-entry.statusNotifyCh:
			syncBusyState()

		case <-heartbeatTicker.C:
			m.touchTask(entry.taskID)
			if isBusy {
				writeSSEEvent(w, flusher, "ping", map[string]any{
					"ts": time.Now().UTC().Format(time.RFC3339),
				})
				continue
			}
			u, t := refreshMeta(true)
			writeSSEEvent(w, flusher, "ping", map[string]any{
				"ts":    time.Now().UTC().Format(time.RFC3339),
				"url":   u,
				"title": t,
			})

		case <-firstFrameTimer.C:
			if gotFirstFrame || isBusy {
				continue
			}
			// Static or background tab fallback: activate and push an initial JPEG snapshot.
			entry.ensureActivated(streamCtx, true)
			pushSnapshot()

		case <-entry.inputNotifyCh:
			if isBusy {
				continue
			}
			// After remote input, if Chromium screencast does not emit a frame within 250ms
			// (e.g. tab lost focus or static repaint), push a JPEG snapshot so the viewer stays in sync.
			scheduleInputRefresh()

		case <-inputRefreshTimer.C:
			inputRefreshPending = false
			if isBusy {
				continue
			}
			entry.ensureActivated(streamCtx, false)
			pushSnapshot()

		case <-entry.resubscribeCh:
			if isBusy {
				continue
			}
			// Tab switched: rebind CDP screencast to the newly active tab and push an immediate frame.
			if err := startCast(); err == nil {
				pushSnapshot()
			}

		case raw, ok := <-framesCh:
			if !ok {
				if isBusy {
					framesCh = nil
					continue
				}
				writeSSEEvent(w, flusher, "closed", map[string]any{"reason": "target_closed"})
				return nil
			}
			var evt cdpScreencastFrame
			if err := json.Unmarshal(raw, &evt); err != nil {
				continue
			}
			if evt.Metadata.DeviceWidth > 0 && evt.Metadata.DeviceHeight > 0 {
				entry.setViewport(evt.Metadata.DeviceWidth, evt.Metadata.DeviceHeight, "", "")
			}

			cancelInputRefresh()

			now := time.Now()
			if !gotFirstFrame || now.Sub(lastSent) >= minInterval {
				u, t := refreshMeta(false)
				vw, vh := entry.viewport()
				scale := evt.Metadata.PageScaleFactor
				if scale <= 0 {
					scale = 1
				}
				writeSSEEvent(w, flusher, "frame", FramePayload{
					Seq:            seq.Add(1),
					Mime:           "image/jpeg",
					DataB64:        evt.Data,
					ViewportWidth:  vw,
					ViewportHeight: vh,
					PageScale:      scale,
					URL:            u,
					Title:          t,
				})
				lastSent = now
				gotFirstFrame = true
			}

			// Always acknowledge the frame so Chromium's screencast backpressure stays healthy.
			ackCtx, ackCancel := context.WithTimeout(streamCtx, 2*time.Second)
			_ = entry.target.AckScreencastFrame(ackCtx, evt.SessionID)
			ackCancel()
		}
	}
}

func writeSSEEvent(w http.ResponseWriter, flusher http.Flusher, event string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, string(raw))
	flusher.Flush()
}
