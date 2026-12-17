package stealth

import (
	"encoding/json"
	"fmt"
	"strings"
)

type scriptParams struct {
	Level               string   `json:"level"`
	Languages           []string `json:"languages"`
	HardwareConcurrency int      `json:"hardwareConcurrency"`
	DeviceMemory        int      `json:"deviceMemory"`
	WebGLVendor         string   `json:"webglVendor"`
	WebGLRenderer       string   `json:"webglRenderer"`
	CanvasSeed          uint32   `json:"canvasSeed"`
	CanvasNoiseDelta    int      `json:"canvasNoiseDelta"`
	AudioNoiseEpsilon   float64  `json:"audioNoiseEpsilon"`
}

// BuildInitScript constructs the self-contained JavaScript injected via Page.addScriptToEvaluateOnNewDocument.
// Returns an empty string for LevelOff.
func BuildInitScript(cfg Config, fp ProfileFingerprint) string {
	level := cfg.EffectiveLevel()
	if level == LevelOff {
		return ""
	}
	params := scriptParams{
		Level:               string(level),
		Languages:           fp.Languages,
		HardwareConcurrency: fp.HardwareConcurrency,
		DeviceMemory:        fp.DeviceMemory,
		WebGLVendor:         fp.WebGLVendor,
		WebGLRenderer:       fp.WebGLRenderer,
		CanvasSeed:          fp.Seed,
		CanvasNoiseDelta:    fp.CanvasNoiseDelta,
		AudioNoiseEpsilon:   fp.AudioNoiseEpsilon,
	}
	rawParams, _ := json.Marshal(params)

	var b strings.Builder
	fmt.Fprintf(&b, "(function(cfg) {\n'use strict';\n")
	b.WriteString(`
  const MARK = Symbol.for('__lok_st_applied__');
  const nativeToStringMap = new WeakMap();
  const origFnToString = Function.prototype.toString;

  function registerNative(fn, name) {
    if (typeof fn === 'function') {
      nativeToStringMap.set(fn, 'function ' + (name || fn.name || '') + '() { [native code] }');
    }
    return fn;
  }

  function applyToWindow(win) {
    if (!win) return;
    try {
      if (win[MARK]) return;
      Object.defineProperty(win, MARK, { value: true, configurable: false, enumerable: false, writable: false });
    } catch (_) {
      return;
    }

    // 0. Preserve native Function.prototype.toString appearance for patched getters/methods.
    try {
      const winOrigToString = win.Function.prototype.toString;
      const wrappedToString = function toString() {
        if (nativeToStringMap.has(this)) {
          return nativeToStringMap.get(this);
        }
        return winOrigToString.call(this);
      };
      registerNative(wrappedToString, 'toString');
      Object.defineProperty(win.Function.prototype, 'toString', {
        value: wrappedToString,
        writable: true,
        configurable: true,
        enumerable: false
      });
    } catch (_) {}

    // 1. navigator.webdriver -> undefined on Navigator.prototype (matches uncontrolled Chrome).
    try {
      const navProto = win.Navigator && win.Navigator.prototype;
      if (navProto) {
        const webdriverGetter = registerNative(function webdriver() { return undefined; }, 'get webdriver');
        Object.defineProperty(navProto, 'webdriver', {
          get: webdriverGetter,
          configurable: true,
          enumerable: true
        });
      }
      if (win.navigator && Object.prototype.hasOwnProperty.call(win.navigator, 'webdriver')) {
        delete win.navigator.webdriver;
      }
    } catch (_) {}

    // 2. window.chrome structure (commonly absent in headless Chrome).
    try {
      if (!win.chrome) {
        Object.defineProperty(win, 'chrome', {
          value: {},
          writable: true,
          configurable: true,
          enumerable: true
        });
      }
      if (!win.chrome.app) {
        win.chrome.app = {
          isInstalled: false,
          InstallState: { DISABLED: 'disabled', INSTALLED: 'installed', NOT_INSTALLED: 'not_installed' },
          RunningState: { CANNOT_RUN: 'cannot_run', READY_TO_RUN: 'ready_to_run', RUNNING: 'running' },
          getDetails: registerNative(function getDetails() { return null; }, 'getDetails'),
          getIsInstalled: registerNative(function getIsInstalled() { return false; }, 'getIsInstalled'),
          runningState: registerNative(function runningState() { return 'cannot_run'; }, 'runningState')
        };
      }
      if (!win.chrome.csi) {
        win.chrome.csi = registerNative(function csi() {
          return {
            startE: Date.now(),
            onloadT: Date.now(),
            pageT: performance && performance.now ? performance.now() : 0,
            tran: 15
          };
        }, 'csi');
      }
      if (!win.chrome.loadTimes) {
        win.chrome.loadTimes = registerNative(function loadTimes() {
          const now = Date.now() / 1000;
          return {
            commitLoadTime: now,
            connectionInfo: 'h2',
            finishDocumentLoadTime: now,
            finishLoadTime: now,
            firstPaintAfterLoadTime: 0,
            firstPaintTime: now,
            navigationType: 'Other',
            npnNegotiatedProtocol: 'h2',
            requestTime: now,
            startLoadTime: now,
            wasAlternateProtocolAvailable: false,
            wasFetchedViaSpdy: true,
            wasNpnNegotiated: true
          };
        }, 'loadTimes');
      }
      if (!win.chrome.runtime) {
        win.chrome.runtime = {
          OnInstalledReason: { CHROME_UPDATE: 'chrome_update', INSTALL: 'install', SHARED_MODULE_UPDATE: 'shared_module_update', UPDATE: 'update' },
          OnRestartRequiredReason: { APP_UPDATE: 'app_update', OS_UPDATE: 'os_update', PERIODIC: 'periodic' },
          PlatformArch: { ARM: 'arm', ARM64: 'arm64', MIPS: 'mips', MIPS64: 'mips64', X86_32: 'x86-32', X86_64: 'x86-64' },
          PlatformNaclArch: { ARM: 'arm', MIPS: 'mips', MIPS64: 'mips64', X86_32: 'x86-32', X86_64: 'x86-64' },
          PlatformOs: { ANDROID: 'android', CROS: 'cros', FUCHSIA: 'fuchsia', LINUX: 'linux', MAC: 'mac', OPENBSD: 'openbsd', WIN: 'win' },
          RequestUpdateCheckStatus: { NO_UPDATE: 'no_update', THROTTLED: 'throttled', UPDATE_AVAILABLE: 'update_available' }
        };
      }
    } catch (_) {}

    // 3. navigator.permissions.query consistency for notifications.
    try {
      if (win.navigator && win.navigator.permissions && typeof win.navigator.permissions.query === 'function') {
        const origQuery = win.navigator.permissions.query.bind(win.navigator.permissions);
        const patchedQuery = registerNative(function query(parameters) {
          if (parameters && parameters.name === 'notifications' && typeof win.Notification !== 'undefined') {
            const state = win.Notification.permission === 'default' ? 'prompt' : win.Notification.permission;
            return Promise.resolve({ state: state, onchange: null });
          }
          return origQuery(parameters);
        }, 'query');
        Object.defineProperty(win.navigator.permissions, 'query', {
          value: patchedQuery,
          writable: true,
          configurable: true
        });
      }
    } catch (_) {}

    // 4. navigator.languages alignment.
    try {
      if (Array.isArray(cfg.languages) && cfg.languages.length > 0 && win.Navigator && win.Navigator.prototype) {
        const frozenLangs = Object.freeze(cfg.languages.slice());
        const langGetter = registerNative(function language() { return frozenLangs[0]; }, 'get language');
        const langsGetter = registerNative(function languages() { return frozenLangs; }, 'get languages');
        Object.defineProperty(win.Navigator.prototype, 'language', { get: langGetter, configurable: true, enumerable: true });
        Object.defineProperty(win.Navigator.prototype, 'languages', { get: langsGetter, configurable: true, enumerable: true });
      }
    } catch (_) {}

    // 5. Fix zero outerWidth/outerHeight commonly leaked by headless Chrome.
    try {
      if (win.outerWidth === 0 || win.outerHeight === 0) {
        const ow = Math.max(win.innerWidth || 1366, 320);
        const oh = Math.max((win.innerHeight || 768) + 85, 320);
        Object.defineProperty(win, 'outerWidth', {
          get: registerNative(function outerWidth() { return Math.max(win.innerWidth || ow, 320); }, 'get outerWidth'),
          configurable: true,
          enumerable: true
        });
        Object.defineProperty(win, 'outerHeight', {
          get: registerNative(function outerHeight() { return Math.max((win.innerHeight || 768) + 85, oh); }, 'get outerHeight'),
          configurable: true,
          enumerable: true
        });
      }
    } catch (_) {}

    if (cfg.level !== 'full') {
      return;
    }

    // --- LevelFull patches ---

    // 6. Plugins & MimeTypes realism (only when empty in headless Chromium).
    try {
      if (win.navigator && (!win.navigator.plugins || win.navigator.plugins.length === 0)) {
        const makeMime = (type, suffixes, description) => ({
          type: type,
          suffixes: suffixes,
          description: description
        });
        const pdfMime1 = makeMime('application/pdf', 'pdf', 'Portable Document Format');
        const pdfMime2 = makeMime('text/pdf', 'pdf', 'Portable Document Format');
        const makePlugin = (name, filename, description) => {
          const p = {
            name: name,
            filename: filename,
            description: description,
            0: pdfMime1,
            1: pdfMime2,
            length: 2,
            item: registerNative(function item(i) { return i === 0 ? pdfMime1 : (i === 1 ? pdfMime2 : null); }, 'item'),
            namedItem: registerNative(function namedItem(n) { return n === 'application/pdf' ? pdfMime1 : (n === 'text/pdf' ? pdfMime2 : null); }, 'namedItem')
          };
          if (win.Plugin && win.Plugin.prototype) {
            try { Object.setPrototypeOf(p, win.Plugin.prototype); } catch (_) {}
          }
          return p;
        };
        const pluginList = [
          makePlugin('PDF Viewer', 'internal-pdf-viewer', 'Portable Document Format'),
          makePlugin('Chrome PDF Viewer', 'internal-pdf-viewer', 'Portable Document Format'),
          makePlugin('Chromium PDF Viewer', 'internal-pdf-viewer', 'Portable Document Format'),
          makePlugin('Microsoft Edge PDF Viewer', 'internal-pdf-viewer', 'Portable Document Format'),
          makePlugin('WebKit built-in PDF', 'internal-pdf-viewer', 'Portable Document Format')
        ];
        const pluginArray = {
          length: pluginList.length,
          item: registerNative(function item(i) { return pluginList[i] || null; }, 'item'),
          namedItem: registerNative(function namedItem(n) { return pluginList.find(p => p.name === n) || null; }, 'namedItem'),
          refresh: registerNative(function refresh() {}, 'refresh'),
          [Symbol.iterator]: function* () { for (const p of pluginList) yield p; }
        };
        pluginList.forEach((p, idx) => { pluginArray[idx] = p; pluginArray[p.name] = p; });
        if (win.PluginArray && win.PluginArray.prototype) {
          try { Object.setPrototypeOf(pluginArray, win.PluginArray.prototype); } catch (_) {}
        }
        const mimeList = [pdfMime1, pdfMime2];
        const mimeArray = {
          length: mimeList.length,
          item: registerNative(function item(i) { return mimeList[i] || null; }, 'item'),
          namedItem: registerNative(function namedItem(n) { return mimeList.find(m => m.type === n) || null; }, 'namedItem'),
          [Symbol.iterator]: function* () { for (const m of mimeList) yield m; }
        };
        mimeList.forEach((m, idx) => { mimeArray[idx] = m; mimeArray[m.type] = m; });
        if (win.MimeTypeArray && win.MimeTypeArray.prototype) {
          try { Object.setPrototypeOf(mimeArray, win.MimeTypeArray.prototype); } catch (_) {}
        }
        Object.defineProperty(win.Navigator.prototype, 'plugins', {
          get: registerNative(function plugins() { return pluginArray; }, 'get plugins'),
          configurable: true,
          enumerable: true
        });
        Object.defineProperty(win.Navigator.prototype, 'mimeTypes', {
          get: registerNative(function mimeTypes() { return mimeArray; }, 'get mimeTypes'),
          configurable: true,
          enumerable: true
        });
      }
    } catch (_) {}

    // 7. HardwareConcurrency & DeviceMemory deterministic normalization.
    try {
      if (win.Navigator && win.Navigator.prototype) {
        if (cfg.hardwareConcurrency > 0) {
          Object.defineProperty(win.Navigator.prototype, 'hardwareConcurrency', {
            get: registerNative(function hardwareConcurrency() { return cfg.hardwareConcurrency; }, 'get hardwareConcurrency'),
            configurable: true,
            enumerable: true
          });
        }
        if (cfg.deviceMemory > 0) {
          Object.defineProperty(win.Navigator.prototype, 'deviceMemory', {
            get: registerNative(function deviceMemory() { return cfg.deviceMemory; }, 'get deviceMemory'),
            configurable: true,
            enumerable: true
          });
        }
      }
    } catch (_) {}

    // 8. WebGL Vendor/Renderer normalization (only when software SwiftShader/llvmpipe is exposed).
    try {
      const patchWebGL = (Ctor) => {
        if (!Ctor || !Ctor.prototype || typeof Ctor.prototype.getParameter !== 'function') return;
        const origGetParam = Ctor.prototype.getParameter;
        const wrapped = registerNative(function getParameter(param) {
          const val = origGetParam.call(this, param);
          if (param === 37445 || param === 37446) {
            const rawRenderer = String(origGetParam.call(this, 37446) || '');
            if (/swiftshader|llvmpipe|software/i.test(rawRenderer)) {
              return param === 37445 ? cfg.webglVendor : cfg.webglRenderer;
            }
          }
          return val;
        }, 'getParameter');
        Object.defineProperty(Ctor.prototype, 'getParameter', {
          value: wrapped,
          writable: true,
          configurable: true
        });
      };
      patchWebGL(win.WebGLRenderingContext);
      patchWebGL(win.WebGL2RenderingContext);
    } catch (_) {}

    // 9. Deterministic per-profile Canvas & AudioBuffer micro-noise (stable across calls for same profile).
    try {
      const applyCanvasDelta = (ctx2d, width, height) => {
        if (!ctx2d || width <= 0 || height <= 0) return;
        const px = cfg.canvasSeed % width;
        const py = ((cfg.canvasSeed >>> 8) & 0xffff) % height;
        const img = origGetImageData.call(ctx2d, px, py, 1, 1);
        if (img && img.data && img.data.length >= 4 && img.data[3] > 0) {
          const next = img.data[0] + cfg.canvasNoiseDelta;
          img.data[0] = next < 0 ? 0 : (next > 255 ? 255 : next);
          ctx2d.putImageData(img, px, py);
        }
      };
      const origGetImageData = win.CanvasRenderingContext2D && win.CanvasRenderingContext2D.prototype.getImageData;
      const origToDataURL = win.HTMLCanvasElement && win.HTMLCanvasElement.prototype.toDataURL;
      if (origToDataURL && origGetImageData) {
        const wrappedToDataURL = registerNative(function toDataURL() {
          try {
            const ctx2d = this.getContext && this.getContext('2d');
            if (ctx2d && this.width > 0 && this.height > 0) {
              const clone = win.document.createElement('canvas');
              clone.width = this.width;
              clone.height = this.height;
              const cloneCtx = clone.getContext('2d');
              if (cloneCtx) {
                cloneCtx.drawImage(this, 0, 0);
                applyCanvasDelta(cloneCtx, clone.width, clone.height);
                return origToDataURL.apply(clone, arguments);
              }
            }
          } catch (_) {}
          return origToDataURL.apply(this, arguments);
        }, 'toDataURL');
        Object.defineProperty(win.HTMLCanvasElement.prototype, 'toDataURL', {
          value: wrappedToDataURL,
          writable: true,
          configurable: true
        });
      }
    } catch (_) {}

    try {
      if (win.AudioBuffer && win.AudioBuffer.prototype && typeof win.AudioBuffer.prototype.getChannelData === 'function') {
        const origGetChannelData = win.AudioBuffer.prototype.getChannelData;
        const touchedBuffers = new WeakSet();
        const wrappedGetChannelData = registerNative(function getChannelData() {
          const data = origGetChannelData.apply(this, arguments);
          try {
            if (data && data.length > 0 && !touchedBuffers.has(this)) {
              touchedBuffers.add(this);
              const idx = cfg.canvasSeed % data.length;
              data[idx] = data[idx] + cfg.audioNoiseEpsilon;
            }
          } catch (_) {}
          return data;
        }, 'getChannelData');
        Object.defineProperty(win.AudioBuffer.prototype, 'getChannelData', {
          value: wrappedGetChannelData,
          writable: true,
          configurable: true
        });
      }
    } catch (_) {}

    // 10. Same-origin dynamic iframe (about:blank / srcdoc) consistency.
    try {
      const iframeProto = win.HTMLIFrameElement && win.HTMLIFrameElement.prototype;
      const cwDesc = iframeProto && Object.getOwnPropertyDescriptor(iframeProto, 'contentWindow');
      if (cwDesc && typeof cwDesc.get === 'function') {
        const origCWGet = cwDesc.get;
        const wrappedCWGet = registerNative(function contentWindow() {
          const cw = origCWGet.call(this);
          if (cw) {
            try { applyToWindow(cw); } catch (_) {}
          }
          return cw;
        }, 'get contentWindow');
        Object.defineProperty(iframeProto, 'contentWindow', {
          get: wrappedCWGet,
          configurable: true,
          enumerable: true
        });
      }
    } catch (_) {}
  }

  applyToWindow(window);
`)
	fmt.Fprintf(&b, "})(%s);", string(rawParams))
	return b.String()
}
