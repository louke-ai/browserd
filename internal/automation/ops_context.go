package automation

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

func registerContextOps(r *Registry) {
	r.Register(&tabNewOp{})
	r.Register(&tabSwitchOp{})
	r.Register(&tabCloseOp{})
	r.Register(&tabWaitNewOp{})
	r.Register(&frameSwitchOp{})
	r.Register(&dialogSetPolicyOp{})
	r.Register(&cookieSetOp{})
	r.Register(&cookieDeleteOp{})
	r.Register(&storageSetOp{})
}

// --- tab.new ---

type tabNewParams struct {
	URL   string `json:"url,omitempty"`
	Alias string `json:"alias,omitempty"`
}

type tabNewOp struct{}

func (*tabNewOp) Name() string        { return "tab.new" }
func (*tabNewOp) IsInteractive() bool { return false }
func (*tabNewOp) Validate(raw json.RawMessage, _ *ValidateContext) error {
	var p tabNewParams
	return decodeStrict(raw, &p)
}
func (*tabNewOp) Execute(ctx context.Context, rt *Runtime, _ *Step, raw json.RawMessage) error {
	var p tabNewParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	return rt.Driver.NewTab(ctx, rt.RC.InterpolateString(p.URL), rt.RC.InterpolateString(p.Alias))
}

// --- tab.switch ---

type tabSwitchParams struct {
	Alias         string `json:"alias,omitempty"`
	Index         *int   `json:"index,omitempty"`
	URLContains   string `json:"url_contains,omitempty"`
	TitleContains string `json:"title_contains,omitempty"`
	Latest        bool   `json:"latest,omitempty"`
	Main          bool   `json:"main,omitempty"`
}

type tabSwitchOp struct{}

func (*tabSwitchOp) Name() string        { return "tab.switch" }
func (*tabSwitchOp) IsInteractive() bool { return false }
func (*tabSwitchOp) Validate(raw json.RawMessage, _ *ValidateContext) error {
	var p tabSwitchParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if p.Alias == "" && p.Index == nil && p.URLContains == "" && p.TitleContains == "" && !p.Latest && !p.Main {
		return fmt.Errorf("tab.switch requires alias, index, url_contains, title_contains, latest, or main")
	}
	return nil
}
func (*tabSwitchOp) Execute(ctx context.Context, rt *Runtime, _ *Step, raw json.RawMessage) error {
	var p tabSwitchParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	return rt.Driver.SwitchTab(ctx, TabSelector{
		Alias:         rt.RC.InterpolateString(p.Alias),
		Index:         p.Index,
		URLContains:   rt.RC.InterpolateString(p.URLContains),
		TitleContains: rt.RC.InterpolateString(p.TitleContains),
		Latest:        p.Latest,
		Main:          p.Main,
	})
}

// --- tab.close ---

type tabCloseParams struct {
	Alias string `json:"alias,omitempty"`
}

type tabCloseOp struct{}

func (*tabCloseOp) Name() string        { return "tab.close" }
func (*tabCloseOp) IsInteractive() bool { return false }
func (*tabCloseOp) Validate(raw json.RawMessage, _ *ValidateContext) error {
	var p tabCloseParams
	return decodeStrict(raw, &p)
}
func (*tabCloseOp) Execute(ctx context.Context, rt *Runtime, _ *Step, raw json.RawMessage) error {
	var p tabCloseParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	return rt.Driver.CloseTab(ctx, rt.RC.InterpolateString(p.Alias))
}

// --- tab.wait_new ---

type tabWaitNewParams struct {
	TimeoutMs int    `json:"timeout_ms,omitempty"`
	Alias     string `json:"alias,omitempty"`
	Switch    *bool  `json:"switch,omitempty"` // default true
}

type tabWaitNewOp struct{}

func (*tabWaitNewOp) Name() string        { return "tab.wait_new" }
func (*tabWaitNewOp) IsInteractive() bool { return false }
func (*tabWaitNewOp) Validate(raw json.RawMessage, _ *ValidateContext) error {
	var p tabWaitNewParams
	return decodeStrict(raw, &p)
}
func (*tabWaitNewOp) Execute(ctx context.Context, rt *Runtime, step *Step, raw json.RawMessage) error {
	var p tabWaitNewParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	timeout := rt.effectiveTimeout(step)
	if p.TimeoutMs > 0 {
		timeout = time.Duration(p.TimeoutMs) * time.Millisecond
	}
	autoSwitch := true
	if p.Switch != nil {
		autoSwitch = *p.Switch
	}
	return rt.Driver.WaitNewTab(ctx, timeout, rt.RC.InterpolateString(p.Alias), autoSwitch)
}

// --- frame.switch ---

type frameSwitchParams struct {
	Selector    string `json:"selector,omitempty"`
	URLContains string `json:"url_contains,omitempty"`
	Main        bool   `json:"main,omitempty"`
}

type frameSwitchOp struct{}

func (*frameSwitchOp) Name() string        { return "frame.switch" }
func (*frameSwitchOp) IsInteractive() bool { return false }
func (*frameSwitchOp) Validate(raw json.RawMessage, _ *ValidateContext) error {
	var p frameSwitchParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if !p.Main && strings.TrimSpace(p.Selector) == "" && strings.TrimSpace(p.URLContains) == "" {
		return fmt.Errorf("frame.switch requires main=true, selector, or url_contains")
	}
	return nil
}
func (*frameSwitchOp) Execute(ctx context.Context, rt *Runtime, _ *Step, raw json.RawMessage) error {
	var p frameSwitchParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	return rt.Driver.SwitchFrame(ctx, rt.RC.InterpolateString(p.Selector), rt.RC.InterpolateString(p.URLContains), p.Main)
}

// --- dialog.set_policy ---

type dialogSetPolicyOp struct{}

func (*dialogSetPolicyOp) Name() string        { return "dialog.set_policy" }
func (*dialogSetPolicyOp) IsInteractive() bool { return false }
func (*dialogSetPolicyOp) Validate(raw json.RawMessage, _ *ValidateContext) error {
	var p DialogPolicy
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	m := strings.ToLower(strings.TrimSpace(p.Mode))
	if m != "accept" && m != "dismiss" {
		return fmt.Errorf("dialog.set_policy mode must be 'accept' or 'dismiss' (got %q)", p.Mode)
	}
	return nil
}
func (*dialogSetPolicyOp) Execute(_ context.Context, rt *Runtime, _ *Step, raw json.RawMessage) error {
	var p DialogPolicy
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	p.PromptText = rt.RC.InterpolateString(p.PromptText)
	rt.Driver.SetDialogPolicy(p)
	return nil
}

// --- cookie.set ---

type cookieSetParams struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	URL      string  `json:"url,omitempty"`
	Domain   string  `json:"domain,omitempty"`
	Path     string  `json:"path,omitempty"`
	Secure   bool    `json:"secure,omitempty"`
	HTTPOnly bool    `json:"http_only,omitempty"`
	SameSite string  `json:"same_site,omitempty"`
	Expires  float64 `json:"expires,omitempty"`
}

type cookieSetOp struct{}

func (*cookieSetOp) Name() string        { return "cookie.set" }
func (*cookieSetOp) IsInteractive() bool { return false }
func (*cookieSetOp) Validate(raw json.RawMessage, _ *ValidateContext) error {
	var p cookieSetParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if strings.TrimSpace(p.Name) == "" {
		return fmt.Errorf("cookie.set requires name")
	}
	return nil
}
func (*cookieSetOp) Execute(ctx context.Context, rt *Runtime, _ *Step, raw json.RawMessage) error {
	var p cookieSetParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	return rt.Driver.SetCookie(ctx, CookieSpec{
		Name:     rt.RC.InterpolateString(p.Name),
		Value:    rt.RC.InterpolateString(p.Value),
		URL:      rt.RC.InterpolateString(p.URL),
		Domain:   rt.RC.InterpolateString(p.Domain),
		Path:     rt.RC.InterpolateString(p.Path),
		Secure:   p.Secure,
		HTTPOnly: p.HTTPOnly,
		SameSite: p.SameSite,
		Expires:  p.Expires,
	})
}

// --- cookie.delete ---

type cookieDeleteParams struct {
	Name   string `json:"name"`
	URL    string `json:"url,omitempty"`
	Domain string `json:"domain,omitempty"`
	Path   string `json:"path,omitempty"`
}

type cookieDeleteOp struct{}

func (*cookieDeleteOp) Name() string        { return "cookie.delete" }
func (*cookieDeleteOp) IsInteractive() bool { return false }
func (*cookieDeleteOp) Validate(raw json.RawMessage, _ *ValidateContext) error {
	var p cookieDeleteParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if strings.TrimSpace(p.Name) == "" {
		return fmt.Errorf("cookie.delete requires name")
	}
	return nil
}
func (*cookieDeleteOp) Execute(ctx context.Context, rt *Runtime, _ *Step, raw json.RawMessage) error {
	var p cookieDeleteParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	return rt.Driver.DeleteCookies(
		ctx,
		rt.RC.InterpolateString(p.Name),
		rt.RC.InterpolateString(p.URL),
		rt.RC.InterpolateString(p.Domain),
		rt.RC.InterpolateString(p.Path),
	)
}

// --- storage.set ---

type storageSetParams struct {
	Storage string `json:"storage,omitempty"` // local (default) or session
	Key     string `json:"key"`
	Value   string `json:"value,omitempty"`
	Remove  bool   `json:"remove,omitempty"`
}

type storageSetOp struct{}

func (*storageSetOp) Name() string        { return "storage.set" }
func (*storageSetOp) IsInteractive() bool { return false }
func (*storageSetOp) Validate(raw json.RawMessage, _ *ValidateContext) error {
	var p storageSetParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if strings.TrimSpace(p.Key) == "" {
		return fmt.Errorf("storage.set requires key")
	}
	switch strings.ToLower(strings.TrimSpace(p.Storage)) {
	case "", "local", "session":
	default:
		return fmt.Errorf("storage.set invalid storage %q (expected 'local' or 'session')", p.Storage)
	}
	return nil
}
func (*storageSetOp) Execute(ctx context.Context, rt *Runtime, _ *Step, raw json.RawMessage) error {
	var p storageSetParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	area := p.Storage
	if area == "" {
		area = "local"
	}
	return rt.Driver.SetStorageItem(ctx, area, rt.RC.InterpolateString(p.Key), rt.RC.InterpolateString(p.Value), p.Remove)
}
