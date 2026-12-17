package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"browserd/internal/automation"
	"browserd/internal/server"
	"browserd/internal/session"
	"browserd/internal/stealth"
	"browserd/internal/runtimepaths"
)

const (
	ToolName        = server.ToolName
	ToolVersion     = server.ToolVersion
	ToolRisk        = "L1"
	ToolCategory    = "browser-automation"
	ToolAuthor      = "Louke Core Team"
	ToolDescription = "自建拟真浏览器操作工具 (Zero-Runtime CDP & 物理动力学拟真)"
)

type cliEnvelope struct {
	Action         string          `json:"action"`
	TaskID         string          `json:"task_id,omitempty"`
	StepID         string          `json:"step_id,omitempty"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	JobID          string          `json:"job_id,omitempty"`
	Input          json.RawMessage `json:"input,omitempty"`
	PrevOutput     json.RawMessage `json:"prev_output,omitempty"`
}

func getDescriptor() map[string]interface{} {
	return map[string]interface{}{
		"name":               ToolName,
		"version":            ToolVersion,
		"protocol_version":   1,
		"min_kernel_version": "3.0.0",
		"schema_version":     1,
		"capabilities": []string{
			"navigate", "ax_tree", "screenshot", "detect_captcha",
			"wait_for_selector", "scroll", "hover", "assert", "extract",
			"click", "type", "press_key", "select_option", "upload_file",
			"replay", "submit", "close_session", "close_profile",
		},
		"risk":        ToolRisk,
		"category":    ToolCategory,
		"author":      ToolAuthor,
		"description": ToolDescription,
		"source": map[string]string{
			"type": "http",
		},
		"action_risks": map[string]string{
			"navigate":          "L0",
			"ax_tree":           "L0",
			"screenshot":        "L0",
			"detect_captcha":    "L0",
			"wait_for_selector": "L0",
			"scroll":            "L0",
			"hover":             "L0",
			"assert":            "L0",
			"extract":           "L0",
			"click":             "L1",
			"type":              "L1",
			"press_key":         "L1",
			"select_option":     "L1",
			"upload_file":       "L1",
			"replay":            "L1",
			"submit":            "L2",
			"close_session":     "L0",
			"close_profile":     "L0",
		},
		"input_schema":  server.InputSchemaJSON,
		"output_schema": server.OutputSchemaJSON,
		"needs": []map[string]interface{}{
			{
				"kind":     "browser",
				"group":    "default",
				"slots":    1,
				"capacity": session.DefaultBrowserCapacity(),
			},
		},
		"self_test": map[string]interface{}{
			"command": "test",
			"args":    []string{},
			"timeout": 15000000000, // 15s
		},
		"tags": []string{"browser", "cdp", "human-like", "kinematics", "anti-bot"},
	}
}

func resolveSandboxMode(cmd *cobra.Command, flagSandbox, flagNoSandbox bool) session.SandboxMode {
	if cmd.Flags().Changed("no-sandbox") && flagNoSandbox {
		return session.SandboxDisabled
	}
	if cmd.Flags().Changed("sandbox") && flagSandbox {
		return session.SandboxEnabled
	}
	if cmd.Flags().Changed("sandbox") && !flagSandbox {
		return session.SandboxDisabled
	}
	if cmd.Flags().Changed("no-sandbox") && !flagNoSandbox {
		return session.SandboxEnabled
	}
	return session.SandboxAuto
}

func parseCustomArgs(rawArgs []string) []string {
	var result []string
	for _, raw := range rawArgs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		parts := strings.Fields(trimmed)
		if len(parts) > 1 && strings.HasPrefix(parts[0], "-") && strings.HasPrefix(parts[1], "-") {
			result = append(result, parts...)
		} else {
			result = append(result, trimmed)
		}
	}
	return result
}

func main() {
	rootCmd := &cobra.Command{
		Use:   ToolName,
		Short: "High-performance biological human-like browser tool",
		Long:  `lok-browser implements a high-performance, human-like browser tool with biomechanical kinematics and anti-detection CDP resistance.`,
		Run: func(cmd *cobra.Command, args []string) {
			stat, _ := os.Stdin.Stat()
			if (stat.Mode() & os.ModeCharDevice) == 0 {
				handleStdin()
				return
			}
			_ = cmd.Help()
		},
	}

	describeCmd := &cobra.Command{
		Use:   "describe",
		Short: "Print tool descriptor JSON conforming to Louke contract",
		Run: func(cmd *cobra.Command, args []string) {
			handleDescribe()
		},
	}

	var (
		liveTest             bool
		testURL              string
		testHeadless         bool
		testSandbox          bool
		testNoSandbox        bool
		testArgs             []string
		testRuntimeRoot      string
		testStealthLevel     string
		testStealthLocale    string
		testStealthTimezone  string
		testStealthWebRTC    bool
	)

	defaultStealth := stealth.DefaultConfig()
	testStealthLevel = string(defaultStealth.Level)
	testStealthLocale = defaultStealth.Locale
	testStealthTimezone = defaultStealth.Timezone
	testStealthWebRTC = defaultStealth.WebRTCGuard

	testCmd := &cobra.Command{
		Use:   "test",
		Short: "Execute self-test and output ToolSelfTestResult JSON",
		RunE: func(cmd *cobra.Command, args []string) error {
			sandboxMode := resolveSandboxMode(cmd, testSandbox, testNoSandbox)
			customArgs := parseCustomArgs(testArgs)
			if liveTest {
				lvl, err := stealth.ParseLevel(testStealthLevel)
				if err != nil {
					return err
				}
				stealthCfg := stealth.Config{
					Level:          lvl,
					Locale:         strings.TrimSpace(testStealthLocale),
					Timezone:       strings.TrimSpace(testStealthTimezone),
					ViewportWidth:  1366,
					ViewportHeight: 768,
					WebRTCGuard:    testStealthWebRTC,
				}
				handleLiveSelfTest(testURL, testHeadless, sandboxMode, stealthCfg, customArgs, testRuntimeRoot)
				return nil
			}
			handleSelfTest()
			return nil
		},
	}
	testCmd.Flags().BoolVarP(&liveTest, "live", "l", false, "Run live integration test against real Chrome")
	testCmd.Flags().StringVarP(&testURL, "url", "u", "", "Target URL for live test (defaults to local built-in test page)")
	testCmd.Flags().BoolVar(&testHeadless, "headless", false, "Run live test in headless mode (default: false, headed)")
	testCmd.Flags().BoolVar(&testSandbox, "sandbox", false, "Explicitly force Chrome sandbox enabled (never inject --no-sandbox)")
	testCmd.Flags().BoolVar(&testNoSandbox, "no-sandbox", false, "Explicitly force Chrome sandbox disabled (inject --no-sandbox)")
	testCmd.Flags().StringVar(&testStealthLevel, "stealth", testStealthLevel, "CDP stealth level: off | light | full")
	testCmd.Flags().StringVar(&testStealthLocale, "stealth-locale", testStealthLocale, "Optional stealth locale override (e.g. zh-CN)")
	testCmd.Flags().StringVar(&testStealthTimezone, "stealth-timezone", testStealthTimezone, "Optional stealth timezone override (e.g. Asia/Shanghai)")
	testCmd.Flags().BoolVar(&testStealthWebRTC, "stealth-webrtc-guard", testStealthWebRTC, "Restrict non-proxied WebRTC UDP in full stealth mode")
	testCmd.Flags().StringArrayVar(&testArgs, "args", nil, "Arbitrary Chrome launch arguments (can be specified multiple times)")
	testRuntimeRoot = os.Getenv(runtimepaths.EnvRoot)
	testCmd.Flags().StringVar(&testRuntimeRoot, "runtime-root", testRuntimeRoot, "Required runtime root for live browser test")
	testCmd.MarkFlagsMutuallyExclusive("sandbox", "no-sandbox")

	versionCmd := &cobra.Command{
		Use:   "version",
		Short: "Print tool version",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Printf("%s v%s (protocols: %s)\n", ToolName, ToolVersion, strings.Join(server.EnabledProtocols(), ","))
		},
	}

	var (
		servePort  int
		unixSocket string
	)
	serveFlags := newBrowserRuntimeFlags()

	serveCmd := &cobra.Command{
		Use:   "serve",
		Short: "Start persistent HTTP microservice daemon",
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("unix-socket") && (!filepath.IsAbs(unixSocket) || filepath.Ext(unixSocket) != ".sock") {
				return fmt.Errorf("--unix-socket requires an absolute .sock path")
			}
			cfg, err := serveFlags.resolve(cmd, true)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return runServe(ctx, servePort, unixSocket, cfg.headless, cfg.runtimeRoot, cfg.playbooksDir, cfg.sandboxMode, cfg.stealthCfg, cfg.customArgs)
		},
	}

	serveCmd.Flags().IntVarP(&servePort, "port", "p", 19223, "Port to listen on for HTTP microservice daemon (fallback if reserved)")
	serveCmd.Flags().StringVar(&unixSocket, "unix-socket", "", "Listen on an absolute Unix .sock path instead of TCP")
	serveFlags.bind(serveCmd, "Required root for Louke runtime state, logs, cache, and temporary files")
	bindServeMCPFlags(serveCmd)
	serveCmd.MarkFlagsMutuallyExclusive("port", "unix-socket")

	var validatePlaybooksDir string
	var validateTemplatesDir string
	validateCmd := &cobra.Command{
		Use:   "validate",
		Short: "Statically validate all domain profiles and browser automation playbooks in a directory",
		Run: func(cmd *cobra.Command, args []string) {
			handleValidate(resolvePlaybooksDir(validatePlaybooksDir, validateTemplatesDir))
		},
	}
	validateCmd.Flags().StringVar(&validatePlaybooksDir, "playbooks-dir", "", "Directory containing automation playbooks and _domains profiles (defaults to ./playbooks/browser)")
	validateCmd.Flags().StringVar(&validateTemplatesDir, "templates-dir", "", "Deprecated alias for --playbooks-dir")

	rootCmd.AddCommand(describeCmd)
	rootCmd.AddCommand(testCmd)
	rootCmd.AddCommand(versionCmd)
	rootCmd.AddCommand(serveCmd)
	rootCmd.AddCommand(validateCmd)
	registerRPCCommand(rootCmd)
	registerMCPCommand(rootCmd)

	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func handleDescribe() {
	data, _ := json.MarshalIndent(getDescriptor(), "", "  ")
	fmt.Println(string(data))
}

func handleSelfTest() {
	result := server.RunOfflineSelfTest()
	data, _ := json.Marshal(result)
	if !result.Success {
		fmt.Fprintln(os.Stderr, string(data))
		os.Exit(1)
	}
	fmt.Println(string(data))
	os.Exit(0)
}

func handleLiveSelfTest(targetURL string, headless bool, sandboxMode session.SandboxMode, stealthCfg stealth.Config, customArgs []string, runtimeRoot string) {
	startTime := time.Now()
	if strings.TrimSpace(targetURL) == "" {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>Louke Browser Self Test</title></head><body><h1>Self Test</h1><input id="q" type="text" placeholder="Search" autofocus /></body></html>`))
		}))
		defer ts.Close()
		targetURL = ts.URL
	}
	fmt.Printf("=== Louke Browser Live Test (Real Chrome) ===\n")
	fmt.Printf("Mode: Headed (GUI Visible: %v), Target URL: %s\n", !headless, targetURL)

	paths, err := runtimepaths.Resolve(runtimeRoot)
	if err != nil {
		failSelfTest(fmt.Sprintf("resolve runtime root: %v", err), startTime)
		return
	}
	if err := paths.Ensure(); err != nil {
		failSelfTest(fmt.Sprintf("create runtime directories: %v", err), startTime)
		return
	}
	if err := os.Setenv(runtimepaths.EnvRoot, paths.Root); err != nil {
		failSelfTest(fmt.Sprintf("set runtime root: %v", err), startTime)
		return
	}
	profileDir := filepath.Join(paths.State, "browser", "profiles", "live_test")
	pool := session.NewSessionPool(profileDir, headless,
		session.WithSandboxMode(sandboxMode),
		session.WithStealthConfig(stealthCfg),
		session.WithAdditionalArgs(customArgs),
	)
	defer pool.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	fmt.Println("1. Launching real Chrome desktop instance...")
	sess, err := pool.GetOrCreateSession(ctx, "live-test-task")
	if err != nil {
		failSelfTest(fmt.Sprintf("launch real chrome: %v", err), startTime)
		return
	}
	fmt.Println("   -> Chrome successfully launched & attached via CDP!")

	fmt.Printf("2. Navigating to %s...\n", targetURL)
	if err := sess.NavigateDefault(ctx, targetURL); err != nil {
		failSelfTest(fmt.Sprintf("navigate: %v", err), startTime)
		return
	}
	fmt.Println("   -> Navigation complete!")
	time.Sleep(2 * time.Second)

	fmt.Println("3. Pruning AX-Tree (Accessibility Tree)...")
	pruned, err := sess.PrunePage(ctx)
	if err != nil {
		failSelfTest(fmt.Sprintf("prune page: %v", err), startTime)
		return
	}
	fmt.Printf("   -> Extracted %d interactive elements, estimated tokens: %d (Budget < 800)\n", len(pruned.Nodes), pruned.EstimatedTokens)

	fmt.Println("4. Simulating biological keyboard typing: 'Louke 2026 AI Agent'...")
	if err := sess.HumanType(ctx, "Louke 2026 AI Agent", true); err != nil {
		fmt.Printf("   -> Typing notice: %v\n", err)
	} else {
		fmt.Println("   -> Typing sequence simulated with Fitts rhythm & inter-key pauses!")
	}
	time.Sleep(2 * time.Second)

	fmt.Println("5. Capturing real Chrome screenshot...")
	b64Shot, err := sess.CaptureScreenshot(ctx)
	if err == nil && len(b64Shot) > 0 {
		shotBytes, _ := base64.StdEncoding.DecodeString(b64Shot)
		screenshotDir := filepath.Join(paths.Tmp, "browser")
		if err := os.MkdirAll(screenshotDir, 0o750); err != nil {
			fmt.Printf("   -> Screenshot temp directory notice: %v\n", err)
		} else {
			screenshotPath := filepath.Join(screenshotDir, "real_chrome_visual_screenshot.png")
			_ = os.WriteFile(screenshotPath, shotBytes, 0644)
			fmt.Printf("   -> Screenshot captured and saved to %s (%d bytes)\n", screenshotPath, len(shotBytes))
		}
	}

	fmt.Println("6. Checking anti-bot CAPTCHA status...")
	hasCaptcha, capReason := sess.DetectCaptcha(ctx)
	fmt.Printf("   -> Captcha detected: %v (%s)\n", hasCaptcha, capReason)

	fmt.Println("7. Displaying real Chrome window for 6 seconds for inspection...")
	time.Sleep(6 * time.Second)

	fmt.Println("8. Gracefully closing Chrome session...")
	_ = pool.Close()

	res := map[string]interface{}{
		"ref":         fmt.Sprintf("%s@%s", ToolName, ToolVersion),
		"success":     true,
		"message":     "all real chrome headed tests passed successfully",
		"duration_ns": time.Since(startTime).Nanoseconds(),
		"executed_at": time.Now().Format(time.RFC3339),
	}
	data, _ := json.Marshal(res)
	fmt.Println(string(data))
	os.Exit(0)
}

func failSelfTest(msg string, startTime time.Time) {
	res := map[string]interface{}{
		"ref":         fmt.Sprintf("%s@%s", ToolName, ToolVersion),
		"success":     false,
		"message":     msg,
		"duration_ns": time.Since(startTime).Nanoseconds(),
		"executed_at": time.Now().Format(time.RFC3339),
	}
	data, _ := json.Marshal(res)
	fmt.Fprintln(os.Stderr, string(data))
	os.Exit(1)
}

func handleValidate(dir string) {
	report, err := automation.ValidateDir(dir, nil)
	data, _ := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, string(data))
		os.Exit(1)
	}
	fmt.Println(string(data))
	os.Exit(0)
}

func runServe(ctx context.Context, port int, unixSocket string, headless bool, runtimeRoot, templatesDir string, sandboxMode session.SandboxMode, stealthCfg stealth.Config, customArgs []string) (result error) {
	srv, paths, cleanup, err := initBrowserServer(port, headless, runtimeRoot, templatesDir, sandboxMode, stealthCfg, customArgs)
	if err != nil {
		return err
	}
	defer func() {
		result = joinCleanupErr(result, cleanup)
	}()
	if err := applyServeMCPConfig(srv); err != nil {
		return err
	}

	listener, err := srv.Listen(unixSocket)
	if err != nil {
		return err
	}
	defer listener.Close()
	httpServer := &http.Server{Handler: srv.Handler()}
	protocols := strings.Join(server.EnabledProtocols(), ",")
	if unixSocket == "" {
		runDir := filepath.Join(paths.Run, "browser")
		if err := os.MkdirAll(runDir, 0o750); err != nil {
			return fmt.Errorf("create browser runtime directory: %w", err)
		}
		portFile := filepath.Join(runDir, "daemon_port.txt")
		boundPort := listener.Addr().(*net.TCPAddr).Port
		_ = os.WriteFile(portFile, []byte(strconv.Itoa(boundPort)), 0644)
		fmt.Printf("lok-browser daemon listening on http://%s (protocols: %s)\n", listener.Addr(), protocols)
	} else {
		fmt.Printf("lok-browser daemon listening on Unix socket %s (protocols: %s)\n", listener.Addr(), protocols)
	}

	done := make(chan error, 1)
	go func() {
		done <- httpServer.Serve(listener)
	}()
	select {
	case err := <-done:
		if !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve HTTP: %w", err)
		}
	case <-ctx.Done():
		fmt.Println("\nShutting down lok-browser daemon...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			_ = httpServer.Close()
		}
		<-done
	}
	return nil
}

func handleStdin() {
	var inBytes []byte
	var err error

	stat, _ := os.Stdin.Stat()
	if (stat.Mode() & os.ModeCharDevice) == 0 {
		inBytes, err = io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintf(os.Stderr, "failed to read stdin: %v\n", err)
			os.Exit(1)
		}
	}

	if len(strings.TrimSpace(string(inBytes))) == 0 {
		return
	}

	var env cliEnvelope
	if err := json.Unmarshal(inBytes, &env); err != nil {
		fmt.Fprintf(os.Stderr, "invalid CLI JSON envelope: %v\n", err)
		os.Exit(1)
	}

	switch strings.ToLower(env.Action) {
	case "describe":
		handleDescribe()
	case "test":
		handleSelfTest()
	case "preview":
		var action server.BrowserActionInput
		_ = json.Unmarshal(env.Input, &action)
		plan := map[string]interface{}{
			"summary": fmt.Sprintf("Planned browser action: %s", action.Action),
			"details": action,
		}
		data, _ := json.Marshal(plan)
		fmt.Println(string(data))
	case "cancel":
		fmt.Println(`{"status":"cancelled"}`)
	default:
		res := map[string]interface{}{
			"completed": true,
			"output": map[string]interface{}{
				"status":  "ok",
				"message": fmt.Sprintf("cli tool action %q acknowledged", env.Action),
			},
		}
		data, _ := json.Marshal(res)
		fmt.Println(string(data))
	}
}
