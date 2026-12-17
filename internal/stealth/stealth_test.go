package stealth

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"browserd/internal/cdp"
)

type mockCDPCall struct {
	Method string
	Params map[string]any
}

type mockCDP struct {
	calls     []mockCDPCall
	evalValue json.RawMessage
}

func (m *mockCDP) Call(_ context.Context, method string, params interface{}, _ interface{}) error {
	var pm map[string]any
	if params != nil {
		raw, _ := json.Marshal(params)
		_ = json.Unmarshal(raw, &pm)
	}
	m.calls = append(m.calls, mockCDPCall{Method: method, Params: pm})
	return nil
}

func (m *mockCDP) EvalInContext(_ context.Context, _ int64, _ string) (json.RawMessage, error) {
	return m.evalValue, nil
}

func TestParseLevel(t *testing.T) {
	cases := []struct {
		in      string
		want    Level
		wantErr bool
	}{
		{"", LevelLight, false},
		{"light", LevelLight, false},
		{"LIGHT", LevelLight, false},
		{"off", LevelOff, false},
		{"disabled", LevelOff, false},
		{"full", LevelFull, false},
		{"max", LevelFull, false},
		{"bogus", "", true},
	}
	for _, tc := range cases {
		got, err := ParseLevel(tc.in)
		if (err != nil) != tc.wantErr {
			t.Fatalf("ParseLevel(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
		}
		if got != tc.want {
			t.Fatalf("ParseLevel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLaunchArgsByTier(t *testing.T) {
	offArgs := LaunchArgs(Config{Level: LevelOff}, true)
	for _, a := range offArgs {
		if strings.Contains(a, "AutomationControlled") || a == "--disable-infobars" {
			t.Fatalf("LevelOff should not include stealth flag %q: %v", a, offArgs)
		}
	}

	lightArgs := LaunchArgs(Config{Level: LevelLight, Locale: "zh-CN"}, true)
	hasFlag := func(args []string, want string) bool {
		for _, a := range args {
			if a == want {
				return true
			}
		}
		return false
	}
	if !hasFlag(lightArgs, "--disable-blink-features=AutomationControlled") {
		t.Fatalf("expected AutomationControlled in light args: %v", lightArgs)
	}
	if hasFlag(lightArgs, "--disable-infobars") {
		t.Fatalf("deprecated --disable-infobars should be omitted: %v", lightArgs)
	}
	if !hasFlag(lightArgs, "--window-size=1366,768") {
		t.Fatalf("expected default headless window-size in light args: %v", lightArgs)
	}
	if !hasFlag(lightArgs, "--lang=zh-CN") {
		t.Fatalf("expected --lang=zh-CN in light args: %v", lightArgs)
	}

	fullArgs := LaunchArgs(Config{Level: LevelFull, WebRTCGuard: true}, true)
	if !hasFlag(fullArgs, "--force-webrtc-ip-handling-policy=disable_non_proxied_udp") {
		t.Fatalf("expected WebRTC guard flag in full args: %v", fullArgs)
	}
}

func TestDeriveProfileFingerprintDeterministic(t *testing.T) {
	fp1 := DeriveProfileFingerprint("ops-account-1", "zh-CN", "windows")
	fp2 := DeriveProfileFingerprint("ops-account-1", "zh-CN", "windows")
	fpOther := DeriveProfileFingerprint("ops-account-2", "zh-CN", "windows")

	if fp1.Seed != fp2.Seed || fp1.HardwareConcurrency != fp2.HardwareConcurrency || fp1.WebGLRenderer != fp2.WebGLRenderer || fp1.CanvasNoiseDelta != fp2.CanvasNoiseDelta {
		t.Fatalf("same profile should produce identical fingerprint: %+v vs %+v", fp1, fp2)
	}
	if fp1.Seed == fpOther.Seed {
		t.Fatalf("different profiles should derive distinct seeds: %d", fp1.Seed)
	}
	if len(fp1.Languages) == 0 || fp1.Languages[0] != "zh-CN" {
		t.Fatalf("unexpected languages: %v", fp1.Languages)
	}
}

func TestBuildUserAgentOverrideStripsHeadlessAndAlignsVersion(t *testing.T) {
	ver := cdp.BrowserVersion{
		Product:   "HeadlessChrome/136.0.7103.92",
		UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/136.0.7103.92 Safari/537.36",
	}
	params := BuildUserAgentOverride(ver, Config{Level: LevelLight, Locale: "en-US"}, "windows")
	ua, _ := params["userAgent"].(string)
	if strings.Contains(ua, "Headless") {
		t.Fatalf("Headless marker was not stripped from UA: %q", ua)
	}
	if !strings.Contains(ua, "Chrome/136.0.7103.92") {
		t.Fatalf("real Chrome version was not preserved: %q", ua)
	}
	meta, _ := params["userAgentMetadata"].(map[string]any)
	if meta["fullVersion"] != "136.0.7103.92" || meta["platform"] != "Windows" {
		t.Fatalf("unexpected userAgentMetadata: %+v", meta)
	}
}

func TestApplyToTargetZeroRuntimeEnable(t *testing.T) {
	ver := cdp.BrowserVersion{
		Product:   "HeadlessChrome/135.0.0.0",
		UserAgent: "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/135.0.0.0 Safari/537.36",
	}

	// LevelOff must issue zero CDP calls.
	offMock := &mockCDP{}
	if err := ApplyToTarget(context.Background(), offMock, ver, Config{Level: LevelOff}, "default"); err != nil {
		t.Fatalf("ApplyToTarget(off) failed: %v", err)
	}
	if len(offMock.calls) != 0 {
		t.Fatalf("expected 0 CDP calls for LevelOff, got %d", len(offMock.calls))
	}

	// LevelFull must issue Emulation + Page.addScriptToEvaluateOnNewDocument and NEVER Runtime.enable.
	fullMock := &mockCDP{}
	cfg := Config{Level: LevelFull, Locale: "zh-CN", Timezone: "Asia/Shanghai"}
	if err := ApplyToTarget(context.Background(), fullMock, ver, cfg, "profile-a"); err != nil {
		t.Fatalf("ApplyToTarget(full) failed: %v", err)
	}

	seen := map[string]bool{}
	for _, c := range fullMock.calls {
		if c.Method == "Runtime.enable" {
			t.Fatalf("SECURITY VIOLATION: stealth invoked Runtime.enable")
		}
		seen[c.Method] = true
		if c.Method == "Page.addScriptToEvaluateOnNewDocument" {
			src, _ := c.Params["source"].(string)
			if !strings.Contains(src, "navigator.webdriver") || !strings.Contains(src, "WebGLRenderingContext") {
				t.Fatalf("expected full stealth patches in injected script")
			}
		}
	}
	for _, req := range []string{"Emulation.setUserAgentOverride", "Emulation.setTimezoneOverride", "Emulation.setLocaleOverride", "Page.addScriptToEvaluateOnNewDocument"} {
		if !seen[req] {
			t.Fatalf("expected CDP call %q, saw %v", req, seen)
		}
	}
}

func TestProbeTargetDecodesReport(t *testing.T) {
	m := &mockCDP{
		evalValue: json.RawMessage(`{
			"webdriver_type":"undefined",
			"webdriver_value":null,
			"user_agent":"Mozilla/5.0 Chrome/136.0.0.0",
			"has_headless_ua":false,
			"ua_brands":["Chromium/136","Google Chrome/136"],
			"languages":["zh-CN","zh"],
			"plugins_count":5,
			"has_window_chrome":true,
			"outer_width":1366,
			"outer_height":853,
			"inner_width":1366,
			"inner_height":768,
			"hardware_concurrency":8,
			"device_memory":8,
			"webgl_vendor":"Google Inc. (Intel)",
			"webgl_renderer":"ANGLE (Intel)",
			"is_swiftshader":false,
			"iframe_webdriver_consistent":true
		}`),
	}
	rep, err := ProbeTarget(context.Background(), m, Config{Level: LevelFull})
	if err != nil {
		t.Fatalf("ProbeTarget failed: %v", err)
	}
	if rep.Level != LevelFull || rep.HasHeadlessUA || rep.PluginsCount != 5 || !rep.IframeWebdriverConsistent {
		t.Fatalf("unexpected probe report: %+v", rep)
	}
}
