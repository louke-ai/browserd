package automation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type mockDriver struct {
	url             string
	title           string
	visible         map[string]bool
	attached        map[string]bool
	enabled         map[string]bool
	checked         map[string]bool
	counts          map[string]int
	texts           map[string]string
	lists           map[string][]any
	cookies         []CookieSpec
	storage         map[string]string
	tabs            int
	dialogPolicy    DialogPolicy
	failClickOn     map[string]int
	failNextClick   int
	onClick         func(loc Locator)
	onNavigate      func(u string)
	calls           []string
	screenshotValue string
}

func newMockDriver() *mockDriver {
	return &mockDriver{
		url:             "about:blank",
		title:           "Mock Page",
		visible:         make(map[string]bool),
		attached:        make(map[string]bool),
		enabled:         make(map[string]bool),
		checked:         make(map[string]bool),
		counts:          make(map[string]int),
		texts:           make(map[string]string),
		lists:           make(map[string][]any),
		storage:         make(map[string]string),
		tabs:            1,
		failClickOn:     make(map[string]int),
		screenshotValue: "ZmFrZV9wbmc=",
	}
}

func locKey(loc Locator) string {
	switch {
	case loc.CSS != "":
		return loc.CSS
	case loc.AX != nil:
		return "ax:" + loc.AX.Role + ":" + loc.AX.Name
	case loc.Text != "":
		return "text:" + loc.Text
	case loc.XPath != "":
		return "xpath:" + loc.XPath
	default:
		return "coords"
	}
}

func (m *mockDriver) Navigate(_ context.Context, u, _ string, _ int) error {
	m.url = u
	m.calls = append(m.calls, "navigate:"+u)
	if m.onNavigate != nil {
		m.onNavigate(u)
	}
	return nil
}

func (m *mockDriver) Reload(_ context.Context, _ bool, _ string, _ int) error {
	m.calls = append(m.calls, "reload")
	return nil
}

func (m *mockDriver) GoBack(_ context.Context, _ string, _ int) error {
	m.calls = append(m.calls, "go_back")
	return nil
}

func (m *mockDriver) GoForward(_ context.Context, _ string, _ int) error {
	m.calls = append(m.calls, "go_forward")
	return nil
}

func (m *mockDriver) WaitSettle(_ context.Context, _, _ time.Duration) error {
	m.calls = append(m.calls, "wait_settle")
	return nil
}

func (m *mockDriver) Click(_ context.Context, loc Locator, _ string, opts ClickOptions) error {
	key := locKey(loc)
	if m.failNextClick > 0 {
		m.failNextClick--
		return errors.New("transient click failure")
	}
	if n := m.failClickOn[key]; n > 0 {
		m.failClickOn[key] = n - 1
		return fmt.Errorf("click blocked on %s", key)
	}
	m.calls = append(m.calls, fmt.Sprintf("click:%s:%s:%d", key, opts.Button, opts.ClickCount))
	if m.onClick != nil {
		m.onClick(loc)
	}
	return nil
}

func (m *mockDriver) Hover(_ context.Context, loc Locator, _ string) error {
	m.calls = append(m.calls, "hover:"+locKey(loc))
	return nil
}

func (m *mockDriver) Type(_ context.Context, loc *Locator, _ string, text string, opts TypeOptions) error {
	k := "focused"
	if loc != nil {
		k = locKey(*loc)
	}
	m.calls = append(m.calls, fmt.Sprintf("type:%s:%s:clear=%t", k, text, opts.Clear))
	return nil
}

func (m *mockDriver) Paste(_ context.Context, loc *Locator, _ string, opts PasteOptions) error {
	k := "focused"
	if loc != nil {
		k = locKey(*loc)
	}
	m.calls = append(m.calls, fmt.Sprintf("paste:%s:%s:clear=%t", k, opts.Text, opts.Clear))
	return nil
}

func (m *mockDriver) PressKey(_ context.Context, keyCombo string, repeat int) error {
	m.calls = append(m.calls, fmt.Sprintf("press_key:%s:%d", keyCombo, repeat))
	return nil
}

func (m *mockDriver) SelectOption(_ context.Context, loc Locator, _ string, opts SelectOptions) error {
	m.calls = append(m.calls, fmt.Sprintf("select:%s:%s:%s", locKey(loc), opts.Value, opts.Label))
	return nil
}

func (m *mockDriver) SetChecked(_ context.Context, loc Locator, _ string, checked bool) error {
	k := locKey(loc)
	m.checked[k] = checked
	m.calls = append(m.calls, fmt.Sprintf("check:%s:%t", k, checked))
	return nil
}

func (m *mockDriver) UploadFile(_ context.Context, loc Locator, _ string, paths []string) error {
	m.calls = append(m.calls, fmt.Sprintf("upload:%s:%s", locKey(loc), strings.Join(paths, "|")))
	return nil
}

func (m *mockDriver) Scroll(_ context.Context, loc *Locator, _ string, opts ScrollOptions) error {
	k := "window"
	if loc != nil {
		k = locKey(*loc)
	}
	m.calls = append(m.calls, fmt.Sprintf("scroll:%s:%s:%d", k, opts.To, opts.DeltaY))
	return nil
}

func (m *mockDriver) DragDrop(_ context.Context, from, to Locator, _ string, _ int) error {
	m.calls = append(m.calls, fmt.Sprintf("drag:%s->%s", locKey(from), locKey(to)))
	return nil
}

func (m *mockDriver) CheckLocatorState(_ context.Context, loc Locator, _, state string) (bool, error) {
	k := locKey(loc)
	switch state {
	case "attached", "exists":
		return m.attached[k] || m.visible[k], nil
	case "visible":
		return m.visible[k], nil
	case "hidden":
		return !m.visible[k], nil
	case "enabled":
		return m.enabled[k] || m.visible[k], nil
	case "disabled":
		return !m.enabled[k] && m.attached[k], nil
	case "checked":
		return m.checked[k], nil
	default:
		return false, fmt.Errorf("unknown state %q", state)
	}
}

func (m *mockDriver) CountLocator(_ context.Context, loc Locator, _ string) (int, error) {
	return m.counts[locKey(loc)], nil
}

func (m *mockDriver) ExtractScalar(_ context.Context, loc *Locator, _, source, _ string) (string, error) {
	if source == "url" {
		return m.url, nil
	}
	if source == "title" {
		return m.title, nil
	}
	if loc == nil {
		return m.texts["body"], nil
	}
	val, ok := m.texts[locKey(*loc)]
	if !ok {
		return "", fmt.Errorf("text not found for %s", locKey(*loc))
	}
	return val, nil
}

func (m *mockDriver) ExtractList(_ context.Context, itemLoc Locator, _ string, _ map[string]ExtractField, _, _ string, limit int) ([]any, error) {
	items := m.lists[locKey(itemLoc)]
	if limit > 0 && len(items) > limit {
		return items[:limit], nil
	}
	return items, nil
}

func (m *mockDriver) CurrentURL(_ context.Context) (string, error) { return m.url, nil }
func (m *mockDriver) PageTitle(_ context.Context) (string, error)  { return m.title, nil }

func (m *mockDriver) NewTab(_ context.Context, u, alias string) error {
	m.tabs++
	if u != "" {
		m.url = u
	}
	m.calls = append(m.calls, "tab.new:"+alias+":"+u)
	return nil
}

func (m *mockDriver) SwitchTab(_ context.Context, sel TabSelector) error {
	m.calls = append(m.calls, "tab.switch:"+sel.Alias)
	return nil
}

func (m *mockDriver) CloseTab(_ context.Context, alias string) error {
	if m.tabs > 1 {
		m.tabs--
	}
	m.calls = append(m.calls, "tab.close:"+alias)
	return nil
}

func (m *mockDriver) WaitNewTab(_ context.Context, _ time.Duration, alias string, _ bool) error {
	m.tabs++
	m.calls = append(m.calls, "tab.wait_new:"+alias)
	return nil
}

func (m *mockDriver) TabCount() int { return m.tabs }

func (m *mockDriver) SwitchFrame(_ context.Context, selector, urlContains string, main bool) error {
	m.calls = append(m.calls, fmt.Sprintf("frame.switch:main=%t:%s:%s", main, selector, urlContains))
	return nil
}

func (m *mockDriver) SetDialogPolicy(p DialogPolicy) {
	m.dialogPolicy = p
	m.calls = append(m.calls, "dialog:"+p.Mode)
}

func (m *mockDriver) GetCookies(_ context.Context, _ []string) ([]CookieSpec, error) {
	return m.cookies, nil
}

func (m *mockDriver) SetCookie(_ context.Context, c CookieSpec) error {
	m.cookies = append(m.cookies, c)
	m.calls = append(m.calls, "cookie.set:"+c.Name)
	return nil
}

func (m *mockDriver) DeleteCookies(_ context.Context, name, _, _, _ string) error {
	var next []CookieSpec
	for _, c := range m.cookies {
		if c.Name != name {
			next = append(next, c)
		}
	}
	m.cookies = next
	m.calls = append(m.calls, "cookie.delete:"+name)
	return nil
}

func (m *mockDriver) GetStorageItem(_ context.Context, area, key string) (string, bool, error) {
	v, ok := m.storage[area+":"+key]
	return v, ok, nil
}

func (m *mockDriver) SetStorageItem(_ context.Context, area, key, value string, remove bool) error {
	if remove {
		delete(m.storage, area+":"+key)
	} else {
		m.storage[area+":"+key] = value
	}
	m.calls = append(m.calls, "storage.set:"+area+":"+key)
	return nil
}

func (m *mockDriver) Screenshot(_ context.Context, _ bool) (string, error) {
	return m.screenshotValue, nil
}

func (m *mockDriver) AXTreeSnippet(_ context.Context, _ int) (string, error) {
	return "[1] <button> \"Sign In\"", nil
}

func mustRaw(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestGlobalDomainLoginGuardTriggersHumanAssist(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	// Domain-level global login guard using URL + visible modal + HttpOnly cookie absence
	prof := &DomainProfile{
		SchemaVersion: SchemaVersion,
		Domain:        "demo.com",
		Version:       1,
		Locators: map[string]Target{
			"title_input": {
				Any: []Locator{
					{CSS: "#broken-selector"},
					{CSS: "#title-input"},
				},
			},
		},
		Guards: []Guard{
			{
				Name:    "login_check",
				Code:    "login_required",
				Message: "检测到未登录，请人工完成登录",
				When:    []string{HookAfterNavigate, HookBeforeAction, HookOnError},
				Action:  "human_assist",
				Condition: ConditionExpr{
					Any: []ConditionExpr{
						{Type: "url_contains", Value: "/signin"},
						{Type: "visible", Target: &Target{CSS: ".login-modal"}},
						{Type: "cookie_exists", Name: "auth_token", Negate: true},
					},
				},
			},
		},
	}
	if err := store.PutDomainProfile(prof); err != nil {
		t.Fatal(err)
	}

	tmpl := &Template{
		SchemaVersion: SchemaVersion,
		ID:            "demo-save-v1",
		Domain:        "demo.com",
		Action:        "save_draft",
		Version:       1,
		Inputs: map[string]InputSpec{
			"title": {Type: "string", Required: true},
		},
		Outputs: map[string]any{
			"saved_title": "{{inputs.title | trim}}",
			"final_url":   "{{vars.current_url}}",
		},
		Steps: []Step{
			{ID: "open", Op: "navigate", With: mustRaw(t, map[string]any{"url": "https://demo.com/write"})},
			{ID: "fill_title", Op: "type", With: mustRaw(t, map[string]any{"target": Target{Ref: "title_input"}, "value": "{{inputs.title}}", "clear": true})},
			{ID: "grab_url", Op: "extract", With: mustRaw(t, map[string]any{"source": "url", "as": "current_url"})},
		},
	}
	if err := store.PutTemplate(tmpl); err != nil {
		t.Fatal(err)
	}

	// ValidateDir must pass cleanly
	if report, err := ValidateDir(dir, nil); err != nil || !report.Valid {
		t.Fatalf("ValidateDir failed: err=%v report=%+v", err, report)
	}

	engine := NewEngine(store, nil)

	// 1. Without auth_token cookie -> halted immediately after navigate with human_assist + diagnostics
	drv := newMockDriver()
	drv.visible["#title-input"] = true
	res := engine.Run(context.Background(), drv, "demo.com", "save_draft", map[string]any{"title": "  Hello  "})
	if res.Status != StatusHumanAssist || !res.RequiresHumanAssist {
		t.Fatalf("expected human_assist status, got: %+v", res)
	}
	if res.Guard == nil || res.Guard.Code != "login_required" || res.Guard.Hook != HookAfterNavigate {
		t.Fatalf("unexpected guard result: %+v", res.Guard)
	}
	if res.Diagnostics == nil || res.Diagnostics.ScreenshotBase64 == "" {
		t.Fatalf("expected failure diagnostics with screenshot: %+v", res.Diagnostics)
	}
	if len(drv.calls) != 1 {
		t.Fatalf("expected execution to stop right after navigate, calls=%v", drv.calls)
	}

	// 2. With auth_token cookie -> guard passes, fallback locator #title-input succeeds, outputs interpolated
	drv2 := newMockDriver()
	drv2.cookies = []CookieSpec{{Name: "auth_token", Value: "secret", Domain: "demo.com", HTTPOnly: true}}
	drv2.visible["#title-input"] = true
	res2 := engine.Run(context.Background(), drv2, "demo.com", "save_draft", map[string]any{"title": "  Hello  "})
	if res2.Status != StatusSucceeded || !res2.Success {
		t.Fatalf("expected succeeded run, got: %+v", res2)
	}
	if res2.Outputs["saved_title"] != "Hello" || res2.Outputs["final_url"] != "https://demo.com/write" {
		t.Fatalf("unexpected outputs: %+v", res2.Outputs)
	}
	if len(res2.Trace) != 3 || res2.Trace[1].MatchedLocator != "css:#title-input" {
		t.Fatalf("expected trace to record fallback locator css:#title-input, got: %+v", res2.Trace)
	}
}

func TestGuardRecoverOnErrorAndRetryStep(t *testing.T) {
	drv := newMockDriver()
	drv.visible[".promo-close"] = true
	drv.visible["#submit"] = true
	drv.failClickOn["#submit"] = 10 // Blocked by promo modal until closed
	drv.onClick = func(loc Locator) {
		if loc.CSS == ".promo-close" {
			drv.visible[".promo-close"] = false
			drv.failClickOn["#submit"] = 0
		}
	}

	tmpl := &Template{
		SchemaVersion: SchemaVersion,
		ID:            "recover-test",
		Domain:        "demo.com",
		Action:        "submit",
		Guards: []Guard{
			{
				Name:        "dismiss_promo",
				When:        []string{HookOnError},
				Action:      "recover",
				MaxTriggers: 2,
				Condition:   ConditionExpr{Type: "visible", Target: &Target{CSS: ".promo-close"}},
				RecoverSteps: []Step{
					{ID: "close_it", Op: "click", With: mustRaw(t, map[string]any{"target": Target{CSS: ".promo-close"}})},
				},
			},
		},
		Steps: []Step{
			{ID: "submit_btn", Op: "click", With: mustRaw(t, map[string]any{"target": Target{CSS: "#submit"}})},
		},
	}

	engine := NewEngine(nil, nil)
	res := engine.RunEffective(context.Background(), drv, BuildEffectiveTemplate(tmpl, nil), nil)
	if res.Status != StatusSucceeded || !res.Success {
		t.Fatalf("expected recovery + retry to succeed, got: %+v", res)
	}
	if len(res.RecoveredGuards) != 1 || res.RecoveredGuards[0] != "dismiss_promo" {
		t.Fatalf("expected dismiss_promo in recovered_guards, got: %v", res.RecoveredGuards)
	}
}

func TestControlFlowIfSwitchWhileForEachTryCall(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	// Sub-template called via "call"
	sub := &Template{
		SchemaVersion: SchemaVersion,
		ID:            "demo-sub",
		Domain:        "demo.com",
		Action:        "process_item",
		Inputs: map[string]InputSpec{
			"label": {Type: "string", Required: true},
		},
		Outputs: map[string]any{
			"upper_label": "{{inputs.label | upper}}",
		},
		Steps: []Step{
			{ID: "type_label", Op: "type", With: mustRaw(t, map[string]any{"value": "{{inputs.label}}"})},
		},
	}
	if err := store.PutTemplate(sub); err != nil {
		t.Fatal(err)
	}

	// Main template using extract_list + if + while + for_each + call + try/catch/finally + tab/frame/cookie/storage
	main := &Template{
		SchemaVersion: SchemaVersion,
		ID:            "demo-main",
		Domain:        "demo.com",
		Action:        "complex",
		Outputs: map[string]any{
			"last_processed": "{{vars.last_upper}}",
			"caught_err":     "{{vars.err_msg}}",
			"cleaned":        "{{vars.cleaned_up}}",
			"pages_clicked":  "{{vars.page_clicks}}",
		},
		Steps: []Step{
			{ID: "list", Op: "extract_list", With: mustRaw(t, map[string]any{"item_target": Target{CSS: ".card"}, "as": "cards"})},
			{ID: "loop_cards", Op: "for_each", With: mustRaw(t, map[string]any{
				"items":    "{{vars.cards}}",
				"item_var": "card",
				"steps": []Step{
					{ID: "call_sub", Op: "call", With: mustRaw(t, map[string]any{
						"action":      "process_item",
						"inputs":      map[string]any{"label": "{{card.title}}"},
						"outputs_map": map[string]string{"upper_label": "last_upper"},
					})},
				},
			})},
			{ID: "paginate", Op: "while", With: mustRaw(t, map[string]any{
				"condition":      ConditionExpr{Type: "visible", Target: &Target{CSS: ".next"}},
				"max_iterations": 5,
				"steps": []Step{
					{ID: "next_btn", Op: "click", With: mustRaw(t, map[string]any{"target": Target{CSS: ".next"}})},
					{ID: "mark_click", Op: "set_var", With: mustRaw(t, map[string]any{"as": "page_clicks", "value": "{{loop.index}}"})},
				},
			})},
			{ID: "try_block", Op: "try", With: mustRaw(t, map[string]any{
				"error_var": "err_msg",
				"steps": []Step{
					{ID: "will_fail", Op: "assert", With: mustRaw(t, map[string]any{"condition": ConditionExpr{Type: "url_contains", Value: "never-matches"}, "message": "boom"})},
				},
				"catch": []Step{
					{ID: "log_catch", Op: "set_var", With: mustRaw(t, map[string]any{"as": "handled", "value": true})},
				},
				"finally": []Step{
					{ID: "cleanup", Op: "set_var", With: mustRaw(t, map[string]any{"as": "cleaned_up", "value": true})},
				},
			})},
			{ID: "ctx_ops", Op: "tab.new", With: mustRaw(t, map[string]any{"url": "https://demo.com/aux", "alias": "aux"})},
			{ID: "switch_frame", Op: "frame.switch", With: mustRaw(t, map[string]any{"selector": "iframe#editor"})},
			{ID: "reset_frame", Op: "frame.switch", With: mustRaw(t, map[string]any{"main": true})},
			{ID: "close_aux", Op: "tab.close", With: mustRaw(t, map[string]any{"alias": "aux"})},
		},
	}
	if err := store.PutTemplate(main); err != nil {
		t.Fatal(err)
	}

	if report, err := ValidateDir(dir, nil); err != nil || !report.Valid {
		t.Fatalf("ValidateDir failed: %v (%+v)", err, report)
	}

	drv := newMockDriver()
	drv.lists[".card"] = []any{
		map[string]any{"title": "alpha"},
		map[string]any{"title": "beta"},
	}
	clicksRemaining := 2
	drv.visible[".next"] = true
	drv.onClick = func(loc Locator) {
		if loc.CSS == ".next" {
			clicksRemaining--
			if clicksRemaining <= 0 {
				drv.visible[".next"] = false
			}
		}
	}

	engine := NewEngine(store, nil)
	res := engine.Run(context.Background(), drv, "demo.com", "complex", nil)
	if res.Status != StatusSucceeded || !res.Success {
		t.Fatalf("expected complex flow to succeed, got: %+v", res)
	}
	if res.Outputs["last_processed"] != "BETA" {
		t.Fatalf("expected last_processed=BETA, got %v", res.Outputs["last_processed"])
	}
	if !strings.Contains(stringifyValue(res.Outputs["caught_err"]), "boom") {
		t.Fatalf("expected caught_err containing boom, got %v", res.Outputs["caught_err"])
	}
	if res.Outputs["cleaned"] != true {
		t.Fatalf("expected finally block cleaned=true, got %v", res.Outputs["cleaned"])
	}
	if stringifyValue(res.Outputs["pages_clicked"]) != "1" {
		t.Fatalf("expected 2 iterations (last index 1), got %v", res.Outputs["pages_clicked"])
	}
}

func TestValidateRejectsUnknownFieldsCyclesAndMissingRefs(t *testing.T) {
	dir := t.TempDir()

	// 1. Unknown field inside step.with
	badUnknown := `{
		"schema_version": "1.0",
		"id": "bad-unknown",
		"domain": "bad.com",
		"action": "unknown",
		"steps": [{"id": "s1", "op": "click", "with": {"target": {"css": "#a"}, "typo_field": true}}]
	}`
	_ = os.WriteFile(filepath.Join(dir, "bad.com_unknown.json"), []byte(badUnknown), 0644)
	if _, err := ValidateDir(dir, nil); err == nil || !strings.Contains(err.Error(), "typo_field") {
		t.Fatalf("expected unknown field error, got: %v", err)
	}
	_ = os.Remove(filepath.Join(dir, "bad.com_unknown.json"))

	// 2. Missing locator ref
	badRef := `{
		"schema_version": "1.0",
		"id": "bad-ref",
		"domain": "bad.com",
		"action": "ref",
		"steps": [{"id": "s1", "op": "click", "with": {"target": {"ref": "nonexistent_btn"}}}]
	}`
	_ = os.WriteFile(filepath.Join(dir, "bad.com_ref.json"), []byte(badRef), 0644)
	if _, err := ValidateDir(dir, nil); err == nil || !strings.Contains(err.Error(), "nonexistent_btn") {
		t.Fatalf("expected missing locator ref error, got: %v", err)
	}
	_ = os.Remove(filepath.Join(dir, "bad.com_ref.json"))

	// 3. Circular call cycle A -> B -> A
	a := `{"schema_version":"1.0","id":"a","domain":"cyc.com","action":"a","steps":[{"id":"s1","op":"call","with":{"action":"b"}}]}`
	b := `{"schema_version":"1.0","id":"b","domain":"cyc.com","action":"b","steps":[{"id":"s1","op":"call","with":{"action":"a"}}]}`
	_ = os.WriteFile(filepath.Join(dir, "cyc.com_a.json"), []byte(a), 0644)
	_ = os.WriteFile(filepath.Join(dir, "cyc.com_b.json"), []byte(b), 0644)
	if _, err := ValidateDir(dir, nil); err == nil || !strings.Contains(err.Error(), "circular template call") {
		t.Fatalf("expected circular call error, got: %v", err)
	}
}

func TestStoreHotReloadAndHasUploadOpNested(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	filePath := filepath.Join(dir, "hot.com_flow.json")
	v1 := `{"schema_version":"1.0","id":"hot-1","domain":"hot.com","action":"flow","version":1,"steps":[{"id":"s1","op":"wait","with":{"duration_ms":10}}]}`
	if err := os.WriteFile(filePath, []byte(v1), 0644); err != nil {
		t.Fatal(err)
	}
	got1, ok := store.GetTemplate("hot.com", "flow")
	if !ok || got1.Version != 1 || store.HasUploadOp("hot.com", "flow") {
		t.Fatalf("unexpected v1 state: ok=%v tmpl=%+v", ok, got1)
	}

	future := time.Now().Add(2 * time.Second)
	v2 := `{"schema_version":"1.0","id":"hot-2","domain":"hot.com","action":"flow","version":2,"steps":[{"id":"s1","op":"if","with":{"condition":{"type":"var_truthy","var":"inputs.upload"},"then":[{"id":"u1","op":"upload_file","with":{"target":{"css":"input[type=file]"},"paths":["{{inputs.f}}"]}}]}}]}`
	if err := os.WriteFile(filePath, []byte(v2), 0644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(filePath, future, future)

	got2, ok := store.GetTemplate("hot.com", "flow")
	if !ok || got2.Version != 2 {
		t.Fatalf("expected hot-reloaded v2 template, got ok=%v tmpl=%+v", ok, got2)
	}
	if !store.HasUploadOp("hot.com", "flow") {
		t.Fatalf("expected HasUploadOp to detect nested upload_file inside if.then")
	}
}

func TestLoukeWorkspaceTemplatesDirValidation(t *testing.T) {
	dir := os.Getenv("LOUKE_TEMPLATES_DIR")
	if dir == "" {
		candidate := filepath.Join("..", "..", "..", "..", "louke", "templates", "browser")
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			dir = candidate
		}
	}
	if dir == "" {
		t.Skip("no louke templates/browser directory found")
	}
	report, err := ValidateDir(dir, nil)
	if err != nil || !report.Valid {
		t.Fatalf("ValidateDir(%q) failed: err=%v report=%+v", dir, err, report)
	}
	if report.DomainProfiles < 2 || report.Templates < 4 {
		t.Fatalf("expected at least 2 domain profiles and 4 templates, got: %+v", report)
	}
}

func TestApplyTextReplacements(t *testing.T) {
	got := ApplyTextReplacements("![cover](https://source.example/cover.webp)", []TextReplacement{
		{Find: "https://source.example/cover.webp", Replace: "https://upload.example/cover.png"},
	})
	want := "![cover](https://upload.example/cover.png)"
	if got != want {
		t.Fatalf("ApplyTextReplacements() = %q, want %q", got, want)
	}
}

func TestAgentAssistGuardHaltsWithDiagnostics(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	tmpl := &Template{
		SchemaVersion: SchemaVersion,
		ID:            "agent-assist-v1",
		Domain:        "demo.com",
		Action:        "save_draft",
		Version:       1,
		Guards: []Guard{
			{
				Name:    "validation_error",
				Code:    "form_validation_error",
				Message: "检测到页面表单校验错误，交由 Agent 研判处理",
				When:    []string{HookAfterAction},
				Action:  "agent_assist",
				Condition: ConditionExpr{
					Type:   "visible",
					Target: &Target{CSS: ".form-error-toast"},
				},
			},
		},
		Steps: []Step{
			{ID: "open", Op: "navigate", With: mustRaw(t, map[string]any{"url": "https://demo.com/edit"})},
			{ID: "submit", Op: "click", With: mustRaw(t, map[string]any{"target": Target{CSS: "#save"}})},
		},
	}
	if err := store.PutTemplate(tmpl); err != nil {
		t.Fatal(err)
	}
	if report, err := ValidateDir(dir, nil); err != nil || !report.Valid {
		t.Fatalf("ValidateDir failed: err=%v report=%+v", err, report)
	}

	drv := newMockDriver()
	drv.visible["#save"] = true
	drv.visible[".form-error-toast"] = true

	engine := NewEngine(store, nil)
	res := engine.Run(context.Background(), drv, "demo.com", "save_draft", nil)
	if res.Status != StatusAgentAssist || !res.RequiresAgentAssist || res.RequiresHumanAssist || res.Success {
		t.Fatalf("expected agent_assist result, got: %+v", res)
	}
	if res.Guard == nil || res.Guard.Code != "form_validation_error" || res.Guard.Action != "agent_assist" {
		t.Fatalf("unexpected guard result: %+v", res.Guard)
	}
	if res.Diagnostics == nil || res.Diagnostics.ScreenshotBase64 == "" {
		t.Fatalf("expected diagnostics screenshot on agent_assist, got: %+v", res.Diagnostics)
	}
}
