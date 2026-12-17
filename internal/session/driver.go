package session

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"browserd/internal/automation"
	"browserd/internal/cdp"
	"browserd/internal/domprune"
	"browserd/internal/kinematics"
)

// Compile-time check that *Session implements automation.Driver.
var _ automation.Driver = (*Session)(nil)

func locatorQueryArgs(loc automation.Locator) (strategy, query string, exact bool, nth int, pierce bool, err error) {
	switch {
	case loc.CSS != "":
		return "css", loc.CSS, false, loc.Nth, loc.Pierce, nil
	case loc.XPath != "":
		return "xpath", loc.XPath, false, loc.Nth, loc.Pierce, nil
	case loc.Text != "":
		return "text", loc.Text, loc.Exact, loc.Nth, loc.Pierce, nil
	default:
		return "", "", false, 0, false, fmt.Errorf("locator does not carry a DOM query strategy (%q)", loc.Strategy())
	}
}

func (s *Session) clientAndContextForFrame(ctx context.Context, frameSelector string) (*cdp.Client, int64, error) {
	client, ctxID := s.activeClientAndContext()
	if client == nil {
		return nil, 0, fmt.Errorf("session has no active CDP client")
	}
	if strings.TrimSpace(frameSelector) != "" {
		_, resolvedCtxID, err := client.ResolveFrameContext(ctx, frameSelector, "")
		if err != nil {
			return nil, 0, err
		}
		return client, resolvedCtxID, nil
	}
	return client, ctxID, nil
}

func findPrunedNodeMatching(nodes []*domprune.PrunedNode, ax *automation.AXLocator) *domprune.PrunedNode {
	if ax == nil {
		return nil
	}
	// Pass 1: exact name match
	for _, node := range nodes {
		if (ax.Role == "" || strings.EqualFold(node.Role, ax.Role)) &&
			(ax.Name == "" || strings.EqualFold(strings.TrimSpace(node.Name), strings.TrimSpace(ax.Name))) {
			return node
		}
	}
	if ax.Exact || ax.Name == "" {
		return nil
	}
	// Pass 2: case-insensitive contains fallback
	needle := strings.ToLower(strings.TrimSpace(ax.Name))
	for _, node := range nodes {
		if (ax.Role == "" || strings.EqualFold(node.Role, ax.Role)) &&
			strings.Contains(strings.ToLower(node.Name), needle) {
			return node
		}
	}
	return nil
}

func (s *Session) afterNavigationWait(ctx context.Context, waitUntil string, settleMs int) error {
	mode := strings.ToLower(strings.TrimSpace(waitUntil))
	switch mode {
	case "commit":
		return nil
	case "dom", "load":
		ms := settleMs
		if ms <= 0 {
			ms = 300
		}
		return s.WaitPageSettle(ctx, time.Duration(ms)*time.Millisecond, 10*time.Second)
	default: // "settle" or empty
		ms := settleMs
		if ms <= 0 {
			ms = 600
		}
		return s.WaitPageSettle(ctx, time.Duration(ms)*time.Millisecond, 12*time.Second)
	}
}

// --- automation.Driver Navigation ---

func (s *Session) Navigate(ctx context.Context, targetURL, waitUntil string, settleMs int) error {
	_ = s.Activate(ctx)
	s.mu.Lock()
	client := s.CDPClient
	s.activeFrameID = ""
	s.activeFrameLabel = ""
	s.activeContextID = 0
	s.LastPruned = nil
	s.mu.Unlock()

	if err := client.Call(ctx, "Page.navigate", map[string]any{"url": targetURL}, nil); err != nil {
		return fmt.Errorf("page navigate: %w", err)
	}
	s.mu.Lock()
	s.lastURL = targetURL
	s.mu.Unlock()

	// Brief yield for navigation commit before checking settle
	if waitUntil != "commit" {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return s.afterNavigationWait(ctx, waitUntil, settleMs)
}

func (s *Session) Reload(ctx context.Context, ignoreCache bool, waitUntil string, settleMs int) error {
	if err := s.ReloadPage(ctx, ignoreCache); err != nil {
		return err
	}
	return s.afterNavigationWait(ctx, waitUntil, settleMs)
}

// ReloadPage calls CDP Page.reload and clears frame state.
func (s *Session) ReloadPage(ctx context.Context, ignoreCache bool) error {
	s.mu.Lock()
	client := s.CDPClient
	s.activeFrameID = ""
	s.activeFrameLabel = ""
	s.activeContextID = 0
	s.LastPruned = nil
	s.mu.Unlock()
	if err := client.Call(ctx, "Page.reload", map[string]any{"ignoreCache": ignoreCache}, nil); err != nil {
		return fmt.Errorf("page reload: %w", err)
	}
	return nil
}

func (s *Session) GoBack(ctx context.Context, waitUntil string, settleMs int) error {
	if err := s.GoHistory(ctx, -1); err != nil {
		return err
	}
	return s.afterNavigationWait(ctx, waitUntil, settleMs)
}

func (s *Session) GoForward(ctx context.Context, waitUntil string, settleMs int) error {
	if err := s.GoHistory(ctx, 1); err != nil {
		return err
	}
	return s.afterNavigationWait(ctx, waitUntil, settleMs)
}

func (s *Session) WaitSettle(ctx context.Context, settle, timeout time.Duration) error {
	return s.WaitPageSettle(ctx, settle, timeout)
}

// --- automation.Driver Element Interactions ---

func (s *Session) Click(ctx context.Context, loc automation.Locator, frame string, opts automation.ClickOptions) error {
	_ = s.Activate(ctx)
	if loc.Coords != nil {
		return s.HumanClickButton(ctx, loc.Coords.X, loc.Coords.Y, loc.Coords.W, loc.Coords.H, opts.Button, opts.ClickCount, opts.Human)
	}
	if loc.AX != nil {
		pruned, err := s.PrunePage(ctx)
		if err != nil {
			return err
		}
		node := findPrunedNodeMatching(pruned.Nodes, loc.AX)
		if node == nil {
			return fmt.Errorf("ax click target %s:%s not found", loc.AX.Role, loc.AX.Name)
		}
		quads, err := s.CDPClient.GetContentQuads(ctx, node.BackendNodeID)
		if err != nil || len(quads) == 0 {
			_ = s.CDPClient.ScrollIntoViewIfNeeded(ctx, node.BackendNodeID)
			quads, err = s.CDPClient.GetContentQuads(ctx, node.BackendNodeID)
			if err != nil || len(quads) == 0 {
				return fmt.Errorf("ax target quads not found: %w", err)
			}
		}
		b := quads[0]
		return s.HumanClickButton(ctx, b.CenterX, b.CenterY, b.Width, b.Height, opts.Button, opts.ClickCount, opts.Human)
	}

	client, ctxID, err := s.clientAndContextForFrame(ctx, frame)
	if err != nil {
		return err
	}
	strategy, query, exact, nth, pierce, err := locatorQueryArgs(loc)
	if err != nil {
		return err
	}
	// Inside isolated iframe worlds, viewport coordinates are frame-relative, so use direct DOM click.
	if ctxID > 0 {
		return client.ClickElementJS(ctx, ctxID, strategy, query, exact, nth, pierce)
	}
	box, found, err := queryStableTargetBox(ctx, client, ctxID, strategy, query, exact, nth, pierce)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("click target (%s=%q) not found", strategy, query)
	}
	if box.Width <= 0 || box.Height <= 0 {
		return fmt.Errorf("click target (%s=%q) is not visible", strategy, query)
	}
	return s.HumanClickButton(ctx, box.CenterX, box.CenterY, box.Width, box.Height, opts.Button, opts.ClickCount, opts.Human)
}

type actionTimeoutCtxKey struct{}

// WithActionTimeout attaches an Auto-Waiting timeout for element actionability checks (default 5s, max 15s).
func WithActionTimeout(ctx context.Context, d time.Duration) context.Context {
	if d <= 0 {
		return ctx
	}
	if d > 15*time.Second {
		d = 15 * time.Second
	}
	return context.WithValue(ctx, actionTimeoutCtxKey{}, d)
}

func actionTimeoutFromCtx(ctx context.Context) time.Duration {
	if v, ok := ctx.Value(actionTimeoutCtxKey{}).(time.Duration); ok && v > 0 {
		return v
	}
	return 5 * time.Second
}

// queryStableTargetBox implements Playwright-style Auto-Waiting: it polls until the target
// element is attached, visible (width/height > 0), and positionally stable across two
// consecutive samples (within 2px), up to the context action timeout (default 5s).
func queryStableTargetBox(ctx context.Context, client *cdp.Client, ctxID int64, strategy, query string, exact bool, nth int, pierce bool) (cdp.BoundingBox, bool, error) {
	const (
		waitPollInterval   = 100 * time.Millisecond
		stablePollInterval = 60 * time.Millisecond
		maxStableWait      = 600 * time.Millisecond
		tolPx              = 2.0
	)
	waitBudget := actionTimeoutFromCtx(ctx)
	waitDeadline := time.Now().Add(waitBudget)

	var box cdp.BoundingBox
	var found bool
	var err error
	for {
		box, found, err = client.QueryTargetBox(ctx, ctxID, strategy, query, exact, nth, pierce)
		if err == nil && found && box.Width > 0 && box.Height > 0 {
			break
		}
		if time.Now().After(waitDeadline) {
			return box, found, err
		}
		select {
		case <-ctx.Done():
			return box, found, ctx.Err()
		case <-time.After(waitPollInterval):
		}
	}

	stableDeadline := time.Now().Add(maxStableWait)
	if waitDeadline.Before(stableDeadline) {
		stableDeadline = waitDeadline
	}
	prev := box
	for time.Now().Before(stableDeadline) {
		select {
		case <-ctx.Done():
			return prev, true, nil
		case <-time.After(stablePollInterval):
		}
		cur, ok, qErr := client.QueryTargetBox(ctx, ctxID, strategy, query, exact, nth, pierce)
		if qErr != nil || !ok || cur.Width <= 0 || cur.Height <= 0 {
			return prev, true, nil
		}
		if absDiff(cur.X, prev.X) <= tolPx &&
			absDiff(cur.Y, prev.Y) <= tolPx &&
			absDiff(cur.Width, prev.Width) <= tolPx &&
			absDiff(cur.Height, prev.Height) <= tolPx {
			return cur, true, nil
		}
		prev = cur
	}
	return prev, true, nil
}

func absDiff(a, b float64) float64 {
	if a >= b {
		return a - b
	}
	return b - a
}

func (s *Session) Hover(ctx context.Context, loc automation.Locator, frame string) error {
	if loc.Coords != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.CurrentMousePos = kinematics.Point{X: loc.Coords.X, Y: loc.Coords.Y}
		return s.CDPClient.Call(ctx, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseMoved", "x": loc.Coords.X, "y": loc.Coords.Y,
		}, nil)
	}
	if loc.AX != nil {
		return s.ExecuteHover(ctx, loc.AX.Role, loc.AX.Name, "")
	}
	client, ctxID, err := s.clientAndContextForFrame(ctx, frame)
	if err != nil {
		return err
	}
	strategy, query, exact, nth, pierce, err := locatorQueryArgs(loc)
	if err != nil {
		return err
	}
	box, found, err := client.QueryTargetBox(ctx, ctxID, strategy, query, exact, nth, pierce)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("hover target (%s=%q) not found", strategy, query)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.CurrentMousePos = kinematics.Point{X: box.CenterX, Y: box.CenterY}
	return client.Call(ctx, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseMoved", "x": box.CenterX, "y": box.CenterY,
	}, nil)
}

// TrySetActiveInputValue atomically writes value to document.activeElement when it is a
// writable native <input> or <textarea> (e.g. after clicking a Click-to-Edit control).
func (s *Session) TrySetActiveInputValue(ctx context.Context, frame, value string) (bool, error) {
	client, ctxID, err := s.clientAndContextForFrame(ctx, frame)
	if err != nil {
		return false, err
	}
	return client.SetActiveInputValue(ctx, ctxID, value)
}

func (s *Session) Type(ctx context.Context, loc *automation.Locator, frame string, text string, opts automation.TypeOptions) error {
	_ = s.Activate(ctx)
	if opts.FromFile {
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
	text = automation.ApplyTextReplacements(text, opts.Replace)

	if loc != nil {
		client, ctxID, err := s.clientAndContextForFrame(ctx, frame)
		if err != nil {
			return err
		}
		if loc.AX == nil && loc.Coords == nil {
			strategy, query, exact, nth, pierce, lErr := locatorQueryArgs(*loc)
			if lErr != nil {
				return lErr
			}
			// For native <input>/<textarea> with clear=true, atomically write & verify value via
			// React/Vue/Angular-compatible native setter so async page focus-stealing can NEVER
			// hijack global Ctrl+A/Backspace and wipe another editor (e.g. article body).
			if opts.Clear {
				applied, setErr := client.SetInputValue(ctx, ctxID, strategy, query, exact, nth, pierce, text)
				if setErr != nil {
					return setErr
				}
				if applied {
					return nil
				}
			}
			// Focus directly via DOM first so sticky top toolbars overlapping the target's
			// viewport box are never accidentally clicked (and focus never stays in a prior editor).
			// If FocusElement fails (e.g. Click-to-Edit display container that reveals an <input> on click),
			// click to activate edit mode, wait briefly, and retry atomic SetActiveInputValue.
			if fErr := client.FocusElement(ctx, ctxID, strategy, query, exact, nth, pierce); fErr != nil {
				if ctxID > 0 {
					if cErr := client.ClickElementJS(ctx, ctxID, strategy, query, exact, nth, pierce); cErr != nil {
						return fErr
					}
				} else if cErr := s.Click(ctx, *loc, frame, automation.ClickOptions{Button: "left", ClickCount: 1, Human: true}); cErr != nil {
					return cErr
				}
				time.Sleep(150 * time.Millisecond)
				if opts.Clear {
					if applied, setErr := client.SetActiveInputValue(ctx, ctxID, text); setErr != nil {
						return setErr
					} else if applied {
						return nil
					}
				}
			}
		} else {
			if err := s.Click(ctx, *loc, frame, automation.ClickOptions{Button: "left", ClickCount: 1, Human: true}); err != nil {
				return err
			}
			time.Sleep(150 * time.Millisecond)
			if opts.Clear {
				if applied, setErr := client.SetActiveInputValue(ctx, ctxID, text); setErr != nil {
					return setErr
				} else if applied {
					return nil
				}
			}
		}
		time.Sleep(80 * time.Millisecond)
	}

	if opts.Clear {
		if err := s.ExecutePressKey(ctx, "Control+a"); err != nil {
			return fmt.Errorf("clear select all: %w", err)
		}
		if err := s.ExecutePressKey(ctx, "Backspace"); err != nil {
			return fmt.Errorf("clear backspace: %w", err)
		}
		time.Sleep(50 * time.Millisecond)
	}

	switch strings.ToLower(strings.TrimSpace(opts.Mode)) {
	case "insert":
		s.mu.Lock()
		client := s.CDPClient
		s.mu.Unlock()
		return client.InsertText(ctx, text)
	default:
		return s.HumanType(ctx, text, false)
	}
}

func (s *Session) PressKey(ctx context.Context, keyCombo string, repeat int) error {
	if repeat <= 0 {
		repeat = 1
	}
	for i := 0; i < repeat; i++ {
		if err := s.ExecutePressKey(ctx, keyCombo); err != nil {
			return err
		}
		if i+1 < repeat {
			time.Sleep(40 * time.Millisecond)
		}
	}
	return nil
}

func (s *Session) SelectOption(ctx context.Context, loc automation.Locator, frame string, opts automation.SelectOptions) error {
	client, ctxID, err := s.clientAndContextForFrame(ctx, frame)
	if err != nil {
		return err
	}
	strategy, query, exact, nth, pierce, err := locatorQueryArgs(loc)
	if err != nil {
		return err
	}
	return client.SelectOptionAdvanced(ctx, ctxID, strategy, query, exact, nth, pierce, opts.Value, opts.Label, opts.Index)
}

func (s *Session) SetChecked(ctx context.Context, loc automation.Locator, frame string, checked bool) error {
	client, ctxID, err := s.clientAndContextForFrame(ctx, frame)
	if err != nil {
		return err
	}
	strategy, query, exact, nth, pierce, err := locatorQueryArgs(loc)
	if err != nil {
		return err
	}
	return client.SetChecked(ctx, ctxID, strategy, query, exact, nth, pierce, checked)
}

func (s *Session) UploadFile(ctx context.Context, loc automation.Locator, frame string, paths []string) error {
	resolved, err := resolveUploadPaths(ctx, paths)
	if err != nil {
		return err
	}
	if captcha, _ := s.DetectCaptcha(ctx); captcha {
		return fmt.Errorf("upload_file stopped because the page requires human verification")
	}
	s.mu.Lock()
	client := s.CDPClient
	s.mu.Unlock()
	if client != nil && strings.TrimSpace(loc.CSS) != "" && strings.TrimSpace(frame) == "" {
		if directErr := client.SetFileInputFiles(ctx, loc.CSS, resolved); directErr == nil {
			return nil
		}
	}
	// Fallback: silently intercept native file chooser dialog via CDP Page.setInterceptFileChooserDialog
	// when the target is a clickable upload button or dynamically creates <input type="file"> on click.
	return s.UploadFileViaChooser(ctx, loc, frame, resolved)
}

// DescribeUploadTarget returns best-effort metadata about the matched upload target
// (including total match_count for CSS selectors) so recording agents immediately see
// which control received the file and whether the selector was ambiguous.
func (s *Session) DescribeUploadTarget(ctx context.Context, loc automation.Locator, frame string) map[string]any {
	css := strings.TrimSpace(loc.CSS)
	if css == "" {
		return nil
	}
	client, ctxID, err := s.clientAndContextForFrame(ctx, frame)
	if err != nil || client == nil {
		return nil
	}
	cssJSON, err := json.Marshal(css)
	if err != nil {
		return nil
	}
	js := fmt.Sprintf(`(() => {
		const sel = %s;
		let nodes;
		try { nodes = document.querySelectorAll(sel); } catch (_) { return null; }
		if (!nodes || nodes.length === 0) return null;
		const el = nodes[0];
		const trim = (v, n) => {
			const s = String(v || '').replace(/\s+/g, ' ').trim();
			return s.length > n ? s.slice(0, n) : s;
		};
		let label = '';
		if (el.id) {
			const lbl = document.querySelector('label[for="' + el.id.replace(/"/g, '\\"') + '"]');
			if (lbl) label = trim(lbl.innerText || lbl.textContent, 40);
		}
		if (!label && el.closest) {
			const wrap = el.closest('label, .form-group, .upload, [class*="upload"], [class*="cover"]');
			if (wrap) label = trim(wrap.innerText || wrap.textContent, 40);
		}
		const out = {
			selector: sel,
			match_count: nodes.length,
			tag: (el.tagName || '').toLowerCase()
		};
		const t = el.getAttribute ? (el.getAttribute('type') || '') : '';
		if (t) out.type = t;
		const acc = el.getAttribute ? (el.getAttribute('accept') || '') : '';
		if (acc) out.accept = acc;
		const nm = el.getAttribute ? (el.getAttribute('name') || '') : '';
		if (nm) out.name = nm;
		if (el.id) out.id = trim(el.id, 40);
		const cls = typeof el.className === 'string' ? trim(el.className, 60) : '';
		if (cls) out.class = cls;
		if (label) out.nearby_label = label;
		return out;
	})()`, string(cssJSON))
	raw, evalErr := client.EvalInContext(ctx, ctxID, js)
	if evalErr != nil || len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var meta map[string]any
	if json.Unmarshal(raw, &meta) != nil || len(meta) == 0 {
		return nil
	}
	return meta
}

func (s *Session) Scroll(ctx context.Context, loc *automation.Locator, frame string, opts automation.ScrollOptions) error {
	client, ctxID, err := s.clientAndContextForFrame(ctx, frame)
	if err != nil {
		return err
	}
	if loc == nil {
		return client.ScrollTarget(ctx, ctxID, "", "", false, 0, false, opts.To, opts.DeltaX, opts.DeltaY)
	}
	strategy, query, exact, nth, pierce, err := locatorQueryArgs(*loc)
	if err != nil {
		return err
	}
	return client.ScrollTarget(ctx, ctxID, strategy, query, exact, nth, pierce, opts.To, opts.DeltaX, opts.DeltaY)
}

func (s *Session) DragDrop(ctx context.Context, from, to automation.Locator, frame string, steps int) error {
	resolveBox := func(loc automation.Locator) (cdp.BoundingBox, error) {
		if loc.Coords != nil {
			return cdp.BoundingBox{CenterX: loc.Coords.X, CenterY: loc.Coords.Y}, nil
		}
		client, ctxID, err := s.clientAndContextForFrame(ctx, frame)
		if err != nil {
			return cdp.BoundingBox{}, err
		}
		strategy, query, exact, nth, pierce, err := locatorQueryArgs(loc)
		if err != nil {
			return cdp.BoundingBox{}, err
		}
		box, found, err := client.QueryTargetBox(ctx, ctxID, strategy, query, exact, nth, pierce)
		if err != nil {
			return cdp.BoundingBox{}, err
		}
		if !found {
			return cdp.BoundingBox{}, fmt.Errorf("drag_drop target (%s=%q) not found", strategy, query)
		}
		return box, nil
	}
	fromBox, err := resolveBox(from)
	if err != nil {
		return err
	}
	toBox, err := resolveBox(to)
	if err != nil {
		return err
	}
	return s.DragBetween(ctx, fromBox.CenterX, fromBox.CenterY, toBox.CenterX, toBox.CenterY, steps)
}

// --- automation.Driver Condition & Observation Primitives ---

func (s *Session) CheckLocatorState(ctx context.Context, loc automation.Locator, frame, state string) (bool, error) {
	if loc.AX != nil {
		pruned, err := s.PrunePage(ctx)
		if err != nil {
			return false, err
		}
		node := findPrunedNodeMatching(pruned.Nodes, loc.AX)
		st := strings.ToLower(strings.TrimSpace(state))
		if st == "hidden" {
			return node == nil, nil
		}
		return node != nil, nil
	}
	client, ctxID, err := s.clientAndContextForFrame(ctx, frame)
	if err != nil {
		return false, err
	}
	strategy, query, exact, nth, pierce, err := locatorQueryArgs(loc)
	if err != nil {
		return false, err
	}
	return client.CheckElementState(ctx, ctxID, strategy, query, exact, nth, pierce, state)
}

func (s *Session) CountLocator(ctx context.Context, loc automation.Locator, frame string) (int, error) {
	if loc.AX != nil {
		pruned, err := s.PrunePage(ctx)
		if err != nil {
			return 0, err
		}
		count := 0
		needle := strings.ToLower(strings.TrimSpace(loc.AX.Name))
		for _, node := range pruned.Nodes {
			if loc.AX.Role != "" && !strings.EqualFold(node.Role, loc.AX.Role) {
				continue
			}
			if loc.AX.Name != "" {
				if loc.AX.Exact {
					if !strings.EqualFold(strings.TrimSpace(node.Name), strings.TrimSpace(loc.AX.Name)) {
						continue
					}
				} else if !strings.Contains(strings.ToLower(node.Name), needle) {
					continue
				}
			}
			count++
		}
		return count, nil
	}
	client, ctxID, err := s.clientAndContextForFrame(ctx, frame)
	if err != nil {
		return 0, err
	}
	strategy, query, exact, _, pierce, err := locatorQueryArgs(loc)
	if err != nil {
		return 0, err
	}
	return client.CountElements(ctx, ctxID, strategy, query, exact, pierce)
}

func (s *Session) ExtractScalar(ctx context.Context, loc *automation.Locator, frame, source, attr string) (string, error) {
	client, ctxID, err := s.clientAndContextForFrame(ctx, frame)
	if err != nil {
		return "", err
	}
	if loc == nil {
		return client.ExtractScalar(ctx, ctxID, "", "", false, 0, false, source, attr)
	}
	if loc.AX != nil {
		pruned, err := s.PrunePage(ctx)
		if err != nil {
			return "", err
		}
		node := findPrunedNodeMatching(pruned.Nodes, loc.AX)
		if node == nil {
			return "", fmt.Errorf("ax extract target %s:%s not found", loc.AX.Role, loc.AX.Name)
		}
		return node.Name, nil
	}
	strategy, query, exact, nth, pierce, err := locatorQueryArgs(*loc)
	if err != nil {
		return "", err
	}
	return client.ExtractScalar(ctx, ctxID, strategy, query, exact, nth, pierce, source, attr)
}

func (s *Session) ExtractList(ctx context.Context, itemLoc automation.Locator, frame string, fields map[string]automation.ExtractField, singleSource, singleAttr string, limit int) ([]any, error) {
	client, ctxID, err := s.clientAndContextForFrame(ctx, frame)
	if err != nil {
		return nil, err
	}
	strategy, query, exact, _, pierce, err := locatorQueryArgs(itemLoc)
	if err != nil {
		return nil, err
	}
	cdpFields := make(map[string]cdp.ExtractFieldSpec, len(fields))
	for k, f := range fields {
		cdpFields[k] = cdp.ExtractFieldSpec{
			Strategy: f.Strategy,
			Query:    f.Query,
			Source:   f.Source,
			Attr:     f.Attr,
		}
	}
	return client.ExtractList(ctx, ctxID, strategy, query, exact, pierce, cdpFields, singleSource, singleAttr, limit)
}

func (s *Session) CurrentURL(ctx context.Context) (string, error) {
	client, _ := s.activeClientAndContext()
	if client == nil {
		return "", fmt.Errorf("session has no active CDP client")
	}
	return client.EvalStringInContext(ctx, 0, `window.location.href || ""`)
}

func (s *Session) PageTitle(ctx context.Context) (string, error) {
	client, _ := s.activeClientAndContext()
	if client == nil {
		return "", fmt.Errorf("session has no active CDP client")
	}
	return client.EvalStringInContext(ctx, 0, `document.title || ""`)
}

// --- automation.Driver Browser Context ---

func (s *Session) SwitchTab(ctx context.Context, sel automation.TabSelector) error {
	return s.SwitchTabByCriteria(ctx, sel.Alias, sel.Index, sel.URLContains, sel.TitleContains, sel.Latest, sel.Main)
}

func (s *Session) SetDialogPolicy(policy automation.DialogPolicy) {
	s.ApplyDialogPolicy(DialogPolicy{
		Mode:       policy.Mode,
		PromptText: policy.PromptText,
	})
}

// --- automation.Driver Cookies & Storage ---

func (s *Session) GetCookies(ctx context.Context, urls []string) ([]automation.CookieSpec, error) {
	client, _ := s.activeClientAndContext()
	if client == nil {
		return nil, fmt.Errorf("session has no active CDP client")
	}
	raw, err := client.GetCookies(ctx, urls)
	if err != nil {
		return nil, err
	}
	out := make([]automation.CookieSpec, len(raw))
	for i, c := range raw {
		out[i] = automation.CookieSpec{
			Name:     c.Name,
			Value:    c.Value,
			URL:      c.URL,
			Domain:   c.Domain,
			Path:     c.Path,
			Secure:   c.Secure,
			HTTPOnly: c.HTTPOnly,
			SameSite: c.SameSite,
			Expires:  c.Expires,
		}
	}
	return out, nil
}

func (s *Session) SetCookie(ctx context.Context, c automation.CookieSpec) error {
	client, _ := s.activeClientAndContext()
	if client == nil {
		return fmt.Errorf("session has no active CDP client")
	}
	return client.SetCookie(ctx, cdp.Cookie{
		Name:     c.Name,
		Value:    c.Value,
		URL:      c.URL,
		Domain:   c.Domain,
		Path:     c.Path,
		Secure:   c.Secure,
		HTTPOnly: c.HTTPOnly,
		SameSite: c.SameSite,
		Expires:  c.Expires,
	})
}

func (s *Session) DeleteCookies(ctx context.Context, name, rawURL, domain, path string) error {
	client, _ := s.activeClientAndContext()
	if client == nil {
		return fmt.Errorf("session has no active CDP client")
	}
	return client.DeleteCookies(ctx, name, rawURL, domain, path)
}

func (s *Session) GetStorageItem(ctx context.Context, area, key string) (string, bool, error) {
	client, ctxID := s.activeClientAndContext()
	if client == nil {
		return "", false, fmt.Errorf("session has no active CDP client")
	}
	return client.GetStorageItem(ctx, ctxID, area, key)
}

func (s *Session) SetStorageItem(ctx context.Context, area, key, value string, remove bool) error {
	client, ctxID := s.activeClientAndContext()
	if client == nil {
		return fmt.Errorf("session has no active CDP client")
	}
	return client.SetStorageItem(ctx, ctxID, area, key, value, remove)
}

// --- automation.Driver Diagnostics & Media ---

func (s *Session) Screenshot(ctx context.Context, fullPage bool) (string, error) {
	return s.CaptureScreenshotWithOptions(ctx, fullPage)
}

func (s *Session) AXTreeSnippet(ctx context.Context, maxChars int) (string, error) {
	pruned, err := s.PrunePage(ctx)
	if err != nil || pruned == nil {
		return "", err
	}
	txt := pruned.FormattedText
	if maxChars > 0 && len(txt) > maxChars {
		return txt[:maxChars], nil
	}
	return txt, nil
}
