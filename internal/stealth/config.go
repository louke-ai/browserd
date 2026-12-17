package stealth

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// Level defines the tiered CDP anti-detection & fingerprint hardening intensity.
type Level string

const (
	// LevelOff disables stealth launch overrides and CDP script injection.
	LevelOff Level = "off"
	// LevelLight applies zero-breakage production baseline patches (UA/Client Hints, webdriver, chrome object, outer dimensions, permissions).
	LevelLight Level = "light"
	// LevelFull extends LevelLight with deterministic per-profile WebGL/Canvas/Audio/plugins/hardware/iframe normalization.
	LevelFull Level = "full"
)

// Config configures tiered stealth behavior for Chromium launch and per-target CDP bootstrap.
type Config struct {
	Level          Level  `json:"level"`
	Locale         string `json:"locale,omitempty"`
	Timezone       string `json:"timezone,omitempty"`
	ViewportWidth  int    `json:"viewport_width,omitempty"`
	ViewportHeight int    `json:"viewport_height,omitempty"`
	WebRTCGuard    bool   `json:"webrtc_guard,omitempty"`
}

// ProfileFingerprint holds deterministic per-profile desktop fingerprint parameters used by LevelFull.
type ProfileFingerprint struct {
	Profile             string   `json:"profile"`
	Seed                uint32   `json:"seed"`
	HardwareConcurrency int      `json:"hardware_concurrency"`
	DeviceMemory        int      `json:"device_memory"`
	Languages           []string `json:"languages"`
	AcceptLanguage      string   `json:"accept_language"`
	WebGLVendor         string   `json:"webgl_vendor"`
	WebGLRenderer       string   `json:"webgl_renderer"`
	CanvasNoiseDelta    int      `json:"canvas_noise_delta"`
	AudioNoiseEpsilon   float64  `json:"audio_noise_epsilon"`
}

// ParseLevel validates and normalizes a stealth tier string.
func ParseLevel(raw string) (Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "light":
		return LevelLight, nil
	case "off", "none", "disabled":
		return LevelOff, nil
	case "full", "maximum", "max":
		return LevelFull, nil
	default:
		return "", fmt.Errorf("invalid stealth level %q (expected off, light, or full)", raw)
	}
}

// EffectiveLevel returns the normalized stealth level (defaulting empty to LevelLight).
func (c Config) EffectiveLevel() Level {
	if c.Level == "" {
		return LevelLight
	}
	lvl, err := ParseLevel(string(c.Level))
	if err != nil {
		return LevelLight
	}
	return lvl
}

// EffectiveViewport returns normalized viewport dimensions for headless launch defaults.
func (c Config) EffectiveViewport() (int, int) {
	w := c.ViewportWidth
	h := c.ViewportHeight
	if w < 320 || w > 7680 {
		w = 1366
	}
	if h < 240 || h > 4320 {
		h = 768
	}
	return w, h
}

// DefaultConfig resolves stealth configuration from environment variables with safe defaults:
//   - LOUKE_BROWSER_STEALTH: off | light (default) | full
//   - LOUKE_BROWSER_STEALTH_LOCALE: e.g. zh-CN or en-US
//   - LOUKE_BROWSER_STEALTH_TIMEZONE: e.g. Asia/Shanghai
//   - LOUKE_BROWSER_STEALTH_WEBRTC_GUARD: true | false
func DefaultConfig() Config {
	lvl, err := ParseLevel(os.Getenv("LOUKE_BROWSER_STEALTH"))
	if err != nil {
		lvl = LevelLight
	}
	return Config{
		Level:          lvl,
		Locale:         strings.TrimSpace(os.Getenv("LOUKE_BROWSER_STEALTH_LOCALE")),
		Timezone:       strings.TrimSpace(os.Getenv("LOUKE_BROWSER_STEALTH_TIMEZONE")),
		ViewportWidth:  1366,
		ViewportHeight: 768,
		WebRTCGuard:    parseEnvBool("LOUKE_BROWSER_STEALTH_WEBRTC_GUARD", false),
	}
}

func parseEnvBool(key string, fallback bool) bool {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return fallback
	}
	return b
}

// BuildLanguages derives navigator.languages and HTTP Accept-Language from an optional locale tag.
func BuildLanguages(locale string) ([]string, string) {
	loc := strings.TrimSpace(strings.ReplaceAll(locale, "_", "-"))
	if loc == "" {
		return []string{"zh-CN", "zh", "en-US", "en"}, "zh-CN,zh;q=0.9,en-US;q=0.8,en;q=0.7"
	}
	primary, _, hasRegion := strings.Cut(loc, "-")
	langs := []string{loc}
	if hasRegion && primary != "" && !strings.EqualFold(primary, loc) {
		langs = append(langs, primary)
	}
	if !strings.EqualFold(primary, "en") {
		langs = append(langs, "en-US", "en")
	}
	var parts []string
	for i, l := range langs {
		if i == 0 {
			parts = append(parts, l)
		} else {
			q := 10 - i
			if q < 1 {
				q = 1
			}
			parts = append(parts, fmt.Sprintf("%s;q=0.%d", l, q))
		}
	}
	return langs, strings.Join(parts, ",")
}

// DeriveProfileFingerprint deterministically computes stable desktop fingerprint parameters
// from profileName and host OS so the same Profile maintains consistent identity across restarts.
func DeriveProfileFingerprint(profileName, locale, goos string) ProfileFingerprint {
	name := strings.TrimSpace(profileName)
	if name == "" {
		name = "default"
	}
	if goos == "" {
		goos = runtime.GOOS
	}
	sum := sha256.Sum256([]byte("lok-stealth-v1:" + name))
	seed := binary.BigEndian.Uint32(sum[0:4])

	coresPool := []int{4, 8, 8, 12, 16}
	memPool := []int{8, 8, 16}
	cores := coresPool[int(sum[4])%len(coresPool)]
	mem := memPool[int(sum[5])%len(memPool)]

	var vendor, renderer string
	switch goos {
	case "darwin":
		vendor = "Apple Inc."
		macRenderers := []string{"Apple M1", "Apple M2", "Apple M3"}
		renderer = macRenderers[int(sum[6])%len(macRenderers)]
	case "linux":
		vendor = "Google Inc. (Intel)"
		linuxRenderers := []string{
			"ANGLE (Intel, Mesa Intel(R) UHD Graphics 630 (CFL GT2), OpenGL 4.6)",
			"ANGLE (Intel, Mesa Intel(R) Iris(R) Xe Graphics (TGL GT2), OpenGL 4.6)",
		}
		renderer = linuxRenderers[int(sum[6])%len(linuxRenderers)]
	default:
		vendor = "Google Inc. (Intel)"
		winRenderers := []string{
			"ANGLE (Intel, Intel(R) UHD Graphics 630 Direct3D11 vs_5_0 ps_5_0, D3D11)",
			"ANGLE (Intel, Intel(R) Iris(R) Xe Graphics Direct3D11 vs_5_0 ps_5_0, D3D11)",
			"ANGLE (NVIDIA, NVIDIA GeForce RTX 3060 Direct3D11 vs_5_0 ps_5_0, D3D11)",
		}
		renderer = winRenderers[int(sum[6])%len(winRenderers)]
	}

	delta := 1
	if sum[7]&1 == 1 {
		delta = -1
	}
	// Deterministic epsilon in [1e-7, 9e-7] for imperceptible yet profile-stable AudioBuffer variation.
	audioEps := float64(1+int(sum[8]%9)) * 1e-7

	langs, acceptLang := BuildLanguages(locale)
	return ProfileFingerprint{
		Profile:             name,
		Seed:                seed,
		HardwareConcurrency: cores,
		DeviceMemory:        mem,
		Languages:           langs,
		AcceptLanguage:      acceptLang,
		WebGLVendor:         vendor,
		WebGLRenderer:       renderer,
		CanvasNoiseDelta:    delta,
		AudioNoiseEpsilon:   audioEps,
	}
}
