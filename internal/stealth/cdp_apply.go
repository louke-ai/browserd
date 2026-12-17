package stealth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strings"

	"browserd/internal/cdp"
)

// CDPCaller abstracts CDP command execution for stealth injection and unit testing.
type CDPCaller interface {
	Call(ctx context.Context, method string, params interface{}, result interface{}) error
}

var chromeVersionRe = regexp.MustCompile(`(?:Chrome|Edg)/(\d+(?:\.\d+)*)`)

// BuildUserAgentOverride constructs CDP Emulation.setUserAgentOverride parameters that
// strip Headless markers while matching the real local Chrome version and OS platform.
func BuildUserAgentOverride(version cdp.BrowserVersion, cfg Config, goos string) map[string]any {
	if goos == "" {
		goos = runtime.GOOS
	}
	rawUA := strings.TrimSpace(version.UserAgent)
	if rawUA == "" {
		rawUA = defaultDesktopUA(goos)
	}
	cleanUA := strings.ReplaceAll(rawUA, "HeadlessChrome/", "Chrome/")
	cleanUA = strings.ReplaceAll(cleanUA, "HeadlessEdg/", "Edg/")

	fullVer := "131.0.0.0"
	if m := chromeVersionRe.FindStringSubmatch(cleanUA); len(m) > 1 {
		fullVer = m[1]
	} else if m := chromeVersionRe.FindStringSubmatch(version.Product); len(m) > 1 {
		fullVer = m[1]
	}
	majorVer, _, _ := strings.Cut(fullVer, ".")
	if majorVer == "" {
		majorVer = "131"
	}

	primaryBrand := "Google Chrome"
	if strings.Contains(cleanUA, "Edg/") {
		primaryBrand = "Microsoft Edge"
	}

	platform, platformVersion, arch := inferPlatformMetadata(cleanUA, goos)
	_, acceptLang := BuildLanguages(cfg.Locale)

	return map[string]any{
		"userAgent":      cleanUA,
		"acceptLanguage": acceptLang,
		"platform":       platformForNavigator(platform),
		"userAgentMetadata": map[string]any{
			"brands": []map[string]string{
				{"brand": "Not)A;Brand", "version": "99"},
				{"brand": "Chromium", "version": majorVer},
				{"brand": primaryBrand, "version": majorVer},
			},
			"fullVersionList": []map[string]string{
				{"brand": "Not)A;Brand", "version": "99.0.0.0"},
				{"brand": "Chromium", "version": fullVer},
				{"brand": primaryBrand, "version": fullVer},
			},
			"fullVersion":     fullVer,
			"platform":        platform,
			"platformVersion": platformVersion,
			"architecture":    arch,
			"model":           "",
			"mobile":          false,
			"bitness":         "64",
			"wow64":           false,
		},
	}
}

func defaultDesktopUA(goos string) string {
	switch goos {
	case "darwin":
		return "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	case "linux":
		return "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	default:
		return "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	}
}

func inferPlatformMetadata(ua, goos string) (platform, platformVersion, arch string) {
	lower := strings.ToLower(ua)
	switch {
	case strings.Contains(lower, "windows") || goos == "windows":
		return "Windows", "10.0.0", "x86"
	case strings.Contains(lower, "macintosh") || strings.Contains(lower, "mac os") || goos == "darwin":
		if runtime.GOARCH == "arm64" {
			return "macOS", "14.5.0", "arm"
		}
		return "macOS", "14.5.0", "x86"
	default:
		if runtime.GOARCH == "arm64" {
			return "Linux", "6.6.0", "arm"
		}
		return "Linux", "6.6.0", "x86"
	}
}

func platformForNavigator(chPlatform string) string {
	switch chPlatform {
	case "Windows":
		return "Win32"
	case "macOS":
		return "MacIntel"
	default:
		return "Linux x86_64"
	}
}

// ApplyToTarget configures protocol-level UA/Client Hints and early document stealth scripts on a page target.
// Strictly preserves Zero-Runtime.enable (never invokes Runtime.enable).
func ApplyToTarget(ctx context.Context, client CDPCaller, version cdp.BrowserVersion, cfg Config, profile string) error {
	if client == nil {
		return errors.New("stealth: nil CDP client")
	}
	if cfg.EffectiveLevel() == LevelOff {
		return nil
	}

	uaParams := BuildUserAgentOverride(version, cfg, runtime.GOOS)
	if err := client.Call(ctx, "Emulation.setUserAgentOverride", uaParams, nil); err != nil {
		return fmt.Errorf("stealth set user-agent override: %w", err)
	}

	if tz := strings.TrimSpace(cfg.Timezone); tz != "" {
		_ = client.Call(ctx, "Emulation.setTimezoneOverride", map[string]any{"timezoneId": tz}, nil)
	}
	if loc := strings.TrimSpace(cfg.Locale); loc != "" {
		_ = client.Call(ctx, "Emulation.setLocaleOverride", map[string]any{"locale": loc}, nil)
	}

	fp := DeriveProfileFingerprint(profile, cfg.Locale, runtime.GOOS)
	script := BuildInitScript(cfg, fp)
	if script != "" {
		var res json.RawMessage
		if err := client.Call(ctx, "Page.addScriptToEvaluateOnNewDocument", map[string]any{
			"source": script,
		}, &res); err != nil {
			return fmt.Errorf("stealth add init script: %w", err)
		}
	}
	return nil
}
