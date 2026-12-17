package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"browserd/internal/cdp"
	"browserd/internal/stealth"
	"browserd/internal/runtimepaths"
)

// SandboxMode defines the sandbox policy for Chrome launch.
type SandboxMode int

const (
	// SandboxAuto automatically detects privileges: injects --no-sandbox if elevated Admin, keeps sandbox enabled if standard user.
	SandboxAuto SandboxMode = iota
	// SandboxEnabled explicitly forces sandbox enabled (never injects --no-sandbox).
	SandboxEnabled
	// SandboxDisabled explicitly disables sandbox (injects --no-sandbox).
	SandboxDisabled
)

// BrowserConfig configures Chromium launch parameters.
type BrowserConfig struct {
	ExecutablePath string
	UserDataDir    string
	DebugPort      int
	Headless       bool
	SandboxMode    SandboxMode
	Stealth        stealth.Config
	AdditionalArgs []string
}

// BrowserInstance represents an owned Chromium process or a connection to an
// already running browser. Only an owned process is shut down by Close.
type BrowserInstance struct {
	Cmd         *exec.Cmd
	DebugPort   int
	UserDataDir string
	WSURL       string
	Version     cdp.BrowserVersion
	exited      chan struct{}
	waitErr     error
	attached    *cdp.Client
	closeOnce   sync.Once
	closeErr    error
}

// FindBrowserExecutable returns the first valid browser binary found on the system.
func FindBrowserExecutable() (string, error) {
	if env := os.Getenv("LOUKE_BROWSER_BIN"); env != "" {
		if _, err := os.Stat(env); err == nil {
			return env, nil
		}
	}
	if env := os.Getenv("CHROME_BIN"); env != "" {
		if _, err := os.Stat(env); err == nil {
			return env, nil
		}
	}

	var candidates []string
	switch runtime.GOOS {
	case "windows":
		localAppData := os.Getenv("LOCALAPPDATA")
		candidates = []string{
			`C:\Program Files\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
			filepath.Join(localAppData, `Google\Chrome\Application\chrome.exe`),
			`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
			`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
		}
	case "darwin":
		candidates = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		}
	default: // linux / bsd
		candidates = []string{
			"/usr/bin/google-chrome",
			"/usr/bin/google-chrome-stable",
			"/usr/bin/chromium",
			"/usr/bin/chromium-browser",
			"/snap/bin/chromium",
			"/usr/bin/microsoft-edge",
		}
	}

	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}
	for _, bin := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome", "msedge"} {
		if p, err := exec.LookPath(bin); err == nil && p != "" {
			return p, nil
		}
	}
	return "", errors.New("no compatible Chromium/Chrome/Edge executable found on this system")
}

// BrowserDataDir returns the browser's persistent state directory under a runtime root.
func BrowserDataDir(root string) (string, error) {
	paths, err := runtimepaths.Resolve(root)
	if err != nil {
		return "", err
	}
	return filepath.Join(paths.State, "browser"), nil
}

// GetFreePort returns an available TCP port for debugging, avoiding reserved ranges.
func GetFreePort() (int, error) {
	// First probe preferred range (19222 - 19350)
	for p := 19222; p <= 19350; p++ {
		addr := fmt.Sprintf("127.0.0.1:%d", p)
		l, err := net.Listen("tcp", addr)
		if err == nil {
			_ = l.Close()
			return p, nil
		}
	}
	// Fallback to ephemeral listener
	addr, err := net.ResolveTCPAddr("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	l, err := net.ListenTCP("tcp", addr)
	if err != nil {
		return 0, err
	}
	port := l.Addr().(*net.TCPAddr).Port
	defer l.Close()
	return port, nil
}

// BuildBrowserArgs constructs the argument list for Chromium launch.
func BuildBrowserArgs(cfg BrowserConfig, port int, userDataDir string) []string {
	debugPortArg := fmt.Sprintf("--remote-debugging-port=%d", port)
	debugAddressArg := "--remote-debugging-address=127.0.0.1"

	args := []string{
		debugPortArg,
		debugAddressArg,
		fmt.Sprintf("--user-data-dir=%s", userDataDir),
		"--profile-directory=Default",
	}
	for _, a := range stealth.LaunchArgs(cfg.Stealth, cfg.Headless) {
		if a == "--no-sandbox" {
			continue
		}
		args = append(args, a)
	}

	if cfg.Headless {
		args = append(args, "--headless=new")
	}

	// Determine sandbox behavior:
	// On Windows, Chromium automation with custom --user-data-dir and debugging ports requires --no-sandbox
	// to avoid renderer Job Object / AppContainer permission crashes.
	// Therefore, SandboxAuto defaults to true. Only when the user explicitly forces --sandbox do we omit it.
	injectNoSandbox := true
	switch cfg.SandboxMode {
	case SandboxDisabled:
		injectNoSandbox = true
	case SandboxEnabled:
		injectNoSandbox = false
	case SandboxAuto:
		injectNoSandbox = true
	}

	// Filter and append additional args
	var filteredAdditional []string
	hasNoSandboxInCustom := false
	for _, arg := range cfg.AdditionalArgs {
		trimmed := strings.TrimSpace(arg)
		if trimmed == "" {
			continue
		}
		name, _, _ := strings.Cut(trimmed, "=")
		switch strings.ToLower(strings.TrimLeft(name, "-/")) {
		case "user-data-dir", "remote-debugging-port", "remote-debugging-address", "remote-debugging-pipe":
			continue
		}
		if trimmed == "--no-sandbox" {
			if cfg.SandboxMode == SandboxEnabled {
				// Suppress --no-sandbox when sandbox is explicitly forced enabled
				continue
			}
			hasNoSandboxInCustom = true
		}
		filteredAdditional = append(filteredAdditional, trimmed)
	}

	if injectNoSandbox && !hasNoSandboxInCustom {
		args = append(args, "--no-sandbox")
	}

	args = append(args, filteredAdditional...)
	args = append(args, "about:blank")
	return args
}

// LaunchBrowser connects to an existing Chromium for the profile when possible,
// otherwise it starts one. Close detaches from reused browsers.
func LaunchBrowser(ctx context.Context, cfg BrowserConfig) (*BrowserInstance, error) {
	userDataDir, err := resolveUserDataDir(cfg.UserDataDir)
	if err != nil {
		return nil, err
	}
	activePortFile := filepath.Join(userDataDir, "DevToolsActivePort")
	if existing := attachProfileBrowser(ctx, userDataDir, activePortFile); existing != nil {
		return existing, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	binPath := cfg.ExecutablePath
	if binPath == "" {
		var err error
		binPath, err = FindBrowserExecutable()
		if err != nil {
			return nil, err
		}
	}

	// Port zero lets Chromium allocate a port without a check-then-bind race.
	port := max(cfg.DebugPort, 0)
	browserArgs := BuildBrowserArgs(cfg, port, userDataDir)
	fmt.Fprintf(os.Stderr, "[LaunchBrowser] binPath=%s portFile=%s\n[LaunchBrowser] args=%v\n", binPath, activePortFile, browserArgs)
	cmd := exec.Command(binPath, browserArgs...)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start chromium process: %w", err)
	}
	instance := &BrowserInstance{Cmd: cmd, UserDataDir: userDataDir, exited: make(chan struct{})}
	go func() {
		instance.waitErr = cmd.Wait()
		close(instance.exited)
		fmt.Fprintf(os.Stderr, "[LaunchBrowser] process %d exited with err=%v\n", cmd.Process.Pid, instance.waitErr)
	}()

	startupCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	port, wsURL, err := instance.waitForDevTools(startupCtx, port, activePortFile)
	if err != nil {
		_ = instance.terminate()
		// A competing Chromium launch may have acquired the profile but not
		// published its DevTools endpoint yet.
		if existing := waitForProfileBrowser(startupCtx, userDataDir, activePortFile); existing != nil {
			return existing, nil
		}
		return nil, err
	}
	instance.DebugPort = port
	instance.WSURL = wsURL
	if verClient, vErr := cdp.Dial(startupCtx, wsURL); vErr == nil {
		if ver, gErr := verClient.GetBrowserVersion(startupCtx); gErr == nil {
			instance.Version = ver
		}
		_ = verClient.Close()
	}
	if !cfg.Headless {
		ensureBrowserWindowVisible(cmd.Process.Pid)
	}
	return instance, nil
}

func resolveUserDataDir(dir string) (string, error) {
	if dir == "" {
		paths, err := runtimepaths.FromEnv()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(paths.State, "browser", "profiles", DefaultProfile)
	}
	if !filepath.IsAbs(dir) {
		paths, err := runtimepaths.FromEnv()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(paths.State, "browser", "profiles", dir)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve user data dir: %w", err)
	}
	if err := os.MkdirAll(abs, 0755); err != nil {
		return "", fmt.Errorf("create user data dir: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("resolve user data dir %q: %w", abs, err)
	}
	return resolved, nil
}

func newUserDataDir() string {
	paths, err := runtimepaths.FromEnv()
	if err != nil {
		return ""
	}
	return filepath.Join(paths.State, "browser", "profiles", DefaultProfile)
}

var browserDebugPath = regexp.MustCompile(`^/devtools/browser/[a-fA-F0-9-]+$`)

func readDevToolsEndpoint(portFile string) (int, string, error) {
	f, err := os.Open(portFile)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 1024))
	if err != nil {
		return 0, "", err
	}
	lines := strings.Fields(string(data))
	if len(lines) != 2 || !browserDebugPath.MatchString(lines[1]) {
		return 0, "", errors.New("invalid DevTools port file")
	}
	port, err := strconv.Atoi(lines[0])
	if err != nil || port < 1 || port > 65535 {
		return 0, "", errors.New("invalid DevTools port")
	}
	return port, fmt.Sprintf("ws://127.0.0.1:%d%s", port, lines[1]), nil
}

func attachProfileBrowser(ctx context.Context, dir, portFile string) *BrowserInstance {
	port, wsURL, err := readDevToolsEndpoint(portFile)
	if err != nil {
		return nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	client, err := cdp.Dial(probeCtx, wsURL)
	if err != nil {
		return nil
	}
	var ver cdp.BrowserVersion
	if err := client.Call(probeCtx, "Browser.getVersion", nil, &ver); err != nil {
		_ = client.Close()
		return nil
	}
	return &BrowserInstance{UserDataDir: dir, DebugPort: port, WSURL: wsURL, Version: ver, attached: client}
}

func waitForProfileBrowser(ctx context.Context, dir, portFile string) *BrowserInstance {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if existing := attachProfileBrowser(ctx, dir, portFile); existing != nil {
			return existing
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
	return nil
}

func (bi *BrowserInstance) ownsEndpoint(ctx context.Context, wsURL string) bool {
	probeCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	client, err := cdp.Dial(probeCtx, wsURL)
	if err != nil {
		return false
	}
	defer client.Close()
	var result struct {
		ProcessInfo []struct {
			Type string `json:"type"`
			ID   int    `json:"id"`
		} `json:"processInfo"`
	}
	if err := client.Call(probeCtx, "SystemInfo.getProcessInfo", nil, &result); err != nil {
		return false
	}
	for _, process := range result.ProcessInfo {
		if process.Type == "browser" {
			return process.ID == bi.Cmd.Process.Pid
		}
	}
	return false
}

func (bi *BrowserInstance) waitForDevTools(ctx context.Context, port int, portFile string) (int, string, error) {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	client := &http.Client{Timeout: time.Second}
	for {
		select {
		case <-bi.exited:
			return 0, "", fmt.Errorf("Chromium exited before DevTools was ready (profile %q): %v", bi.UserDataDir, bi.waitErr)
		case <-ctx.Done():
			return 0, "", fmt.Errorf("waiting for Chromium DevTools (profile %q): %w", bi.UserDataDir, ctx.Err())
		case <-ticker.C:
			if port == 0 {
				detectedPort, wsURL, err := readDevToolsEndpoint(portFile)
				if err == nil && bi.ownsEndpoint(ctx, wsURL) {
					return detectedPort, wsURL, nil
				}
				continue
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/json/version", port), nil)
			if err != nil {
				return 0, "", err
			}
			resp, err := client.Do(req)
			if err != nil {
				if strings.Contains(err.Error(), "forbidden by its access permissions") {
					return 0, "", err
				}
				continue
			}
			var version struct {
				WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
			}
			err = json.NewDecoder(resp.Body).Decode(&version)
			resp.Body.Close()
			if err == nil && resp.StatusCode == http.StatusOK && bi.ownsEndpoint(ctx, version.WebSocketDebuggerURL) {
				return port, version.WebSocketDebuggerURL, nil
			}
		}
	}
}

// BrowserLauncher abstracts how a Chromium-compatible browser instance is started or attached.
// Future extensions (remote CDP, container grid, custom runtime) can supply a custom launcher.
type BrowserLauncher func(ctx context.Context, cfg BrowserConfig) (*BrowserInstance, error)

// Alive reports whether this browser process or attached CDP connection is still running.
func (bi *BrowserInstance) Alive() bool {
	if bi == nil {
		return false
	}
	return bi.running()
}

// IsAttached reports whether this instance is attached to an externally managed browser.
func (bi *BrowserInstance) IsAttached() bool {
	return bi != nil && bi.attached != nil
}

// PID returns the OS process ID for owned Chromium instances, or 0 for attached instances.
func (bi *BrowserInstance) PID() int {
	if bi == nil || bi.Cmd == nil || bi.Cmd.Process == nil {
		return 0
	}
	return bi.Cmd.Process.Pid
}

func (bi *BrowserInstance) running() bool {
	if bi.attached != nil {
		select {
		case <-bi.attached.Done():
			return false
		default:
			return true
		}
	}
	select {
	case <-bi.exited:
		return false
	default:
		return true
	}
}

func (bi *BrowserInstance) terminate() error {
	if bi.Cmd == nil || bi.Cmd.Process == nil {
		if bi.exited != nil {
			select {
			case <-bi.exited:
			default:
				close(bi.exited)
			}
		}
		return nil
	}
	if err := bi.Cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	<-bi.exited
	return nil
}

// Close detaches from reused browsers. For owned browsers, it lets Chromium
// flush its profile before falling back to terminating the process.
func (bi *BrowserInstance) Close() error {
	bi.closeOnce.Do(func() {
		if bi.attached != nil {
			bi.closeErr = bi.attached.Close()
			return
		}
		if !bi.running() {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if client, err := cdp.Dial(ctx, bi.WSURL); err == nil {
			// Chromium can disconnect before acknowledging Browser.close.
			_ = client.Call(ctx, "Browser.close", nil, nil)
			_ = client.Close()
		}
		select {
		case <-bi.exited:
		case <-ctx.Done():
			bi.closeErr = bi.terminate()
		}
	})
	return bi.closeErr
}
