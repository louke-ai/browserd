package session

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProfileLaunchFailureCanRetry(t *testing.T) {
	root := t.TempDir()
	pool := NewSessionPool(filepath.Join(root, "default"), true, WithNamedProfilesDir(root))
	defer pool.Close()
	failed := errors.New("test launch failure")
	var attempts int
	pool.launchBrowser = func(_ context.Context, cfg BrowserConfig) (*BrowserInstance, error) {
		attempts++
		if filepath.Base(cfg.UserDataDir) != "work" {
			return nil, fmt.Errorf("unexpected profile directory %q", cfg.UserDataDir)
		}
		return nil, failed
	}
	for range 2 {
		if _, err := pool.GetOrCreateProfileSession(t.Context(), "task", "work"); !errors.Is(err, failed) {
			t.Fatalf("expected startup failure, got %v", err)
		}
	}
	if attempts != 2 {
		t.Fatalf("got %d startup attempts, want 2", attempts)
	}
	if _, err := pool.LookupSession("task", "personal"); !errors.Is(err, ErrSessionMissing) {
		t.Fatalf("failed launch must leave the task unbound: %v", err)
	}
}

func TestProfileDirectoryAliasSharesProcess(t *testing.T) {
	root := t.TempDir()
	physical := filepath.Join(root, "work")
	if err := os.Mkdir(physical, 0755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(physical, alias); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		// Case-insensitive Windows volumes give us another alias without symlink privileges.
		alias = filepath.Join(root, "WORK")
		if _, err := os.Stat(alias); err != nil {
			t.Skipf("directory aliases unavailable: %v", err)
		}
	}
	pool := NewSessionPool(alias, true, WithNamedProfilesDir(root))
	defer pool.Close()
	instance := &BrowserInstance{exited: make(chan struct{})}
	defer close(instance.exited)
	launches := 0
	pool.launchBrowser = func(_ context.Context, _ BrowserConfig) (*BrowserInstance, error) {
		launches++
		return instance, nil
	}
	for _, name := range []string{DefaultProfile, "work"} {
		got, err := pool.browserForProfile(name)
		if got != instance || err != nil {
			t.Fatalf("profile %s: got %p, %v", name, got, err)
		}
	}
	if launches != 1 {
		t.Fatalf("aliases launched Chrome %d times, want 1", launches)
	}
}

func TestDifferentProfilesCanStartInParallel(t *testing.T) {
	root := t.TempDir()
	pool := NewSessionPool(filepath.Join(root, "default"), true, WithNamedProfilesDir(root))
	defer pool.Close()
	started := make(chan string, 2)
	failed := errors.New("test launch stopped")
	release := make(chan struct{})
	pool.launchBrowser = func(ctx context.Context, cfg BrowserConfig) (*BrowserInstance, error) {
		started <- filepath.Base(cfg.UserDataDir)
		select {
		case <-release:
			return nil, failed
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	results := make(chan error, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, name := range []string{"work", "personal"} {
		go func() {
			_, err := pool.GetOrCreateProfileSession(ctx, name, name)
			results <- err
		}()
	}
	dirs := make(map[string]bool)
	for range 2 {
		select {
		case dir := <-started:
			dirs[dir] = true
		case <-ctx.Done():
			t.Fatal("different profiles did not start in parallel")
		}
	}
	if !dirs["work"] || !dirs["personal"] {
		t.Fatalf("unexpected launch directories: %v", dirs)
	}
	close(release)
	for range 2 {
		if err := <-results; !errors.Is(err, failed) {
			t.Fatalf("unexpected launch result: %v", err)
		}
	}
}

func TestRealChromeProfileReuse(t *testing.T) {
	if _, err := FindBrowserExecutable(); err != nil {
		t.Skip(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("loopback HTTP unavailable: %v", err)
	}
	site := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/seed" {
			http.SetCookie(w, &http.Cookie{Name: "louke", Value: "work", Path: "/", MaxAge: 3600})
			fmt.Fprint(w, `<button>seeded</button><script>localStorage.setItem("louke", "work")</script>`)
			return
		}
		cookie := "missing"
		if stored, err := r.Cookie("louke"); err == nil && stored.Value == "work" {
			cookie = "work"
		}
		fmt.Fprintf(w, `<button id="result"></button><script>document.querySelector("#result").textContent = "%s/" + (localStorage.getItem("louke") || "missing")</script>`, cookie)
	})}
	go site.Serve(listener)
	defer site.Close()
	siteURL := "http://" + listener.Addr().String()

	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	root := t.TempDir()
	named := filepath.Join(root, "chrome", "profile")
	defaultDir := filepath.Join(named, DefaultProfile)
	pool := NewSessionPool(defaultDir, true, WithNamedProfilesDir(named))
	defer pool.Close()
	launchEntered := make(chan struct{})
	allowLaunch := make(chan struct{})
	defer func() {
		select {
		case <-allowLaunch:
		default:
			close(allowLaunch)
		}
	}()
	var launches atomic.Int32
	pool.launchBrowser = func(ctx context.Context, cfg BrowserConfig) (*BrowserInstance, error) {
		if launches.Add(1) == 1 {
			close(launchEntered)
			select {
			case <-allowLaunch:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return LaunchBrowser(ctx, cfg)
	}
	get := func(pool *SessionPool, task, profile string) *Session {
		t.Helper()
		sess, err := pool.GetOrCreateProfileSession(ctx, task, profile)
		if err != nil {
			if strings.Contains(err.Error(), "forbidden by its access permissions") {
				t.Skipf("Chrome debugging loopback unavailable: %v", err)
			}
			t.Fatal(err)
		}
		return sess
	}
	type result struct {
		session *Session
		err     error
	}
	firstCtx, cancelFirst := context.WithCancel(ctx)
	defer cancelFirst()
	first := make(chan error, 1)
	go func() {
		_, err := pool.GetOrCreateProfileSession(firstCtx, "first", "work")
		first <- err
	}()
	select {
	case <-launchEntered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	second := make(chan result, 1)
	go func() {
		sess, err := pool.GetOrCreateProfileSession(ctx, "second", "work")
		second <- result{sess, err}
	}()
	cancelFirst()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled first caller returned %v", err)
	}
	close(allowLaunch)
	secondResult := <-second
	if secondResult.err != nil {
		if strings.Contains(secondResult.err.Error(), "forbidden by its access permissions") {
			t.Skipf("Chrome debugging loopback unavailable: %v", secondResult.err)
		}
		t.Fatal(secondResult.err)
	}
	one, two := get(pool, "first", ""), secondResult.session
	if launches.Load() != 1 || one == two {
		t.Fatalf("two work tasks: got %d launches and sessions %p/%p", launches.Load(), one, two)
	}
	if _, err := pool.GetOrCreateProfileSession(ctx, "first", "personal"); !errors.Is(err, ErrProfileConflict) {
		t.Fatalf("execute profile change returned %v", err)
	}
	if _, err := pool.LookupSession("first", "personal"); !errors.Is(err, ErrProfileConflict) {
		t.Fatalf("verify profile change returned %v", err)
	}

	checkState := func(sess *Session, path, want string) {
		t.Helper()
		if err := sess.NavigateDefault(ctx, siteURL+path); err != nil {
			t.Fatal(err)
		}
		pruned, err := sess.PrunePage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(pruned.FormattedText, want) {
			t.Fatalf("profile state %q missing in %q", want, pruned.FormattedText)
		}
	}
	checkState(one, "/seed", "seeded")
	checkState(two, "/state", "work/work")
	pruned, err := one.PrunePage(ctx)
	if err != nil || !strings.Contains(pruned.FormattedText, "seeded") {
		t.Fatalf("second task changed the first tab: %v, %+v", err, pruned)
	}
	checkState(get(pool, "third", "personal"), "/state", "missing/missing")
	defaultSession := get(pool, "legacy", "")
	if got := get(pool, "legacy", DefaultProfile); got != defaultSession {
		t.Fatal("explicit default did not return the legacy task")
	}
	if _, err := os.Stat(filepath.Join(defaultDir, "Local State")); err != nil {
		t.Fatalf("Chrome did not use the configured default directory: %v", err)
	}

	if launches.Load() != 3 {
		t.Fatalf("work, personal and default directories made %d launches, want 3", launches.Load())
	}
	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := NewSessionPool(defaultDir, true, WithNamedProfilesDir(named))
	defer restarted.Close()
	checkState(get(restarted, "after-restart", "work"), "/state", "work/work")
}
