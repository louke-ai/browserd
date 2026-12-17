package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"browserd/internal/automation"
	"browserd/internal/runtimepaths"
	"browserd/internal/server"
	"browserd/internal/session"
	"browserd/internal/stealth"
)

type browserRuntimeFlags struct {
	headless        bool
	runtimeRoot     string
	playbooksDir    string
	templatesDir    string
	sandbox         bool
	noSandbox       bool
	stealthLevel    string
	stealthLocale   string
	stealthTimezone string
	stealthWebRTC   bool
	customArgs      []string
}

type resolvedRuntimeConfig struct {
	headless     bool
	runtimeRoot  string
	playbooksDir string
	sandboxMode  session.SandboxMode
	stealthCfg   stealth.Config
	customArgs   []string
}

func newBrowserRuntimeFlags() *browserRuntimeFlags {
	d := stealth.DefaultConfig()
	return &browserRuntimeFlags{
		runtimeRoot:     os.Getenv(runtimepaths.EnvRoot),
		stealthLevel:    string(d.Level),
		stealthLocale:   d.Locale,
		stealthTimezone: d.Timezone,
		stealthWebRTC:   d.WebRTCGuard,
	}
}

func (f *browserRuntimeFlags) bind(cmd *cobra.Command, runtimeRootUsage string) {
	cmd.Flags().BoolVar(&f.headless, "headless", false, "Run browser in headless mode")
	cmd.Flags().StringVar(&f.runtimeRoot, "runtime-root", f.runtimeRoot, runtimeRootUsage)
	cmd.Flags().StringVar(&f.playbooksDir, "playbooks-dir", "", "Directory for browser automation playbooks (defaults to ./playbooks/browser)")
	cmd.Flags().StringVar(&f.templatesDir, "templates-dir", "", "Deprecated alias for --playbooks-dir")
	cmd.Flags().BoolVar(&f.sandbox, "sandbox", false, "Explicitly force Chrome sandbox enabled (never inject --no-sandbox)")
	cmd.Flags().BoolVar(&f.noSandbox, "no-sandbox", false, "Explicitly force Chrome sandbox disabled (inject --no-sandbox)")
	cmd.Flags().StringVar(&f.stealthLevel, "stealth", f.stealthLevel, "CDP stealth level: off | light | full")
	cmd.Flags().StringVar(&f.stealthLocale, "stealth-locale", f.stealthLocale, "Optional stealth locale override (e.g. zh-CN)")
	cmd.Flags().StringVar(&f.stealthTimezone, "stealth-timezone", f.stealthTimezone, "Optional stealth timezone override (e.g. Asia/Shanghai)")
	cmd.Flags().BoolVar(&f.stealthWebRTC, "stealth-webrtc-guard", f.stealthWebRTC, "Restrict non-proxied WebRTC UDP in full stealth mode")
	cmd.Flags().StringArrayVar(&f.customArgs, "args", nil, "Arbitrary Chrome launch arguments (can be specified multiple times)")
	cmd.MarkFlagsMutuallyExclusive("sandbox", "no-sandbox")
}

func (f *browserRuntimeFlags) resolve(cmd *cobra.Command, requireRuntimeRoot bool) (resolvedRuntimeConfig, error) {
	rtRoot := strings.TrimSpace(f.runtimeRoot)
	if rtRoot == "" {
		if requireRuntimeRoot {
			return resolvedRuntimeConfig{}, fmt.Errorf("--runtime-root or %s is required", runtimepaths.EnvRoot)
		}
		rtRoot = defaultRuntimeRoot()
	}
	lvl, err := stealth.ParseLevel(f.stealthLevel)
	if err != nil {
		return resolvedRuntimeConfig{}, err
	}
	return resolvedRuntimeConfig{
		headless:     f.headless,
		runtimeRoot:  rtRoot,
		playbooksDir: resolvePlaybooksDir(f.playbooksDir, f.templatesDir),
		sandboxMode:  resolveSandboxMode(cmd, f.sandbox, f.noSandbox),
		stealthCfg: stealth.Config{
			Level:          lvl,
			Locale:         strings.TrimSpace(f.stealthLocale),
			Timezone:       strings.TrimSpace(f.stealthTimezone),
			ViewportWidth:  1366,
			ViewportHeight: 768,
			WebRTCGuard:    f.stealthWebRTC,
		},
		customArgs: parseCustomArgs(f.customArgs),
	}, nil
}

func defaultRuntimeRoot() string {
	if v := strings.TrimSpace(os.Getenv(runtimepaths.EnvRoot)); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("BROWSERD_RUNTIME_ROOT")); v != "" {
		return v
	}
	if cacheDir, err := os.UserCacheDir(); err == nil && strings.TrimSpace(cacheDir) != "" {
		return filepath.Join(cacheDir, "browserd")
	}
	return filepath.Join(os.TempDir(), "browserd")
}

func resolvePlaybooksDir(primary, legacy string) string {
	if strings.TrimSpace(primary) != "" {
		return strings.TrimSpace(primary)
	}
	if strings.TrimSpace(legacy) != "" {
		return strings.TrimSpace(legacy)
	}
	if configured := strings.TrimSpace(os.Getenv("LOUKE_BROWSER_PLAYBOOKS_DIR")); configured != "" {
		return configured
	}
	defaultPB := filepath.Join(".", "playbooks", "browser")
	if info, err := os.Stat(defaultPB); err == nil && info.IsDir() {
		return defaultPB
	}
	return filepath.Join(".", "templates", "browser")
}

func initBrowserServer(port int, headless bool, runtimeRoot, templatesDir string, sandboxMode session.SandboxMode, stealthCfg stealth.Config, customArgs []string) (*server.Server, runtimepaths.Paths, func() error, error) {
	paths, err := runtimepaths.Resolve(runtimeRoot)
	if err != nil {
		return nil, runtimepaths.Paths{}, nil, err
	}
	if err := paths.Ensure(); err != nil {
		return nil, runtimepaths.Paths{}, nil, err
	}
	if err := os.Setenv(runtimepaths.EnvRoot, paths.Root); err != nil {
		return nil, runtimepaths.Paths{}, nil, fmt.Errorf("set runtime root: %w", err)
	}
	dataDir := filepath.Join(paths.State, "browser")
	profileDir := filepath.Join(dataDir, "profiles", session.DefaultProfile)
	pool := session.NewSessionPool(profileDir, headless,
		session.WithNamedProfilesDir(filepath.Join(dataDir, "profiles")),
		session.WithSandboxMode(sandboxMode),
		session.WithStealthConfig(stealthCfg),
		session.WithAdditionalArgs(customArgs),
	)

	store, err := automation.NewStore(templatesDir)
	if err != nil {
		_ = pool.Close()
		return nil, runtimepaths.Paths{}, nil, fmt.Errorf("initialize automation template store: %w", err)
	}
	engine := automation.NewEngine(store, nil)
	srv := server.NewServer(port, pool, engine)

	cleanup := func() error {
		srv.Close()
		if err := pool.Close(); err != nil {
			return fmt.Errorf("close browser sessions: %w", err)
		}
		return nil
	}
	return srv, paths, cleanup, nil
}

func joinCleanupErr(base error, cleanup func() error) error {
	if cleanup == nil {
		return base
	}
	if cErr := cleanup(); cErr != nil {
		return errors.Join(base, cErr)
	}
	return base
}
