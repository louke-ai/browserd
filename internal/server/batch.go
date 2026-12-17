package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"browserd/internal/automation"
	"browserd/internal/domprune"
	"browserd/internal/session"
)

const (
	maxBatchSteps          = 20
	defaultBatchTimeoutMs  = 5000
)

// allowedBatchActions enumerates the L0/L1 atomic actions permitted inside a batch.
// L2 actions (such as "submit") are intentionally excluded so high-risk mutations
// always go through standalone kernel governance approval.
var allowedBatchActions = map[string]bool{
	"navigate":          true,
	"click":             true,
	"hover":             true,
	"type":              true,
	"paste":             true,
	"press_key":         true,
	"select_option":     true,
	"check":             true,
	"scroll":            true,
	"upload_file":       true,
	"wait_for_selector": true,
	"assert":            true,
	"extract":           true,
	"frame_switch":      true,
}

// BatchInput is the ToolRPC input payload for the L1 "batch" action.
type BatchInput struct {
	Profile         json.RawMessage  `json:"profile,omitempty"`
	Speed           string           `json:"speed,omitempty"`            // "fast" (default) | "human"
	StopOnError     *bool            `json:"stop_on_error,omitempty"`    // default true
	IncludeSnapshot *bool            `json:"include_snapshot,omitempty"` // default true
	TimeoutMs       int              `json:"timeout_ms,omitempty"`       // per-step Auto-Wait timeout (default 5000ms)
	Steps           []BatchStepInput `json:"steps"`
}

// BatchStepInput represents one atomic browser step inside a batch.
type BatchStepInput struct {
	Action      string   `json:"action"`
	URL         string   `json:"url,omitempty"`
	Selector    string   `json:"selector,omitempty"`
	Ref         int      `json:"ref,omitempty"`
	SnapshotID  string   `json:"snapshot_id,omitempty"`
	Frame       string   `json:"frame,omitempty"`
	Text        string   `json:"text,omitempty"`
	HTML        string   `json:"html,omitempty"`
	FilePath    string   `json:"file_path,omitempty"`
	FilePaths   []string `json:"file_paths,omitempty"`
	ClearFirst  bool     `json:"clear_first,omitempty"`
	Button      string   `json:"button,omitempty"`
	ClickCount  int      `json:"click_count,omitempty"`
	Key         string   `json:"key,omitempty"`
	Repeat      int      `json:"repeat,omitempty"`
	Value       string   `json:"value,omitempty"`
	Label       string   `json:"label,omitempty"`
	Index       *int     `json:"index,omitempty"`
	Checked     *bool    `json:"checked,omitempty"`
	To          string   `json:"to,omitempty"`
	DeltaX      int      `json:"delta_x,omitempty"`
	DeltaY      int      `json:"delta_y,omitempty"`
	State       string   `json:"state,omitempty"`
	Source      string   `json:"source,omitempty"`
	Attribute   string   `json:"attribute,omitempty"`
	Regex       string   `json:"regex,omitempty"`
	URLContains string   `json:"url_contains,omitempty"`
	Main        bool     `json:"main,omitempty"`
	As          string   `json:"as,omitempty"`
	WaitMs      int      `json:"wait_ms,omitempty"`
}

// BatchStepTrace records the compact execution outcome of one step in a batch.
type BatchStepTrace struct {
	Index      int    `json:"index"`
	Action     string `json:"action"`
	OK         bool   `json:"ok"`
	DurationMs int64  `json:"duration_ms"`
	Error      string `json:"error,omitempty"`
	Extracted  string `json:"extracted,omitempty"`
}

// ValidateBatchInput checks step bounds and enforces the L0/L1 allowlist (blocking L2 submit etc.).
func ValidateBatchInput(in BatchInput) error {
	if len(in.Steps) == 0 {
		return fmt.Errorf("batch requires at least 1 step in 'steps'")
	}
	if len(in.Steps) > maxBatchSteps {
		return fmt.Errorf("batch supports at most %d steps (got %d)", maxBatchSteps, len(in.Steps))
	}
	if in.Speed != "" && in.Speed != "fast" && in.Speed != "human" {
		return fmt.Errorf("batch speed must be 'fast' or 'human', got %q", in.Speed)
	}
	for i, st := range in.Steps {
		act := strings.TrimSpace(st.Action)
		if act == "" {
			return fmt.Errorf("batch step[%d] missing required 'action'", i)
		}
		if !allowedBatchActions[act] {
			return fmt.Errorf("batch step[%d] action %q is not permitted inside batch (L2 actions such as submit must be invoked standalone)", i, act)
		}
	}
	return nil
}

func (s *Server) executeBatch(ctx context.Context, sess *session.Session, rawInput json.RawMessage) (map[string]interface{}, error) {
	var in BatchInput
	if err := json.Unmarshal(rawInput, &in); err != nil {
		return nil, fmt.Errorf("invalid batch payload: %w", err)
	}
	if err := ValidateBatchInput(in); err != nil {
		return nil, err
	}

	human := strings.EqualFold(strings.TrimSpace(in.Speed), "human")
	stopOnError := in.StopOnError == nil || *in.StopOnError
	timeoutMs := in.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = defaultBatchTimeoutMs
	}
	stepCtx := session.WithActionTimeout(ctx, time.Duration(timeoutMs)*time.Millisecond)

	beforeURL := sess.PageURL()
	beforePruned := sess.LastPruned

	traces := make([]BatchStepTrace, 0, len(in.Steps))
	extracted := make(map[string]string)
	completedCount := 0
	failedIdx := -1
	var firstErr string

	for i, st := range in.Steps {
		t0 := time.Now()
		val, stepErr := executeSingleBatchStep(stepCtx, sess, st, human, timeoutMs)
		durMs := time.Since(t0).Milliseconds()

		tr := BatchStepTrace{
			Index:      i,
			Action:     st.Action,
			OK:         stepErr == nil,
			DurationMs: durMs,
		}
		if stepErr != nil {
			tr.Error = stepErr.Error()
			traces = append(traces, tr)
			if failedIdx < 0 {
				failedIdx = i
				firstErr = stepErr.Error()
			}
			if stopOnError {
				break
			}
			continue
		}
		completedCount++
		if st.Action == "extract" {
			tr.Extracted = val
			key := strings.TrimSpace(st.As)
			if key == "" {
				key = fmt.Sprintf("step_%d", i)
			}
			extracted[key] = val
		}
		traces = append(traces, tr)

		if st.WaitMs > 0 {
			w := st.WaitMs
			if w > 15000 {
				w = 15000
			}
			_ = sess.ExecuteWait(stepCtx, time.Duration(w)*time.Millisecond)
		}
	}

	out := map[string]interface{}{
		"action":          "batch",
		"total_steps":     len(in.Steps),
		"completed_steps": completedCount,
		"steps":           traces,
	}
	if len(extracted) > 0 {
		out["extracted"] = extracted
	}
	if failedIdx >= 0 {
		out["status"] = "partial_error"
		out["failed_step_index"] = failedIdx
		out["error"] = firstErr
	} else {
		out["status"] = "ok"
	}

	attachPostActionSnapshot(stepCtx, sess, out, beforeURL, beforePruned, 0, in.IncludeSnapshot)
	return out, nil
}

func executeSingleBatchStep(ctx context.Context, sess *session.Session, st BatchStepInput, human bool, timeoutMs int) (string, error) {
	switch st.Action {
	case "navigate":
		if strings.TrimSpace(st.URL) == "" {
			return "", fmt.Errorf("navigate requires 'url'")
		}
		if err := sess.NavigateWithWait(ctx, st.URL, st.WaitMs); err != nil {
			return "", err
		}
		// Refresh pruned ref map after navigation so subsequent ref-based steps see the new page.
		_, _ = sess.PrunePage(ctx)
		return "", nil

	case "click":
		btn := st.Button
		if btn == "" {
			btn = "left"
		}
		cnt := st.ClickCount
		if cnt <= 0 {
			cnt = 1
		}
		if st.Ref > 0 {
			return "", sess.ClickRef(ctx, st.Ref, btn, cnt, human, st.SnapshotID)
		}
		if strings.TrimSpace(st.Selector) != "" {
			loc := parseSelectorLocator(st.Selector)
			return "", sess.Click(ctx, loc, st.Frame, automation.ClickOptions{
				Button:     btn,
				ClickCount: cnt,
				Human:      human,
			})
		}
		return "", fmt.Errorf("click requires 'ref' or 'selector'")

	case "hover":
		loc, err := resolveActionLocator(ctx, sess, st.Ref, st.Selector, st.Frame)
		if err != nil {
			return "", err
		}
		return "", sess.Hover(ctx, loc, st.Frame)

	case "type":
		if st.SnapshotID != "" && st.Ref > 0 {
			if err := sess.ValidateSnapshotID(st.SnapshotID); err != nil {
				return "", err
			}
		}
		var loc *automation.Locator
		if strings.TrimSpace(st.Selector) != "" || st.Ref > 0 {
			parsed, err := resolveActionLocator(ctx, sess, st.Ref, st.Selector, st.Frame)
			if err != nil {
				return "", err
			}
			loc = &parsed
		}
		mode := "insert"
		if human {
			mode = "human"
		}
		return "", sess.Type(ctx, loc, st.Frame, st.Text, automation.TypeOptions{
			Clear: st.ClearFirst,
			Mode:  mode,
		})

	case "paste":
		if st.SnapshotID != "" && st.Ref > 0 {
			if err := sess.ValidateSnapshotID(st.SnapshotID); err != nil {
				return "", err
			}
		}
		var loc *automation.Locator
		if strings.TrimSpace(st.Selector) != "" || st.Ref > 0 {
			parsed, err := resolveActionLocator(ctx, sess, st.Ref, st.Selector, st.Frame)
			if err != nil {
				return "", err
			}
			loc = &parsed
		}
		_, _, err := sess.PasteContent(ctx, loc, st.Frame, automation.PasteOptions{
			Text:     st.Text,
			HTML:     st.HTML,
			FilePath: st.FilePath,
			Clear:    st.ClearFirst,
		})
		return "", err

	case "press_key":
		key := st.Key
		if key == "" {
			key = st.Text
		}
		if st.Repeat > 1 {
			return "", sess.PressKey(ctx, key, st.Repeat)
		}
		return "", sess.ExecutePressKey(ctx, key)

	case "select_option":
		loc, err := resolveActionLocator(ctx, sess, st.Ref, st.Selector, st.Frame)
		if err != nil {
			return "", err
		}
		val := st.Value
		if val == "" {
			val = st.Text
		}
		return "", sess.SelectOption(ctx, loc, st.Frame, automation.SelectOptions{
			Value: val,
			Label: st.Label,
			Index: st.Index,
		})

	case "check":
		loc, err := resolveActionLocator(ctx, sess, st.Ref, st.Selector, st.Frame)
		if err != nil {
			return "", err
		}
		checked := true
		if st.Checked != nil {
			checked = *st.Checked
		}
		return "", sess.SetChecked(ctx, loc, st.Frame, checked)

	case "scroll":
		var loc *automation.Locator
		if strings.TrimSpace(st.Selector) != "" || st.Ref > 0 {
			parsed, err := resolveActionLocator(ctx, sess, st.Ref, st.Selector, st.Frame)
			if err != nil {
				return "", err
			}
			loc = &parsed
		}
		to := st.To
		if to == "" && loc != nil && st.DeltaX == 0 && st.DeltaY == 0 {
			to = "into_view"
		}
		return "", sess.Scroll(ctx, loc, st.Frame, automation.ScrollOptions{
			To:     to,
			DeltaX: st.DeltaX,
			DeltaY: st.DeltaY,
		})

	case "upload_file":
		loc, err := resolveActionLocator(ctx, sess, st.Ref, st.Selector, st.Frame)
		if err != nil {
			return "", err
		}
		paths := st.FilePaths
		if len(paths) == 0 && strings.TrimSpace(st.FilePath) != "" {
			paths = []string{st.FilePath}
		}
		return "", sess.UploadFile(ctx, loc, st.Frame, paths)

	case "wait_for_selector":
		loc, err := resolveActionLocator(ctx, sess, st.Ref, st.Selector, st.Frame)
		if err != nil {
			return "", err
		}
		w := st.WaitMs
		if w <= 0 {
			w = timeoutMs
		}
		return "", waitForLocator(ctx, sess, loc, st.Frame, st.State, time.Duration(w)*time.Millisecond)

	case "assert":
		var loc automation.Locator
		if strings.TrimSpace(st.Selector) != "" || st.Ref > 0 {
			parsed, err := resolveActionLocator(ctx, sess, st.Ref, st.Selector, st.Frame)
			if err != nil {
				return "", err
			}
			loc = parsed
		}
		return "", assertLocator(ctx, sess, st.State, loc, st.Frame, st.Text)

	case "extract":
		var loc *automation.Locator
		if strings.TrimSpace(st.Selector) != "" || st.Ref > 0 {
			parsed, err := resolveActionLocator(ctx, sess, st.Ref, st.Selector, st.Frame)
			if err != nil {
				return "", err
			}
			loc = &parsed
		}
		src := st.Source
		if src == "" {
			src = "text"
		}
		return sess.ExtractScalar(ctx, loc, st.Frame, src, st.Attribute)

	case "frame_switch":
		return "", sess.SwitchFrame(ctx, st.Selector, st.URLContains, st.Main)

	default:
		return "", fmt.Errorf("unsupported batch step action %q", st.Action)
	}
}

// ensure domprune import used cleanly by batch snapshot diffing.
var _ *domprune.PruneResult
