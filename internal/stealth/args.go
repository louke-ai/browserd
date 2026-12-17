package stealth

import (
	"fmt"
	"strings"
)

// LaunchArgs returns Chromium command-line arguments corresponding to the configured stealth level.
// Sandbox flags (--no-sandbox) are intentionally managed by session.BuildBrowserArgs.
func LaunchArgs(cfg Config, headless bool) []string {
	level := cfg.EffectiveLevel()
	base := []string{
		"--no-first-run",
		"--no-default-browser-check",
		"--remote-allow-origins=*",
	}
	if level == LevelOff {
		base = append(base, "--disable-features=ProfilePickerOnStartup")
		return base
	}

	// LevelLight and LevelFull baseline flags:
	// - Avoids deprecated --disable-infobars (flagged by modern bot detectors).
	// - Disables AutomationControlled Blink feature and background throttling.
	args := append(base,
		"--disable-blink-features=AutomationControlled",
		"--disable-background-networking",
		"--disable-background-timer-throttling",
		"--disable-backgrounding-occluded-windows",
		"--disable-renderer-backgrounding",
		"--disable-features=IsolateOrigins,site-per-process,ProfilePickerOnStartup",
	)

	if headless {
		w, h := cfg.EffectiveViewport()
		args = append(args, fmt.Sprintf("--window-size=%d,%d", w, h))
	}

	if loc := strings.TrimSpace(cfg.Locale); loc != "" {
		args = append(args, fmt.Sprintf("--lang=%s", loc))
	}

	if level == LevelFull && cfg.WebRTCGuard {
		args = append(args, "--force-webrtc-ip-handling-policy=disable_non_proxied_udp")
	}
	return args
}
