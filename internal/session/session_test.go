package session

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFindBrowserExecutable(t *testing.T) {
	path, err := FindBrowserExecutable()
	if err != nil {
		t.Fatalf("expected to find at least one installed browser: %v", err)
	}
	if path == "" {
		t.Fatalf("expected non-empty browser path")
	}
	t.Logf("Found browser: %s", path)
}

func TestGetFreePort(t *testing.T) {
	port, err := GetFreePort()
	if err != nil {
		t.Fatalf("failed to find free port: %v", err)
	}
	if port <= 1024 || port > 65535 {
		t.Fatalf("free port out of range: %d", port)
	}
}

func TestLaunchRealChrome(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	inst, err := LaunchBrowser(ctx, BrowserConfig{
		Headless:    true,
		UserDataDir: t.TempDir(),
	})
	if err != nil {
		if strings.Contains(err.Error(), "forbidden by its access permissions") {
			t.Skipf("skipping real Chrome launch: loopback network access forbidden in sandbox: %v", err)
		}
		t.Fatalf("failed to launch real Chrome: %v", err)
	}
	defer inst.Close()

	reuseConfig := BrowserConfig{
		ExecutablePath: filepath.Join(inst.UserDataDir, "missing-browser"),
		UserDataDir:    inst.UserDataDir,
	}
	for range 2 {
		reused, err := LaunchBrowser(ctx, reuseConfig)
		if err != nil {
			t.Fatalf("reuse Chrome for the same profile: %v", err)
		}
		if reused.Cmd != nil || reused.WSURL != inst.WSURL {
			t.Errorf("expected a connection to the original Chrome, got %q", reused.WSURL)
		}
		if err := reused.Close(); err != nil {
			t.Fatalf("detach from Chrome: %v", err)
		}
	}
}
