package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"browserd/internal/server"
)

var binPath string

func TestMain(m *testing.M) {
	// Build lok-browser binary for end-to-end testing
	tmpDir, err := os.MkdirTemp("", "louke_browser_e2e_*")
	if err != nil {
		os.Exit(1)
	}
	defer os.RemoveAll(tmpDir)

	binPath = filepath.Join(tmpDir, "lok-browser.exe")
	buildCmd := exec.Command("go", "build", "-o", binPath, "./cmd/browserd")
	buildCmd.Env = append(os.Environ(), "GOPROXY=off")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		println("build failed:", string(out))
		os.Exit(1)
	}

	code := m.Run()
	os.Exit(code)
}

func TestCLIDescribeSubcommand(t *testing.T) {
	cmd := exec.Command(binPath, "describe")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("describe failed: %v, out: %s", err, string(out))
	}

	var desc map[string]interface{}
	if err := json.Unmarshal(out, &desc); err != nil {
		t.Fatalf("invalid json descriptor: %v, out: %s", err, string(out))
	}

	if desc["name"] != "lok-browser" {
		t.Fatalf("expected name 'lok-browser', got %v", desc["name"])
	}
	if desc["version"] != "2.0.0" {
		t.Fatalf("expected version '2.0.0', got %v", desc["version"])
	}
}

func TestCLISelfTestSubcommand(t *testing.T) {
	cmd := exec.Command(binPath, "test")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("test failed: %v, out: %s", err, string(out))
	}

	var res server.OfflineSelfTestResult
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("invalid json self-test response: %v, out: %s", err, string(out))
	}

	want := server.RunOfflineSelfTest()
	if !res.Success || res.Ref != want.Ref || res.Message != want.Message || res.ExecutedAt == "" {
		t.Fatalf("unexpected CLI self-test result: %+v", res)
	}
}

func TestCLITestSandboxFlags(t *testing.T) {
	// 1. Explicit --sandbox should succeed on self-test
	cmdSandbox := exec.Command(binPath, "test", "--sandbox")
	if out, err := cmdSandbox.CombinedOutput(); err != nil {
		t.Fatalf("test --sandbox failed: %v, out: %s", err, string(out))
	}

	// 2. Explicit --no-sandbox should succeed on self-test
	cmdNoSandbox := exec.Command(binPath, "test", "--no-sandbox")
	if out, err := cmdNoSandbox.CombinedOutput(); err != nil {
		t.Fatalf("test --no-sandbox failed: %v, out: %s", err, string(out))
	}

	// 3. Mutually exclusive --sandbox and --no-sandbox must fail
	cmdExclusive := exec.Command(binPath, "test", "--sandbox", "--no-sandbox")
	out, err := cmdExclusive.CombinedOutput()
	if err == nil {
		t.Fatalf("expected error when passing both --sandbox and --no-sandbox, got success: %s", string(out))
	}
	if !strings.Contains(string(out), "cannot both be set") && !strings.Contains(string(out), "sandbox") {
		t.Fatalf("expected mutual exclusion error message, got: %s", string(out))
	}
}

func TestCLITestArgsFlag(t *testing.T) {
	// Test passing custom arguments to test command
	cmdArgs := exec.Command(binPath, "test", "--args=--disable-gpu", "--args=--window-size=1920,1080")
	out, err := cmdArgs.CombinedOutput()
	if err != nil {
		t.Fatalf("test with --args failed: %v, out: %s", err, string(out))
	}

	var res map[string]interface{}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("invalid json self-test response: %v, out: %s", err, string(out))
	}
	if success, ok := res["success"].(bool); !ok || !success {
		t.Fatalf("expected self-test success=true with --args, got %v", res["success"])
	}
}

func TestCLISubcommandHelpFlags(t *testing.T) {
	// Verify 'test --help' shows sandbox and args flags
	cmdTestHelp := exec.Command(binPath, "test", "--help")
	outTest, err := cmdTestHelp.CombinedOutput()
	if err != nil {
		t.Fatalf("test --help failed: %v, out: %s", err, string(outTest))
	}
	strTest := string(outTest)
	if !strings.Contains(strTest, "--sandbox") || !strings.Contains(strTest, "--no-sandbox") || !strings.Contains(strTest, "--args") {
		t.Fatalf("test --help output missing flags: %s", strTest)
	}

	// Verify 'serve --help' shows sandbox and args flags
	cmdServeHelp := exec.Command(binPath, "serve", "--help")
	outServe, err := cmdServeHelp.CombinedOutput()
	if err != nil {
		t.Fatalf("serve --help failed: %v, out: %s", err, string(outServe))
	}
	strServe := string(outServe)
	if !strings.Contains(strServe, "--sandbox") || !strings.Contains(strServe, "--no-sandbox") || !strings.Contains(strServe, "--args") || !strings.Contains(strServe, "--unix-socket") {
		t.Fatalf("serve --help output missing flags: %s", strServe)
	}
}

func TestCLIRejectsInvalidUnixSocketOptions(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "browser.sock")
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"empty", []string{"--unix-socket="}, "absolute .sock path"},
		{"relative", []string{"--unix-socket", "browser.sock"}, "absolute .sock path"},
		{"extension", []string{"--unix-socket", filepath.Join(dir, "browser.txt")}, "absolute .sock path"},
		{"port conflict", []string{"-p", "19223", "--unix-socket", socket}, "none of the others can be"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			args := append([]string{"serve", "--runtime-root", dir}, tc.args...)
			out, err := exec.CommandContext(ctx, binPath, args...).CombinedOutput()
			if err == nil || !strings.Contains(string(out), tc.want) {
				t.Fatalf("expected error containing %q, got %v, output: %s", tc.want, err, out)
			}
		})
	}
}

func TestCLICobraHelp(t *testing.T) {
	cmd := exec.Command(binPath, "--help")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("--help failed: %v, out: %s", err, string(out))
	}

	output := string(out)
	if !strings.Contains(output, "describe") || !strings.Contains(output, "serve") || !strings.Contains(output, "test") {
		t.Fatalf("help output missing subcommands: %s", output)
	}
}

func TestCLIStdinEnvelope(t *testing.T) {
	envelope := `{"action":"describe"}`
	cmd := exec.Command(binPath)
	cmd.Stdin = bytes.NewBufferString(envelope)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("stdin describe failed: %v, out: %s", err, string(out))
	}

	var desc map[string]interface{}
	if err := json.Unmarshal(out, &desc); err != nil {
		t.Fatalf("invalid json descriptor from stdin: %v, out: %s", err, string(out))
	}
	if desc["name"] != "lok-browser" {
		t.Fatalf("expected name 'lok-browser', got %v", desc["name"])
	}
}
