package session

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"browserd/internal/automation"
)

// TestAutomationEngineRealChromeScenarios exercises the full v1.0 declarative engine against
// a local test web app in real headless Chrome:
// 1. Global domain login guard (HttpOnly cookie + login redirect) -> human_assist + diagnostics
// 2. Promo modal auto-recovery guard -> dismisses popup and continues
// 3. Iframe form input, native confirm() dialog auto-accept, pagination while loop + extract_list
func TestAutomationEngineRealChromeScenarios(t *testing.T) {
	if _, err := FindBrowserExecutable(); err != nil {
		t.Skipf("skipping real Chrome automation E2E: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/signin", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html><head><title>Sign In</title></head><body><div class="login-modal">Please sign in</div></body></html>`)
	})
	mux.HandleFunc("/iframe-inner", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html><body><input id="frame-note" placeholder="note" /><span id="frame-status"></span><button id="frame-save" onclick="document.getElementById('frame-status').textContent=document.getElementById('frame-note').value">Save Frame</button></body></html>`)
	})
	mux.HandleFunc("/app", func(w http.ResponseWriter, r *http.Request) {
		ck, err := r.Cookie("session_auth")
		if err != nil || ck.Value != "ok" {
			http.Redirect(w, r, "/signin", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html>
<html><head><title>Louke Automation App</title></head>
<body>
  <div id="promo" style="position:fixed;inset:0;background:rgba(0,0,0,0.4);z-index:99;">
    <button class="promo-close" onclick="document.getElementById('promo').style.display='none'">Close Ad</button>
  </div>
  <input id="title-box" placeholder="Title" />
  <button id="confirm-btn" onclick="if (confirm('Proceed?')) { document.getElementById('confirm-out').textContent='confirmed'; }">Confirm Action</button>
  <span id="confirm-out"></span>
  <iframe id="subframe" src="/iframe-inner" width="300" height="120"></iframe>
  <ul id="items">
    <li class="item"><span class="name">Alpha</span><a class="link" href="/a">A</a></li>
    <li class="item"><span class="name">Beta</span><a class="link" href="/b">B</a></li>
  </ul>
  <button id="load-more" onclick="
    const ul=document.getElementById('items');
    const li=document.createElement('li');
    li.className='item';
    li.innerHTML='<span class=name>Gamma</span><a class=link href=/c>C</a>';
    ul.appendChild(li);
    this.style.display='none';
  ">Load More</button>
</body></html>`)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	tmpProfile := filepath.Join(t.TempDir(), "profile")
	pool := NewSessionPool(tmpProfile, true)
	defer pool.Close()

	sess, err := pool.GetOrCreateSession(ctx, "e2e-automation-task")
	if err != nil {
		if strings.Contains(err.Error(), "forbidden by its access permissions") {
			t.Skipf("skipping real Chrome automation E2E: sandbox blocks loopback: %v", err)
		}
		t.Fatalf("create Chrome session: %v", err)
	}

	tmplDir := t.TempDir()
	store, err := automation.NewStore(tmplDir)
	if err != nil {
		t.Fatal(err)
	}

	raw := func(v any) json.RawMessage {
		b, _ := json.Marshal(v)
		return b
	}

	if err := store.PutDomainProfile(&automation.DomainProfile{
		SchemaVersion: automation.SchemaVersion,
		Domain:        "local.test",
		Version:       1,
		Defaults: &automation.DefaultsConfig{
			StepTimeoutMs: 6000,
			DialogPolicy:  &automation.DialogPolicy{Mode: "accept"},
		},
		Guards: []automation.Guard{
			{
				Name:    "login_check",
				Code:    "login_required",
				Message: "Not logged in",
				When:    []string{automation.HookAfterNavigate, automation.HookBeforeAction, automation.HookOnError},
				Action:  "human_assist",
				Condition: automation.ConditionExpr{
					Any: []automation.ConditionExpr{
						{Type: "url_contains", Value: "/signin"},
						{Type: "visible", Target: &automation.Target{CSS: ".login-modal"}},
					},
				},
			},
			{
				Name:        "dismiss_promo",
				When:        []string{automation.HookAfterNavigate},
				Action:      "recover",
				MaxTriggers: 2,
				Condition:   automation.ConditionExpr{Type: "visible", Target: &automation.Target{CSS: ".promo-close"}},
				RecoverSteps: []automation.Step{
					{ID: "close_promo", Op: "click", With: raw(map[string]any{"target": automation.Target{CSS: ".promo-close"}})},
				},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	if err := store.PutTemplate(&automation.Template{
		SchemaVersion: automation.SchemaVersion,
		ID:            "local-app-e2e",
		Domain:        "local.test",
		Action:        "run_app",
		Version:       1,
		Inputs: map[string]automation.InputSpec{
			"app_url": {Type: "string", Required: true},
		},
		Outputs: map[string]any{
			"confirm_out": "{{vars.confirm_out}}",
			"frame_val":   "{{vars.frame_val}}",
			"items":       "{{vars.items}}",
		},
		Steps: []automation.Step{
			{ID: "open", Op: "navigate", With: raw(map[string]any{"url": "{{inputs.app_url}}", "wait_until": "settle"})},
			{ID: "type_title", Op: "type", With: raw(map[string]any{"target": automation.Target{CSS: "#title-box"}, "value": "Hello E2E"})},
			{ID: "trigger_confirm", Op: "click", With: raw(map[string]any{"target": automation.Target{CSS: "#confirm-btn"}})},
			{ID: "read_confirm", Op: "extract", With: raw(map[string]any{"target": automation.Target{CSS: "#confirm-out"}, "source": "text", "as": "confirm_out"})},
			{ID: "enter_frame", Op: "frame.switch", With: raw(map[string]any{"selector": "iframe#subframe"})},
			{ID: "type_frame", Op: "type", With: raw(map[string]any{"target": automation.Target{CSS: "#frame-note"}, "value": "InFrame"})},
			{ID: "save_frame", Op: "click", With: raw(map[string]any{"target": automation.Target{CSS: "#frame-save"}})},
			{ID: "read_frame", Op: "extract", With: raw(map[string]any{"target": automation.Target{CSS: "#frame-status"}, "source": "text", "as": "frame_val"})},
			{ID: "exit_frame", Op: "frame.switch", With: raw(map[string]any{"main": true})},
			{ID: "load_all", Op: "while", With: raw(map[string]any{
				"condition":      automation.ConditionExpr{Type: "visible", Target: &automation.Target{CSS: "#load-more"}},
				"max_iterations": 3,
				"steps": []automation.Step{
					{ID: "click_more", Op: "click", With: raw(map[string]any{"target": automation.Target{CSS: "#load-more"}})},
				},
			})},
			{ID: "scrape", Op: "extract_list", With: raw(map[string]any{
				"item_target": automation.Target{CSS: "#items li.item"},
				"fields": map[string]automation.ExtractField{
					"name": {Query: ".name", Source: "text"},
					"href": {Query: ".link", Source: "attr", Attr: "href"},
				},
				"as": "items",
			})},
		},
	}); err != nil {
		t.Fatal(err)
	}

	engine := automation.NewEngine(store, nil)

	// Scenario 1: Unauthenticated -> global login guard stops immediately with human_assist
	res1 := engine.Run(ctx, sess, "local.test", "run_app", map[string]any{"app_url": srv.URL + "/app"})
	if res1.Status != automation.StatusHumanAssist || !res1.RequiresHumanAssist || res1.Guard == nil || res1.Guard.Code != "login_required" {
		t.Fatalf("expected login_required human_assist, got: %+v", res1)
	}

	// Scenario 2: Set HttpOnly auth cookie -> promo modal auto-dismissed, iframe + dialog + while + extract_list all pass
	if err := sess.SetCookie(ctx, automation.CookieSpec{
		Name:     "session_auth",
		Value:    "ok",
		URL:      srv.URL,
		HTTPOnly: true,
	}); err != nil {
		t.Fatalf("set auth cookie: %v", err)
	}

	res2 := engine.Run(ctx, sess, "local.test", "run_app", map[string]any{"app_url": srv.URL + "/app"})
	if res2.Status != automation.StatusSucceeded || !res2.Success {
		t.Fatalf("expected full E2E automation to succeed, got: %+v", res2)
	}
	if res2.Outputs["confirm_out"] != "confirmed" {
		t.Fatalf("expected confirm dialog auto-accepted, got %v", res2.Outputs["confirm_out"])
	}
	if res2.Outputs["frame_val"] != "InFrame" {
		t.Fatalf("expected iframe value 'InFrame', got %v", res2.Outputs["frame_val"])
	}
	items, ok := res2.Outputs["items"].([]any)
	if !ok || len(items) != 3 {
		t.Fatalf("expected 3 extracted items after load_more loop, got %#v", res2.Outputs["items"])
	}
	if len(res2.RecoveredGuards) != 1 || res2.RecoveredGuards[0] != "dismiss_promo" {
		t.Fatalf("expected dismiss_promo guard to auto-recover, got %v", res2.RecoveredGuards)
	}
	_ = os.Stdout
}
