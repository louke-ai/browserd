package automation

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func registerDataOps(r *Registry) {
	r.Register(&waitOp{})
	r.Register(&assertOp{})
	r.Register(&extractOp{})
	r.Register(&extractListOp{})
	r.Register(&setVarOp{})
	r.Register(&screenshotOp{})
}

// --- wait ---

type waitParams struct {
	DurationMs int            `json:"duration_ms,omitempty"`
	Condition  *ConditionExpr `json:"condition,omitempty"`
	SettleMs   int            `json:"settle_ms,omitempty"`
	PollMs     int            `json:"poll_ms,omitempty"`
}

type waitOp struct{}

func (*waitOp) Name() string        { return "wait" }
func (*waitOp) IsInteractive() bool { return false }
func (*waitOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	var p waitParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if p.Condition != nil && !p.Condition.IsEmpty() {
		return validateCondition(p.Condition, vctx)
	}
	if p.DurationMs < 0 || p.SettleMs < 0 {
		return fmt.Errorf("wait duration_ms and settle_ms must be >= 0")
	}
	return nil
}
func (*waitOp) Execute(ctx context.Context, rt *Runtime, step *Step, raw json.RawMessage) error {
	var p waitParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	timeout := rt.effectiveTimeout(step)

	if p.Condition != nil && !p.Condition.IsEmpty() {
		pollMs := p.PollMs
		if pollMs <= 0 {
			pollMs = DefaultWaitPollMs
		}
		deadline := time.Now().Add(timeout)
		for {
			ok, err := EvaluateCondition(ctx, rt, p.Condition)
			if err != nil {
				return err
			}
			if ok {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("wait condition timed out after %v", timeout)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(pollMs) * time.Millisecond):
			}
		}
	}

	if p.SettleMs > 0 {
		return rt.Driver.WaitSettle(ctx, time.Duration(p.SettleMs)*time.Millisecond, timeout)
	}

	ms := p.DurationMs
	if ms <= 0 {
		ms = 500
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Duration(ms) * time.Millisecond):
		return nil
	}
}

// --- assert ---

type assertParams struct {
	Condition ConditionExpr `json:"condition"`
	Message   string        `json:"message,omitempty"`
}

type assertOp struct{}

func (*assertOp) Name() string        { return "assert" }
func (*assertOp) IsInteractive() bool { return false }
func (*assertOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	var p assertParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	return validateCondition(&p.Condition, vctx)
}
func (*assertOp) Execute(ctx context.Context, rt *Runtime, _ *Step, raw json.RawMessage) error {
	var p assertParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	ok, err := EvaluateCondition(ctx, rt, &p.Condition)
	if err != nil {
		return err
	}
	if !ok {
		msg := rt.RC.InterpolateString(p.Message)
		if msg == "" {
			msg = "assertion condition evaluated to false"
		}
		return fmt.Errorf("assert failed: %s", msg)
	}
	return nil
}

// --- extract ---

type extractParams struct {
	Target *Target `json:"target,omitempty"`
	Source string  `json:"source,omitempty"` // text (default), html, value, url, title, attr, count, exists
	Attr   string  `json:"attr,omitempty"`
	Regex  string  `json:"regex,omitempty"` // Optional regex; first capture group if present else full match
	As     string  `json:"as"`
}

type extractOp struct{}

func (*extractOp) Name() string        { return "extract" }
func (*extractOp) IsInteractive() bool { return false }
func (*extractOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	var p extractParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if strings.TrimSpace(p.As) == "" {
		return fmt.Errorf("extract requires non-empty 'as' variable name")
	}
	if p.Target != nil && !p.Target.IsEmpty() {
		if err := validateTarget(p.Target, vctx); err != nil {
			return err
		}
	}
	if p.Regex != "" && !strings.Contains(p.Regex, "{{") {
		if _, err := regexp.Compile(p.Regex); err != nil {
			return fmt.Errorf("extract invalid regex %q: %w", p.Regex, err)
		}
	}
	return nil
}
func (*extractOp) Execute(ctx context.Context, rt *Runtime, step *Step, raw json.RawMessage) error {
	var p extractParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	src := strings.ToLower(strings.TrimSpace(p.Source))
	if src == "" {
		src = "text"
	}
	varName := rt.RC.InterpolateString(p.As)

	switch src {
	case "url":
		u, err := rt.Driver.CurrentURL(ctx)
		if err != nil {
			return err
		}
		rt.RC.SetVar(varName, applyRegexIfNeeded(u, rt.RC.InterpolateString(p.Regex)))
		return nil
	case "title":
		t, err := rt.Driver.PageTitle(ctx)
		if err != nil {
			return err
		}
		rt.RC.SetVar(varName, applyRegexIfNeeded(t, rt.RC.InterpolateString(p.Regex)))
		return nil
	case "count":
		locs, frame, err := rt.ResolveTarget(p.Target)
		if err != nil {
			return err
		}
		maxCount := 0
		for _, loc := range locs {
			cnt, cErr := rt.Driver.CountLocator(ctx, loc, frame)
			if cErr == nil && cnt > maxCount {
				maxCount = cnt
			}
		}
		rt.RC.SetVar(varName, maxCount)
		return nil
	case "exists":
		locs, frame, err := rt.ResolveTarget(p.Target)
		if err != nil {
			return err
		}
		found := false
		for _, loc := range locs {
			ok, cErr := rt.Driver.CheckLocatorState(ctx, loc, frame, "attached")
			if cErr == nil && ok {
				found = true
				break
			}
		}
		rt.RC.SetVar(varName, found)
		return nil
	}

	if p.Target == nil || p.Target.IsEmpty() {
		val, err := rt.Driver.ExtractScalar(ctx, nil, "", src, p.Attr)
		if err != nil {
			return err
		}
		rt.RC.SetVar(varName, applyRegexIfNeeded(val, rt.RC.InterpolateString(p.Regex)))
		return nil
	}

	var extracted string
	err := rt.withAutoWaitTarget(ctx, step, p.Target, "attached", func(loc Locator, frame string) error {
		val, e := rt.Driver.ExtractScalar(ctx, &loc, frame, src, rt.RC.InterpolateString(p.Attr))
		if e != nil {
			return e
		}
		extracted = val
		return nil
	})
	if err != nil {
		return err
	}
	rt.RC.SetVar(varName, applyRegexIfNeeded(extracted, rt.RC.InterpolateString(p.Regex)))
	return nil
}

func applyRegexIfNeeded(input, pattern string) string {
	if strings.TrimSpace(pattern) == "" {
		return input
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return input
	}
	sub := re.FindStringSubmatch(input)
	if len(sub) >= 2 {
		return sub[1]
	}
	if len(sub) == 1 {
		return sub[0]
	}
	return ""
}

// --- extract_list ---

type extractListParams struct {
	ItemTarget *Target                 `json:"item_target"`
	Fields     map[string]ExtractField `json:"fields,omitempty"` // If empty, extracts scalar list via Source/Attr
	Source     string                  `json:"source,omitempty"`
	Attr       string                  `json:"attr,omitempty"`
	Limit      int                     `json:"limit,omitempty"`
	As         string                  `json:"as"`
}

type extractListOp struct{}

func (*extractListOp) Name() string        { return "extract_list" }
func (*extractListOp) IsInteractive() bool { return false }
func (*extractListOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	var p extractListParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if err := validateTarget(p.ItemTarget, vctx); err != nil {
		return fmt.Errorf("item_target: %w", err)
	}
	if strings.TrimSpace(p.As) == "" {
		return fmt.Errorf("extract_list requires non-empty 'as' variable name")
	}
	return nil
}
func (*extractListOp) Execute(ctx context.Context, rt *Runtime, _ *Step, raw json.RawMessage) error {
	var p extractListParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	locs, frame, err := rt.ResolveTarget(p.ItemTarget)
	if err != nil {
		return err
	}
	fields := make(map[string]ExtractField, len(p.Fields))
	for k, f := range p.Fields {
		fields[k] = ExtractField{
			Strategy: f.Strategy,
			Query:    rt.RC.InterpolateString(f.Query),
			Source:   f.Source,
			Attr:     rt.RC.InterpolateString(f.Attr),
		}
	}
	var items []any
	var lastErr error
	for _, loc := range locs {
		list, e := rt.Driver.ExtractList(ctx, loc, frame, fields, p.Source, p.Attr, p.Limit)
		if e != nil {
			lastErr = e
			continue
		}
		items = list
		if len(items) > 0 {
			rt.lastMatchedLoc = describeLocator(loc)
			break
		}
	}
	if items == nil && lastErr != nil {
		return lastErr
	}
	if items == nil {
		items = []any{}
	}
	rt.RC.SetVar(rt.RC.InterpolateString(p.As), items)
	return nil
}

// --- set_var ---

type setVarParams struct {
	As        string `json:"as"`
	Value     any    `json:"value"`
	Transform string `json:"transform,omitempty"` // trim, lower, upper, json_parse, len
}

type setVarOp struct{}

func (*setVarOp) Name() string        { return "set_var" }
func (*setVarOp) IsInteractive() bool { return false }
func (*setVarOp) Validate(raw json.RawMessage, _ *ValidateContext) error {
	var p setVarParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if strings.TrimSpace(p.As) == "" {
		return fmt.Errorf("set_var requires non-empty 'as'")
	}
	switch strings.ToLower(strings.TrimSpace(p.Transform)) {
	case "", "trim", "lower", "upper", "json_parse", "len":
	default:
		return fmt.Errorf("set_var unsupported transform %q", p.Transform)
	}
	return nil
}
func (*setVarOp) Execute(_ context.Context, rt *Runtime, _ *Step, raw json.RawMessage) error {
	var p setVarParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	val := rt.RC.InterpolateAny(p.Value)
	switch strings.ToLower(strings.TrimSpace(p.Transform)) {
	case "trim":
		val = strings.TrimSpace(stringifyValue(val))
	case "lower":
		val = strings.ToLower(stringifyValue(val))
	case "upper":
		val = strings.ToUpper(stringifyValue(val))
	case "len":
		val, _ = applyFilter(val, true, "len")
	case "json_parse":
		var parsed any
		if err := json.Unmarshal([]byte(stringifyValue(val)), &parsed); err != nil {
			return fmt.Errorf("set_var json_parse: %w", err)
		}
		val = parsed
	}
	rt.RC.SetVar(rt.RC.InterpolateString(p.As), val)
	return nil
}

// --- screenshot ---

type screenshotParams struct {
	FullPage bool   `json:"full_page,omitempty"`
	As       string `json:"as,omitempty"`
	SavePath string `json:"save_path,omitempty"`
}

type screenshotOp struct{}

func (*screenshotOp) Name() string        { return "screenshot" }
func (*screenshotOp) IsInteractive() bool { return false }
func (*screenshotOp) Validate(raw json.RawMessage, _ *ValidateContext) error {
	var p screenshotParams
	return decodeStrict(raw, &p)
}
func (*screenshotOp) Execute(ctx context.Context, rt *Runtime, _ *Step, raw json.RawMessage) error {
	var p screenshotParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	b64, err := rt.Driver.Screenshot(ctx, p.FullPage)
	if err != nil {
		return err
	}
	if p.As != "" {
		rt.RC.SetVar(rt.RC.InterpolateString(p.As), b64)
	}
	if p.SavePath != "" {
		savePath := filepath.Clean(rt.RC.InterpolateString(p.SavePath))
		if !filepath.IsAbs(savePath) {
			return fmt.Errorf("screenshot save_path requires an absolute path")
		}
		rawBytes, decErr := base64.StdEncoding.DecodeString(b64)
		if decErr != nil {
			return fmt.Errorf("decode screenshot base64: %w", decErr)
		}
		if err := os.MkdirAll(filepath.Dir(savePath), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(savePath, rawBytes, 0644); err != nil {
			return err
		}
	}
	return nil
}
