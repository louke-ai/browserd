package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"browserd/internal/server"
	"browserd/internal/session"
	"browserd/internal/stealth"
)

func TestServeUnixSocket(t *testing.T) {
	dir := t.TempDir()
	socketDir := socketTestDir(t)
	socket := filepath.Join(socketDir, "browser.sock")
	// Probe the runtime because some test hosts do not support Unix sockets.
	probe, err := net.Listen("unix", filepath.Join(socketDir, "probe.sock"))
	if err != nil {
		t.Skipf("Unix sockets unavailable: %v", err)
	}
	probe.Close()
	tcpProbe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tcpAddr := tcpProbe.Addr().(*net.TCPAddr)
	tcpProbe.Close()
	stop := startTestDaemon(t, dir, socket, tcpAddr.Port)

	dialer := &net.Dialer{}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socket)
		},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: time.Second}
	checkDaemonJSON(t, client, "http://localhost/health", "status", "ok")
	checkDaemonJSON(t, client, "http://localhost/describe", "name", ToolName)
	checkDaemonSelfTest(t, client, "http://localhost")
	tcpProbe, err = net.ListenTCP("tcp", tcpAddr)
	if err != nil {
		t.Fatalf("Unix mode occupied TCP address %s: %v", tcpAddr, err)
	}
	tcpProbe.Close()
	if _, err := os.Stat(filepath.Join(dir, "run", "browser", "daemon_port.txt")); !os.IsNotExist(err) {
		t.Fatalf("Unix mode produced TCP port metadata: %v", err)
	}
	stop()
	if _, err := os.Lstat(socket); !os.IsNotExist(err) {
		t.Fatalf("socket still exists after shutdown: %v", err)
	}
}

func TestServeUnixSocketBindFailure(t *testing.T) {
	dir := t.TempDir()
	socketDir := socketTestDir(t)
	occupied := filepath.Join(socketDir, "occupied.sock")
	if err := os.WriteFile(occupied, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(occupied) })
	for _, path := range []string{occupied, filepath.Join(socketDir, "missing", "browser.sock")} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := runServe(ctx, 0, path, true, dir, filepath.Join(dir, "templates"), session.SandboxAuto, stealth.DefaultConfig(), nil)
		cancel()
		if err == nil || !strings.Contains(err.Error(), "bind Unix socket "+strconv.Quote(path)) {
			t.Fatalf("expected a bind error for %q, got %v", path, err)
		}
	}
	if content, err := os.ReadFile(occupied); err != nil || string(content) != "keep" {
		t.Fatalf("existing file changed: content=%q err=%v", content, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "run", "browser", "daemon_port.txt")); !os.IsNotExist(err) {
		t.Fatalf("failed bind produced TCP port metadata: %v", err)
	}
}

func TestServeTCPPublishesBoundPort(t *testing.T) {
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("loopback TCP unavailable: %v", err)
	}
	defer probe.Close()
	conn, err := net.DialTimeout("tcp", probe.Addr().String(), 500*time.Millisecond)
	if err != nil {
		t.Skipf("loopback TCP dial unavailable: %v", err)
	}
	conn.Close()
	probe.Close()

	dir := t.TempDir()
	startTestDaemon(t, dir, "", 0)
	portFile := filepath.Join(dir, "run", "browser", "daemon_port.txt")
	var port string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		content, err := os.ReadFile(portFile)
		if err == nil {
			if n, err := strconv.Atoi(string(content)); err == nil && n > 0 {
				port = string(content)
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if port == "" {
		t.Fatal("expected nonzero bound TCP port in daemon_port.txt")
	}
	checkDaemonSelfTest(t, &http.Client{Timeout: time.Second}, "http://127.0.0.1:"+port)
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", port))
	if err == nil {
		listener.Close()
		t.Fatalf("published TCP port %s is not bound by the daemon", port)
	}
}

func checkDaemonSelfTest(t *testing.T, client *http.Client, baseURL string) {
	t.Helper()
	resp, err := client.Post(baseURL+"/test", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var result server.OfflineSelfTestResult
	err = json.NewDecoder(resp.Body).Decode(&result)
	want := server.RunOfflineSelfTest()
	if resp.StatusCode != http.StatusOK || err != nil || !result.Success ||
		result.Ref != want.Ref || result.Message != want.Message || result.ExecutedAt == "" {
		t.Fatalf("POST /test: status=%d, result=%+v, err=%v", resp.StatusCode, result, err)
	}
}

func socketTestDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if runtime.GOOS != "windows" || len(filepath.Join(dir, "browser.sock")) < 100 {
		return dir
	}
	// The Windows sandbox temp root can exceed the AF_UNIX address limit.
	dir, err := os.MkdirTemp(".", "sock-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Remove(dir); err != nil {
			t.Error(err)
		}
	})
	dir, err = filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func startTestDaemon(t *testing.T, dir, socket string, port int) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var err error
	go func() {
		err = runServe(ctx, port, socket, true, dir, filepath.Join(dir, "templates"), session.SandboxAuto, stealth.DefaultConfig(), nil)
		close(done)
	}()
	stop := func() {
		cancel()
		select {
		case <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(6 * time.Second):
			t.Error("daemon shutdown timed out")
		}
	}
	t.Cleanup(stop)
	return stop
}

func checkDaemonJSON(t *testing.T, client *http.Client, url, key, want string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; {
		resp, err := client.Get(url)
		if err != nil {
			if time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var body map[string]any
		err = json.NewDecoder(resp.Body).Decode(&body)
		if resp.StatusCode != http.StatusOK || err != nil || body[key] != want {
			t.Fatalf("GET %s: status=%d body=%v err=%v", url, resp.StatusCode, body, err)
		}
		return
	}
}
