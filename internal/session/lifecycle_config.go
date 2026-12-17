package session

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// LifecycleConfig controls session/tab reclamation, browser idle auto-shutdown,
// and concurrency defaults across all managed profiles.
type LifecycleConfig struct {
	IdleSessionTTL    time.Duration // Reclaim idle task tabs after this duration (0 disables).
	HumanAssistTTL    time.Duration // Extended TTL while awaiting human login/captcha assistance.
	BrowserIdleTTL    time.Duration // Auto-close Chrome for a profile with 0 active tasks (0 disables).
	MaxTabsPerProfile int           // LRU eviction threshold for idle task tabs per profile (0 disables).
	ReapInterval      time.Duration // Background reaper sweep interval.
	KeepWarmBlank     bool          // Keep one about:blank sentinel tab when closing the last task tab while warm.
}

// DefaultLifecycleConfig returns production defaults with optional environment overrides:
//   - LOUKE_BROWSER_IDLE_TTL (default: 15m)
//   - LOUKE_BROWSER_ASSIST_TTL (default: 60m)
//   - LOUKE_BROWSER_PROCESS_IDLE_TTL (default: 30m, 0 disables auto-shutdown)
//   - LOUKE_BROWSER_MAX_TABS (default: 8)
//   - LOUKE_BROWSER_REAP_INTERVAL (default: 30s)
func DefaultLifecycleConfig() LifecycleConfig {
	return LifecycleConfig{
		IdleSessionTTL:    envDuration("LOUKE_BROWSER_IDLE_TTL", 15*time.Minute),
		HumanAssistTTL:    envDuration("LOUKE_BROWSER_ASSIST_TTL", 60*time.Minute),
		BrowserIdleTTL:    envDuration("LOUKE_BROWSER_PROCESS_IDLE_TTL", 30*time.Minute),
		MaxTabsPerProfile: envInt("LOUKE_BROWSER_MAX_TABS", 8, 0, 64),
		ReapInterval:      envDuration("LOUKE_BROWSER_REAP_INTERVAL", 30*time.Second),
		KeepWarmBlank:     true,
	}
}

// DefaultBrowserCapacity returns the default concurrency capacity per browser profile window.
// Defaults to 1 so concurrent tasks never fight over foreground tab focus in the same Chrome window.
// Override with LOUKE_BROWSER_CAPACITY (clamped to 1..4).
func DefaultBrowserCapacity() int {
	return envInt("LOUKE_BROWSER_CAPACITY", 1, 1, 4)
}

func envDuration(key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	if raw == "0" {
		return 0
	}
	if d, err := time.ParseDuration(raw); err == nil && d >= 0 {
		return d
	}
	return fallback
}

func envInt(key string, fallback, minVal, maxVal int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	if v < minVal {
		return minVal
	}
	if maxVal > 0 && v > maxVal {
		return maxVal
	}
	return v
}
