package session

import (
	"testing"
)

func TestIsProcessElevated(t *testing.T) {
	isElevated := IsProcessElevated()
	t.Logf("IsProcessElevated() = %v", isElevated)
}

func containsArg(args []string, target string) bool {
	for _, a := range args {
		if a == target {
			return true
		}
	}
	return false
}

func TestBuildBrowserArgs_SandboxDisabled(t *testing.T) {
	cfg := BrowserConfig{
		SandboxMode: SandboxDisabled,
	}
	args := BuildBrowserArgs(cfg, 19222, "C:\\test\\data")
	if !containsArg(args, "--no-sandbox") {
		t.Fatalf("expected --no-sandbox to be injected when SandboxMode=SandboxDisabled, got %v", args)
	}
}

func TestBuildBrowserArgs_SandboxEnabled(t *testing.T) {
	cfg := BrowserConfig{
		SandboxMode:    SandboxEnabled,
		AdditionalArgs: []string{"--no-sandbox", "--disable-gpu"},
	}
	args := BuildBrowserArgs(cfg, 19222, "C:\\test\\data")
	if containsArg(args, "--no-sandbox") {
		t.Fatalf("expected --no-sandbox to be suppressed when SandboxMode=SandboxEnabled, got %v", args)
	}
	if !containsArg(args, "--disable-gpu") {
		t.Fatalf("expected other additional args to be preserved, got %v", args)
	}
}

func TestBuildBrowserArgs_SandboxAuto(t *testing.T) {
	cfg := BrowserConfig{
		SandboxMode: SandboxAuto,
	}
	args := BuildBrowserArgs(cfg, 19222, "C:\\test\\data")
	if !containsArg(args, "--no-sandbox") {
		t.Fatalf("expected --no-sandbox by default in auto mode on Windows automation, got %v", args)
	}
}

func TestBuildBrowserArgs_AdditionalArgs(t *testing.T) {
	cfg := BrowserConfig{
		SandboxMode:    SandboxAuto,
		AdditionalArgs: []string{"--disable-gpu", "--window-size=1920,1080", "--incognito"},
	}
	args := BuildBrowserArgs(cfg, 19222, "C:\\test\\data")

	for _, expected := range []string{"--disable-gpu", "--window-size=1920,1080", "--incognito"} {
		if !containsArg(args, expected) {
			t.Fatalf("expected argument %q in args, got %v", expected, args)
		}
	}

	if len(args) == 0 || args[len(args)-1] != "about:blank" {
		t.Fatalf("expected about:blank at the end of args, got %v", args)
	}
}

func TestBuildBrowserArgs_DeduplicateNoSandbox(t *testing.T) {
	cfg := BrowserConfig{
		SandboxMode:    SandboxDisabled,
		AdditionalArgs: []string{"--no-sandbox"},
	}
	args := BuildBrowserArgs(cfg, 19222, "C:\\test\\data")

	count := 0
	for _, a := range args {
		if a == "--no-sandbox" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected exactly one --no-sandbox argument, got %d in %v", count, args)
	}
}

func TestSessionPoolOptions(t *testing.T) {
	pool := NewSessionPool("C:\\test\\data", true,
		WithSandboxMode(SandboxDisabled),
		WithAdditionalArgs([]string{"--custom-flag"}),
	)
	if pool.sandboxMode != SandboxDisabled {
		t.Fatalf("expected sandboxMode=SandboxDisabled, got %v", pool.sandboxMode)
	}
	if len(pool.additionalArgs) != 1 || pool.additionalArgs[0] != "--custom-flag" {
		t.Fatalf("expected additionalArgs=[--custom-flag], got %v", pool.additionalArgs)
	}
}