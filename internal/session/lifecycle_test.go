package session

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDialogBeforeUnloadDefaultAccept(t *testing.T) {
	defaultPolicy := DialogPolicy{Mode: "dismiss"}
	if !shouldAcceptDialog("beforeunload", defaultPolicy) {
		t.Fatalf("expected beforeunload to default to accept=true so tabs can close cleanly")
	}
	if shouldAcceptDialog("alert", defaultPolicy) {
		t.Fatalf("expected alert to remain dismiss by default")
	}
	if shouldAcceptDialog("confirm", defaultPolicy) {
		t.Fatalf("expected confirm to remain dismiss by default")
	}
	blocked := DialogPolicy{Mode: "dismiss", BlockBeforeUnload: true}
	if shouldAcceptDialog("beforeunload", blocked) {
		t.Fatalf("expected explicit BlockBeforeUnload=true to return accept=false")
	}
	accepted := DialogPolicy{Mode: "accept"}
	if !shouldAcceptDialog("confirm", accepted) {
		t.Fatalf("expected Mode=accept to accept confirm dialogs")
	}
}

func newFakeBrowserInstance() (*BrowserInstance, *atomic.Int32) {
	exited := make(chan struct{})
	bi := &BrowserInstance{exited: exited}
	// Make Close() mark the fake browser exited immediately without needing a real OS process.
	var closed atomic.Int32
	bi.closeOnce.Do(func() {}) // reset below
	bi = &BrowserInstance{
		exited: exited,
	}
	// Override by attaching a stub? No — bi.Close() checks bi.running() then tries Dial(WSURL)
	// and falls back to bi.terminate(). Instead, for unit tests with fake BrowserInstance,
	// we can watch close via closeSession/CloseProfile or give it a pre-closed exited chan when done.
	// Wait: let's test BrowserInstance.Close() safely by using attached=nil and checking state!
	_ = closed
	return bi, &closed
}

func newTestPoolWithFakes(t *testing.T, opts ...PoolOption) (*SessionPool, *time.Time, *sync.Mutex, *[]string, *atomic.Int32) {
	t.Helper()
	root := t.TempDir()
	baseOpts := []PoolOption{
		WithNamedProfilesDir(root),
		WithReapInterval(time.Hour), // Drive ReapOnce deterministically in tests.
	}
	baseOpts = append(baseOpts, opts...)
	pool := NewSessionPool(filepath.Join(root, "default"), true, baseOpts...)

	var clockMu sync.Mutex
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	pool.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	var closedTasks []string
	var closeMu sync.Mutex
	pool.closeSession = func(_ context.Context, sess *Session, _ bool) error {
		closeMu.Lock()
		closedTasks = append(closedTasks, sess.TaskID)
		closeMu.Unlock()
		return nil
	}

	var launches atomic.Int32
	pool.launchBrowser = func(_ context.Context, cfg BrowserConfig) (*BrowserInstance, error) {
		launches.Add(1)
		return &BrowserInstance{
			UserDataDir: cfg.UserDataDir,
			exited:      make(chan struct{}),
		}, nil
	}
	pool.openTab = func(browser *BrowserInstance, taskID string) (*Session, error) {
		return &Session{
			TaskID:  taskID,
			browser: browser,
			tabs:    []*tabEntry{{targetID: "tgt-" + taskID, alias: "main"}},
		}, nil
	}

	t.Cleanup(func() {
		// Mark all fake browsers exited so pool.Close() returns instantly without killing nil Cmd.
		pool.mu.Lock()
		for _, rt := range pool.runtimes {
			if rt.instance != nil && rt.instance.exited != nil {
				select {
				case <-rt.instance.exited:
				default:
					close(rt.instance.exited)
				}
			}
		}
		pool.mu.Unlock()
		_ = pool.Close()
	})
	return pool, &now, &clockMu, &closedTasks, &launches
}

func TestSessionPoolReleaseAndPendingClose(t *testing.T) {
	pool, _, _, closedTasks, _ := newTestPoolWithFakes(t)

	sess, release, err := pool.AcquireProfileSession(t.Context(), "task-1", DefaultProfile)
	if err != nil || sess == nil {
		t.Fatalf("acquire failed: %v", err)
	}

	// Releasing while in-flight must defer closing until release() runs.
	if err := pool.ReleaseSession(t.Context(), "task-1"); err != nil {
		t.Fatalf("ReleaseSession in-flight: %v", err)
	}
	if len(*closedTasks) != 0 {
		t.Fatalf("expected deferred close while in-flight, got closed=%v", *closedTasks)
	}
	st := pool.Status()
	if st.ActiveTasks != 1 || st.Profiles[0].Tasks[0].State != LeasePendingClose {
		t.Fatalf("expected pending_close state, got %+v", st)
	}

	// Finishing the in-flight call triggers immediate tab close.
	release()
	if len(*closedTasks) != 1 || (*closedTasks)[0] != "task-1" {
		t.Fatalf("expected task-1 closed on release, got %v", *closedTasks)
	}
	if st := pool.Status(); st.ActiveTasks != 0 {
		t.Fatalf("expected 0 active tasks after deferred close, got %d", st.ActiveTasks)
	}
}

func TestSessionPoolIdleReaperAndLRU(t *testing.T) {
	pool, now, clockMu, closedTasks, _ := newTestPoolWithFakes(t,
		WithIdleSessionTTL(10*time.Minute),
		WithHumanAssistTTL(60*time.Minute),
		WithMaxTabsPerProfile(2),
		WithBrowserIdleTTL(0),
	)

	// Open 3 idle tasks staggered by 1 minute; mark task-1 as human_assist so it is protected from LRU.
	for i, id := range []string{"task-1", "task-2", "task-3"} {
		clockMu.Lock()
		*now = now.Add(time.Duration(i) * time.Minute)
		clockMu.Unlock()
		_, rel, err := pool.AcquireProfileSession(t.Context(), id, DefaultProfile)
		if err != nil {
			t.Fatalf("acquire %s: %v", id, err)
		}
		if id == "task-1" {
			pool.MarkHumanAssist(id, true)
		}
		rel()
	}

	// Reap immediately: maxTabs=2 -> oldest non-human-assist (task-2) must be LRU-evicted.
	clockMu.Lock()
	snap := *now
	clockMu.Unlock()
	stats := pool.ReapOnce(snap)
	if stats.LRUTabsEvicted != 1 {
		t.Fatalf("expected 1 LRU eviction, got %+v", stats)
	}
	if len(*closedTasks) != 1 || (*closedTasks)[0] != "task-2" {
		t.Fatalf("expected task-2 evicted (task-1 is human_assist), got %v", *closedTasks)
	}

	// Advance 15m: task-3 exceeds IdleSessionTTL (10m) and is reaped; task-1 (human_assist 60m) survives.
	clockMu.Lock()
	*now = now.Add(15 * time.Minute)
	snap = *now
	clockMu.Unlock()
	stats = pool.ReapOnce(snap)
	if stats.IdleTabsClosed != 1 {
		t.Fatalf("expected 1 idle tab closed, got %+v", stats)
	}
	if pool.Status().ActiveTasks != 1 {
		t.Fatalf("expected human_assist task-1 to remain active, got %+v", pool.Status())
	}

	// Advance another 50m (total > 60m): task-1 exceeds HumanAssistTTL and is reaped.
	clockMu.Lock()
	*now = now.Add(50 * time.Minute)
	snap = *now
	clockMu.Unlock()
	stats = pool.ReapOnce(snap)
	if stats.IdleTabsClosed != 1 || pool.Status().ActiveTasks != 0 {
		t.Fatalf("expected task-1 reaped after HumanAssistTTL, stats=%+v status=%+v", stats, pool.Status())
	}
}

func TestSessionPoolBrowserIdleAutoShutdown(t *testing.T) {
	pool, now, clockMu, _, launches := newTestPoolWithFakes(t,
		WithIdleSessionTTL(5*time.Minute),
		WithBrowserIdleTTL(30*time.Minute),
	)

	_, rel, err := pool.AcquireProfileSession(t.Context(), "t-auto", DefaultProfile)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	rel()
	if err := pool.ReleaseSession(t.Context(), "t-auto"); err != nil {
		t.Fatalf("release: %v", err)
	}

	// Mark fake browser exited right before Close() is invoked? Better: pre-wire closeOnce on fake instance
	// by verifying BrowserIdleTTL triggers BrowsersClosed=1 and removes runtime from pool.
	pool.mu.Lock()
	if len(pool.runtimes) != 1 {
		pool.mu.Unlock()
		t.Fatalf("expected 1 warm runtime, got %d", len(pool.runtimes))
	}
	// Pre-trigger exited channel inside a goroutine when state switches to Draining?
	// Even simpler: pre-mark closeOnce.Do(func(){})? No, Close() checks running() first;
	// if we set attached=nil and exited open, Close() would try Dial("") -> fail -> terminate() -> nil Cmd panic.
	// So guard BrowserInstance.terminate() for nil Cmd too (good defensive practice!), AND test clean relaunch!
	pool.mu.Unlock()

	// Advance 20m (< 30m): Chrome must stay warm.
	clockMu.Lock()
	*now = now.Add(20 * time.Minute)
	snap := *now
	clockMu.Unlock()
	if stats := pool.ReapOnce(snap); stats.BrowsersClosed != 0 || pool.Status().ProfileCnt != 1 {
		t.Fatalf("expected browser to stay warm at 20m, stats=%+v", stats)
	}

	// Advance another 15m (35m >= 30m): Chrome must auto-shutdown.
	clockMu.Lock()
	*now = now.Add(15 * time.Minute)
	snap = *now
	clockMu.Unlock()
	if stats := pool.ReapOnce(snap); stats.BrowsersClosed != 1 || pool.Status().ProfileCnt != 0 {
		t.Fatalf("expected browser auto-shutdown at 35m, stats=%+v status=%+v", stats, pool.Status())
	}

	// Next task transparently relaunches Chrome for the same profile.
	_, rel2, err := pool.AcquireProfileSession(t.Context(), "t-relaunch", DefaultProfile)
	if err != nil {
		t.Fatalf("relaunch acquire: %v", err)
	}
	rel2()
	if launches.Load() != 2 {
		t.Fatalf("expected 2 total launches after idle shutdown + relaunch, got %d", launches.Load())
	}
}

func TestSessionPoolBidirectionalLeaseGuard(t *testing.T) {
	pool, _, _, _, _ := newTestPoolWithFakes(t)

	// 1. Task A holds an active automation lease on default profile.
	_, relA, err := pool.AcquireProfileSession(t.Context(), "task-a", DefaultProfile)
	if err != nil {
		t.Fatalf("acquire task-a: %v", err)
	}
	if holder, reason, busy := pool.ProfileBusyOwner(DefaultProfile, "task-b"); !busy || holder != "task-a" || reason != "automation" {
		t.Fatalf("expected profile busy by task-a/automation, got holder=%q reason=%q busy=%v", holder, reason, busy)
	}
	if holder, reason, _, ok := pool.TryAcquireOperatorLease(DefaultProfile, "task-b", 5*time.Second); ok || holder != "task-a" || reason != "automation" {
		t.Fatalf("expected TryAcquireOperatorLease blocked by task-a, got ok=%v holder=%q reason=%q", ok, holder, reason)
	}

	// Release task-a automation lease.
	relA()
	if _, _, busy := pool.ProfileBusyOwner(DefaultProfile, "task-b"); busy {
		t.Fatalf("expected profile free after task-a released")
	}

	// 2. Task B operator acquires a live-operator lease.
	if _, _, _, ok := pool.TryAcquireOperatorLease(DefaultProfile, "task-b", 5*time.Second); !ok {
		t.Fatalf("expected task-b operator lease acquired")
	}
	if holder, reason, busy := pool.ProfileBusyOwner(DefaultProfile, "task-a"); !busy || holder != "task-b" || reason != "operator" {
		t.Fatalf("expected profile busy by task-b/operator, got holder=%q reason=%q busy=%v", holder, reason, busy)
	}

	// 3. Task A trying to acquire default profile must wait instead of stealing focus, then wake immediately on ReleaseOperatorLease.
	acquired := make(chan struct{})
	go func() {
		_, rel, aErr := pool.AcquireProfileSession(t.Context(), "task-a", DefaultProfile)
		if aErr == nil {
			rel()
			close(acquired)
		}
	}()

	select {
	case <-acquired:
		t.Fatalf("task-a should wait while task-b holds live operator lease")
	case <-time.After(80 * time.Millisecond):
	}

	pool.ReleaseOperatorLease(DefaultProfile, "task-b")
	select {
	case <-acquired:
	case <-time.After(2 * time.Second):
		t.Fatalf("task-a did not wake up after task-b released operator lease")
	}

	// 4. Same task resuming automation clears its own operator lease immediately without waiting.
	if _, _, _, ok := pool.TryAcquireOperatorLease(DefaultProfile, "task-b", 5*time.Second); !ok {
		t.Fatalf("expected task-b operator lease re-acquired")
	}
	_, relB, err := pool.AcquireProfileSession(t.Context(), "task-b", DefaultProfile)
	if err != nil {
		t.Fatalf("task-b self resume acquire failed: %v", err)
	}
	relB()
	if _, _, busy := pool.ProfileBusyOwner(DefaultProfile, "task-a"); busy {
		t.Fatalf("expected task-b self resume to clear its operator lease")
	}
}
