package stealth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// CDPEvaluator abstracts read-only JS evaluation on a CDP page target (via Runtime.evaluate without Runtime.enable).
type CDPEvaluator interface {
	EvalInContext(ctx context.Context, contextID int64, expression string) (json.RawMessage, error)
}

// ProbeReport summarizes observable browser anti-detection & fingerprint signals on the active page.
type ProbeReport struct {
	Level                     Level    `json:"stealth_level"`
	WebdriverType             string   `json:"webdriver_type"`
	WebdriverValue            any      `json:"webdriver_value"`
	UserAgent                 string   `json:"user_agent"`
	HasHeadlessUA             bool     `json:"has_headless_ua"`
	UABrands                  []string `json:"ua_brands"`
	Languages                 []string `json:"languages"`
	PluginsCount              int      `json:"plugins_count"`
	HasWindowChrome           bool     `json:"has_window_chrome"`
	OuterWidth                int      `json:"outer_width"`
	OuterHeight               int      `json:"outer_height"`
	InnerWidth                int      `json:"inner_width"`
	InnerHeight               int      `json:"inner_height"`
	HardwareConcurrency       int      `json:"hardware_concurrency"`
	DeviceMemory              float64  `json:"device_memory"`
	WebGLVendor               string   `json:"webgl_vendor"`
	WebGLRenderer             string   `json:"webgl_renderer"`
	IsSwiftShader             bool     `json:"is_swiftshader"`
	IframeWebdriverConsistent bool     `json:"iframe_webdriver_consistent"`
}

const probeExpression = `(() => {
  const ua = navigator.userAgent || '';
  const brands = (navigator.userAgentData && Array.isArray(navigator.userAgentData.brands))
    ? navigator.userAgentData.brands.map(b => b.brand + '/' + b.version)
    : [];
  let webglVendor = '';
  let webglRenderer = '';
  try {
    const c = document.createElement('canvas');
    const gl = c.getContext('webgl') || c.getContext('experimental-webgl');
    if (gl) {
      const ext = gl.getExtension('WEBGL_debug_renderer_info');
      if (ext) {
        webglVendor = String(gl.getParameter(ext.UNMASKED_VENDOR_WEBGL) || '');
        webglRenderer = String(gl.getParameter(ext.UNMASKED_RENDERER_WEBGL) || '');
      }
    }
  } catch (_) {}
  let iframeConsistent = true;
  try {
    const f = document.createElement('iframe');
    f.style.display = 'none';
    (document.body || document.documentElement).appendChild(f);
    const fw = f.contentWindow;
    iframeConsistent = !!(fw && fw.navigator && fw.navigator.webdriver === navigator.webdriver);
    f.remove();
  } catch (_) {}
  return {
    webdriver_type: typeof navigator.webdriver,
    webdriver_value: navigator.webdriver === undefined ? null : navigator.webdriver,
    user_agent: ua,
    has_headless_ua: /HeadlessChrome|HeadlessEdg/i.test(ua),
    ua_brands: brands,
    languages: Array.isArray(navigator.languages) ? Array.from(navigator.languages) : [],
    plugins_count: navigator.plugins ? navigator.plugins.length : 0,
    has_window_chrome: Boolean(window.chrome && window.chrome.runtime),
    outer_width: Number(window.outerWidth || 0),
    outer_height: Number(window.outerHeight || 0),
    inner_width: Number(window.innerWidth || 0),
    inner_height: Number(window.innerHeight || 0),
    hardware_concurrency: Number(navigator.hardwareConcurrency || 0),
    device_memory: Number(navigator.deviceMemory || 0),
    webgl_vendor: webglVendor,
    webgl_renderer: webglRenderer,
    is_swiftshader: /swiftshader|llvmpipe/i.test(webglRenderer),
    iframe_webdriver_consistent: iframeConsistent
  };
})()`

// ProbeTarget runs a read-only fingerprint diagnostic probe on the active target without enabling Runtime.
func ProbeTarget(ctx context.Context, eval CDPEvaluator, cfg Config) (*ProbeReport, error) {
	if eval == nil {
		return nil, errors.New("stealth probe: nil CDP evaluator")
	}
	raw, err := eval.EvalInContext(ctx, 0, probeExpression)
	if err != nil {
		return nil, fmt.Errorf("stealth probe evaluate: %w", err)
	}
	var report ProbeReport
	if err := json.Unmarshal(raw, &report); err != nil {
		return nil, fmt.Errorf("stealth probe decode: %w", err)
	}
	report.Level = cfg.EffectiveLevel()
	return &report, nil
}
