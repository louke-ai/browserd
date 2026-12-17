package automation

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

func registerInteractOps(r *Registry) {
	r.Register(&navigateOp{})
	r.Register(&reloadOp{})
	r.Register(&goBackOp{})
	r.Register(&goForwardOp{})
	r.Register(&clickOp{})
	r.Register(&hoverOp{})
	r.Register(&typeOp{})
	r.Register(&pasteOp{})
	r.Register(&pressKeyOp{})
	r.Register(&selectOp{})
	r.Register(&checkOp{})
	r.Register(&uploadFileOp{})
	r.Register(&scrollOp{})
	r.Register(&dragDropOp{})
}

// --- navigate ---

type navigateParams struct {
	URL       string `json:"url"`
	WaitUntil string `json:"wait_until,omitempty"` // commit, dom, settle (default)
	SettleMs  int    `json:"settle_ms,omitempty"`
}

type navigateOp struct{}

func (*navigateOp) Name() string        { return "navigate" }
func (*navigateOp) IsInteractive() bool { return false }
func (*navigateOp) Validate(raw json.RawMessage, _ *ValidateContext) error {
	var p navigateParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if strings.TrimSpace(p.URL) == "" {
		return fmt.Errorf("navigate requires non-empty url")
	}
	switch strings.ToLower(strings.TrimSpace(p.WaitUntil)) {
	case "", "commit", "dom", "load", "settle":
	default:
		return fmt.Errorf("navigate invalid wait_until %q", p.WaitUntil)
	}
	return nil
}
func (*navigateOp) Execute(ctx context.Context, rt *Runtime, _ *Step, raw json.RawMessage) error {
	var p navigateParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	targetURL := strings.TrimSpace(rt.RC.InterpolateString(p.URL))
	if targetURL == "" {
		return fmt.Errorf("navigate resolved url is empty")
	}
	waitUntil := strings.ToLower(strings.TrimSpace(p.WaitUntil))
	if waitUntil == "" {
		waitUntil = "settle"
	}
	return rt.Driver.Navigate(ctx, targetURL, waitUntil, p.SettleMs)
}

// --- reload ---

type reloadParams struct {
	IgnoreCache bool   `json:"ignore_cache,omitempty"`
	WaitUntil   string `json:"wait_until,omitempty"`
	SettleMs    int    `json:"settle_ms,omitempty"`
}

type reloadOp struct{}

func (*reloadOp) Name() string        { return "reload" }
func (*reloadOp) IsInteractive() bool { return false }
func (*reloadOp) Validate(raw json.RawMessage, _ *ValidateContext) error {
	var p reloadParams
	return decodeStrict(raw, &p)
}
func (*reloadOp) Execute(ctx context.Context, rt *Runtime, _ *Step, raw json.RawMessage) error {
	var p reloadParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	return rt.Driver.Reload(ctx, p.IgnoreCache, p.WaitUntil, p.SettleMs)
}

// --- go_back / go_forward ---

type historyParams struct {
	WaitUntil string `json:"wait_until,omitempty"`
	SettleMs  int    `json:"settle_ms,omitempty"`
}

type goBackOp struct{}

func (*goBackOp) Name() string        { return "go_back" }
func (*goBackOp) IsInteractive() bool { return false }
func (*goBackOp) Validate(raw json.RawMessage, _ *ValidateContext) error {
	var p historyParams
	return decodeStrict(raw, &p)
}
func (*goBackOp) Execute(ctx context.Context, rt *Runtime, _ *Step, raw json.RawMessage) error {
	var p historyParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	return rt.Driver.GoBack(ctx, p.WaitUntil, p.SettleMs)
}

type goForwardOp struct{}

func (*goForwardOp) Name() string        { return "go_forward" }
func (*goForwardOp) IsInteractive() bool { return false }
func (*goForwardOp) Validate(raw json.RawMessage, _ *ValidateContext) error {
	var p historyParams
	return decodeStrict(raw, &p)
}
func (*goForwardOp) Execute(ctx context.Context, rt *Runtime, _ *Step, raw json.RawMessage) error {
	var p historyParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	return rt.Driver.GoForward(ctx, p.WaitUntil, p.SettleMs)
}

// --- click ---

type clickParams struct {
	Target     *Target `json:"target"`
	Button     string  `json:"button,omitempty"`      // left (default), right, middle
	ClickCount int     `json:"click_count,omitempty"` // 1 (default), 2
	Human      *bool   `json:"human,omitempty"`       // default true
	Force      bool    `json:"force,omitempty"`       // skip visible readiness wait, require only attached
}

type clickOp struct{}

func (*clickOp) Name() string        { return "click" }
func (*clickOp) IsInteractive() bool { return true }
func (*clickOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	var p clickParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if err := validateTarget(p.Target, vctx); err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(p.Button)) {
	case "", "left", "right", "middle":
	default:
		return fmt.Errorf("click invalid button %q", p.Button)
	}
	return nil
}
func (*clickOp) Execute(ctx context.Context, rt *Runtime, step *Step, raw json.RawMessage) error {
	var p clickParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	human := true
	if p.Human != nil {
		human = *p.Human
	}
	readyState := "visible"
	if p.Force {
		readyState = "attached"
	}
	opts := ClickOptions{
		Button:     p.Button,
		ClickCount: p.ClickCount,
		Human:      human,
	}
	return rt.withAutoWaitTarget(ctx, step, p.Target, readyState, func(loc Locator, frame string) error {
		return rt.Driver.Click(ctx, loc, frame, opts)
	})
}

// --- hover ---

type hoverParams struct {
	Target *Target `json:"target"`
}

type hoverOp struct{}

func (*hoverOp) Name() string        { return "hover" }
func (*hoverOp) IsInteractive() bool { return true }
func (*hoverOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	var p hoverParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	return validateTarget(p.Target, vctx)
}
func (*hoverOp) Execute(ctx context.Context, rt *Runtime, step *Step, raw json.RawMessage) error {
	var p hoverParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	return rt.withAutoWaitTarget(ctx, step, p.Target, "visible", func(loc Locator, frame string) error {
		return rt.Driver.Hover(ctx, loc, frame)
	})
}

// --- type ---

type typeParams struct {
	Target       *Target           `json:"target,omitempty"`
	Value        string            `json:"value"`
	Clear        bool              `json:"clear,omitempty"`
	FromFile     bool              `json:"from_file,omitempty"`
	Mode         string            `json:"mode,omitempty"` // auto (default), human, insert
	Replacements []TextReplacement `json:"replacements,omitempty"`
}

type typeOp struct{}

func (*typeOp) Name() string        { return "type" }
func (*typeOp) IsInteractive() bool { return true }
func (*typeOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	var p typeParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if p.Target != nil && !p.Target.IsEmpty() {
		if err := validateTarget(p.Target, vctx); err != nil {
			return err
		}
	}
	if p.Value == "" {
		return fmt.Errorf("type requires non-empty value")
	}
	for i, replacement := range p.Replacements {
		if strings.TrimSpace(replacement.Find) == "" {
			return fmt.Errorf("type replacement %d requires a non-empty find value", i)
		}
	}
	switch strings.ToLower(strings.TrimSpace(p.Mode)) {
	case "", "auto", "human", "insert":
	default:
		return fmt.Errorf("type invalid mode %q", p.Mode)
	}
	return nil
}
func (*typeOp) Execute(ctx context.Context, rt *Runtime, step *Step, raw json.RawMessage) error {
	var p typeParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	val := rt.RC.InterpolateString(p.Value)
	replacements := make([]TextReplacement, 0, len(p.Replacements))
	for _, replacement := range p.Replacements {
		replacements = append(replacements, TextReplacement{
			Find:    rt.RC.InterpolateString(replacement.Find),
			Replace: rt.RC.InterpolateString(replacement.Replace),
		})
	}
	opts := TypeOptions{
		Clear:    p.Clear,
		FromFile: p.FromFile,
		Mode:     p.Mode,
		Replace:  replacements,
	}
	if p.Target == nil || p.Target.IsEmpty() {
		return rt.Driver.Type(ctx, nil, "", val, opts)
	}
	return rt.withAutoWaitTarget(ctx, step, p.Target, "visible", func(loc Locator, frame string) error {
		return rt.Driver.Type(ctx, &loc, frame, val, opts)
	})
}

// --- paste ---

type pasteParams struct {
	Target   *Target `json:"target,omitempty"`
	Text     string  `json:"text,omitempty"`
	HTML     string  `json:"html,omitempty"`
	FilePath string  `json:"file_path,omitempty"`
	FromFile bool    `json:"from_file,omitempty"`
	Clear    bool    `json:"clear,omitempty"`
}

type pasteOp struct{}

func (*pasteOp) Name() string        { return "paste" }
func (*pasteOp) IsInteractive() bool { return true }
func (*pasteOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	var p pasteParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if p.Target != nil && !p.Target.IsEmpty() {
		if err := validateTarget(p.Target, vctx); err != nil {
			return err
		}
	}
	if strings.TrimSpace(p.Text) == "" && strings.TrimSpace(p.HTML) == "" && strings.TrimSpace(p.FilePath) == "" {
		return fmt.Errorf("paste requires non-empty text, html, or file_path")
	}
	return nil
}
func (*pasteOp) Execute(ctx context.Context, rt *Runtime, step *Step, raw json.RawMessage) error {
	var p pasteParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	opts := PasteOptions{
		Text:     rt.RC.InterpolateString(p.Text),
		HTML:     rt.RC.InterpolateString(p.HTML),
		FilePath: strings.TrimSpace(rt.RC.InterpolateString(p.FilePath)),
		FromFile: p.FromFile,
		Clear:    p.Clear,
	}
	if p.Target != nil && !p.Target.IsEmpty() {
		return rt.withAutoWaitTarget(ctx, step, p.Target, "visible", func(loc Locator, frame string) error {
			return rt.Driver.Paste(ctx, &loc, frame, opts)
		})
	}
	return rt.Driver.Paste(ctx, nil, "", opts)
}

// --- press_key ---

type pressKeyParams struct {
	Key    string `json:"key"`
	Repeat int    `json:"repeat,omitempty"`
}

type pressKeyOp struct{}

func (*pressKeyOp) Name() string        { return "press_key" }
func (*pressKeyOp) IsInteractive() bool { return true }
func (*pressKeyOp) Validate(raw json.RawMessage, _ *ValidateContext) error {
	var p pressKeyParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if strings.TrimSpace(p.Key) == "" {
		return fmt.Errorf("press_key requires non-empty key")
	}
	if p.Repeat < 0 || p.Repeat > 50 {
		return fmt.Errorf("press_key repeat %d out of range [0,50]", p.Repeat)
	}
	return nil
}
func (*pressKeyOp) Execute(ctx context.Context, rt *Runtime, _ *Step, raw json.RawMessage) error {
	var p pressKeyParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	key := rt.RC.InterpolateString(p.Key)
	repeat := p.Repeat
	if repeat <= 0 {
		repeat = 1
	}
	return rt.Driver.PressKey(ctx, key, repeat)
}

// --- select ---

type selectParams struct {
	Target *Target `json:"target"`
	Value  string  `json:"value,omitempty"`
	Label  string  `json:"label,omitempty"`
	Index  *int    `json:"index,omitempty"`
}

type selectOp struct{}

func (*selectOp) Name() string        { return "select" }
func (*selectOp) IsInteractive() bool { return true }
func (*selectOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	var p selectParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if err := validateTarget(p.Target, vctx); err != nil {
		return err
	}
	if p.Value == "" && p.Label == "" && p.Index == nil {
		return fmt.Errorf("select requires value, label, or index")
	}
	return nil
}
func (*selectOp) Execute(ctx context.Context, rt *Runtime, step *Step, raw json.RawMessage) error {
	var p selectParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	opts := SelectOptions{
		Value: rt.RC.InterpolateString(p.Value),
		Label: rt.RC.InterpolateString(p.Label),
		Index: p.Index,
	}
	return rt.withAutoWaitTarget(ctx, step, p.Target, "visible", func(loc Locator, frame string) error {
		return rt.Driver.SelectOption(ctx, loc, frame, opts)
	})
}

// --- check ---

// DynamicBool accepts either a JSON boolean literal (true/false) or a template expression string (e.g. "{{inputs.allow_comments}}").
type DynamicBool struct {
	Literal *bool
	Expr    string
}

func (d *DynamicBool) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var b bool
	if err := json.Unmarshal(data, &b); err == nil {
		d.Literal = &b
		d.Expr = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		d.Literal = nil
		d.Expr = strings.TrimSpace(s)
		return nil
	}
	return fmt.Errorf("checked must be boolean or template string")
}

func (d DynamicBool) MarshalJSON() ([]byte, error) {
	if d.Literal != nil {
		return json.Marshal(*d.Literal)
	}
	if d.Expr != "" {
		return json.Marshal(d.Expr)
	}
	return []byte("null"), nil
}

func (d *DynamicBool) Resolve(rt *Runtime, defaultVal bool) (bool, error) {
	if d == nil {
		return defaultVal, nil
	}
	if d.Literal != nil {
		return *d.Literal, nil
	}
	if d.Expr == "" {
		return defaultVal, nil
	}
	rendered := strings.ToLower(strings.TrimSpace(rt.RC.InterpolateString(d.Expr)))
	switch rendered {
	case "true", "1", "yes", "on":
		return true, nil
	case "false", "0", "no", "off", "":
		return false, nil
	default:
		return false, fmt.Errorf("check.checked expression %q resolved to invalid boolean %q", d.Expr, rendered)
	}
}

type checkParams struct {
	Target  *Target      `json:"target"`
	Checked *DynamicBool `json:"checked,omitempty"` // default true; supports bool or "{{inputs.xxx}}"
}

type checkOp struct{}

func (*checkOp) Name() string        { return "check" }
func (*checkOp) IsInteractive() bool { return true }
func (*checkOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	var p checkParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	return validateTarget(p.Target, vctx)
}
func (*checkOp) Execute(ctx context.Context, rt *Runtime, step *Step, raw json.RawMessage) error {
	var p checkParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	checked, err := p.Checked.Resolve(rt, true)
	if err != nil {
		return err
	}
	return rt.withAutoWaitTarget(ctx, step, p.Target, "attached", func(loc Locator, frame string) error {
		return rt.Driver.SetChecked(ctx, loc, frame, checked)
	})
}

// --- upload_file ---

type uploadFileParams struct {
	Target *Target  `json:"target"`
	Paths  []string `json:"paths"`
}

type uploadFileOp struct{}

func (*uploadFileOp) Name() string        { return "upload_file" }
func (*uploadFileOp) IsInteractive() bool { return true }
func (*uploadFileOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	var p uploadFileParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if err := validateTarget(p.Target, vctx); err != nil {
		return err
	}
	if len(p.Paths) == 0 {
		return fmt.Errorf("upload_file requires at least one path expression in paths")
	}
	return nil
}
func (*uploadFileOp) Execute(ctx context.Context, rt *Runtime, step *Step, raw json.RawMessage) error {
	var p uploadFileParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	resolvedPaths := make([]string, 0, len(p.Paths))
	for _, rawPath := range p.Paths {
		val := rt.RC.ResolveValue(rawPath)
		switch tv := val.(type) {
		case []any:
			for _, item := range tv {
				if s := strings.TrimSpace(stringifyValue(item)); s != "" {
					resolvedPaths = append(resolvedPaths, s)
				}
			}
		case []string:
			for _, item := range tv {
				if s := strings.TrimSpace(item); s != "" {
					resolvedPaths = append(resolvedPaths, s)
				}
			}
		default:
			if s := strings.TrimSpace(stringifyValue(val)); s != "" {
				resolvedPaths = append(resolvedPaths, s)
			}
		}
	}
	if len(resolvedPaths) == 0 {
		return fmt.Errorf("upload_file resolved zero non-empty file paths")
	}
	// File inputs are frequently hidden visually (opacity: 0 / display: none); wait for "attached".
	return rt.withAutoWaitTarget(ctx, step, p.Target, "attached", func(loc Locator, frame string) error {
		return rt.Driver.UploadFile(ctx, loc, frame, resolvedPaths)
	})
}

// --- scroll ---

type scrollParams struct {
	Target *Target `json:"target,omitempty"`
	To     string  `json:"to,omitempty"` // into_view, top, bottom
	DeltaX int     `json:"delta_x,omitempty"`
	DeltaY int     `json:"delta_y,omitempty"`
}

type scrollOp struct{}

func (*scrollOp) Name() string        { return "scroll" }
func (*scrollOp) IsInteractive() bool { return true }
func (*scrollOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	var p scrollParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if p.Target != nil && !p.Target.IsEmpty() {
		if err := validateTarget(p.Target, vctx); err != nil {
			return err
		}
	}
	switch strings.ToLower(strings.TrimSpace(p.To)) {
	case "", "into_view", "top", "bottom":
	default:
		return fmt.Errorf("scroll invalid to %q", p.To)
	}
	return nil
}
func (*scrollOp) Execute(ctx context.Context, rt *Runtime, step *Step, raw json.RawMessage) error {
	var p scrollParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	opts := ScrollOptions{
		To:     p.To,
		DeltaX: p.DeltaX,
		DeltaY: p.DeltaY,
	}
	if p.Target == nil || p.Target.IsEmpty() {
		return rt.Driver.Scroll(ctx, nil, "", opts)
	}
	return rt.withAutoWaitTarget(ctx, step, p.Target, "attached", func(loc Locator, frame string) error {
		return rt.Driver.Scroll(ctx, &loc, frame, opts)
	})
}

// --- drag_drop ---

type dragDropParams struct {
	From  *Target `json:"from"`
	To    *Target `json:"to"`
	Steps int     `json:"steps,omitempty"`
}

type dragDropOp struct{}

func (*dragDropOp) Name() string        { return "drag_drop" }
func (*dragDropOp) IsInteractive() bool { return true }
func (*dragDropOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	var p dragDropParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if err := validateTarget(p.From, vctx); err != nil {
		return fmt.Errorf("from: %w", err)
	}
	if err := validateTarget(p.To, vctx); err != nil {
		return fmt.Errorf("to: %w", err)
	}
	return nil
}
func (*dragDropOp) Execute(ctx context.Context, rt *Runtime, step *Step, raw json.RawMessage) error {
	var p dragDropParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	toLocs, toFrame, err := rt.ResolveTarget(p.To)
	if err != nil {
		return err
	}
	return rt.withAutoWaitTarget(ctx, step, p.From, "visible", func(fromLoc Locator, fromFrame string) error {
		frame := fromFrame
		if frame == "" {
			frame = toFrame
		}
		var lastErr error
		for _, toLoc := range toLocs {
			if err := rt.Driver.DragDrop(ctx, fromLoc, toLoc, frame, p.Steps); err == nil {
				return nil
			} else {
				lastErr = err
			}
		}
		return lastErr
	})
}
