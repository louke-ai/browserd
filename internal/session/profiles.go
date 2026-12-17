package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"browserd/internal/cdp"
	"browserd/internal/stealth"
)

const DefaultProfile = "default"

var (
	profileNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	ErrProfileConflict = errors.New("task is bound to a different profile")
	ErrSessionMissing  = errors.New("task has no live browser session")
)

func ValidateProfileName(name string) error {
	if !profileNamePattern.MatchString(name) {
		return errors.New("profile must be 1–64 lowercase ASCII letters, digits, hyphens, or underscores and start with a letter or digit")
	}
	return nil
}

type sessionStart struct {
	profile string
	ready   chan struct{}
	session *Session
	runtime *ProfileRuntime
	err     error
}

type operatorLease struct {
	taskID    string
	expiresAt time.Time
}

// SessionPool orchestrates per-profile browser runtimes, per-task session leases,
// background idle tab reclamation, LRU eviction, and idle Chrome auto-shutdown.
type SessionPool struct {
	mu             sync.Mutex
	runtimes       []*ProfileRuntime
	tasks          map[string]*taskLease
	operatorLeases map[string]*operatorLease
	operatorWake   chan struct{}
	ctx            context.Context
	cancel         context.CancelFunc
	starts         sync.WaitGroup
	reaperDone     chan struct{}
	closeOnce      sync.Once
	closeErr       error
	userDataDir    string
	namedProfiles  string
	headless       bool
	sandboxMode    SandboxMode
	stealthCfg     stealth.Config
	additionalArgs []string
	lifecycle      LifecycleConfig

	// Testable lifecycle hooks (default to production implementations).
	launchBrowser BrowserLauncher
	openTab       func(browser *BrowserInstance, taskID string) (*Session, error)
	closeSession  func(ctx context.Context, sess *Session, keepWarmBlank bool) error
	now           func() time.Time
}

type PoolOption func(*SessionPool)

func WithSandboxMode(mode SandboxMode) PoolOption {
	return func(p *SessionPool) { p.sandboxMode = mode }
}

func WithStealthConfig(cfg stealth.Config) PoolOption {
	return func(p *SessionPool) { p.stealthCfg = cfg }
}

func WithAdditionalArgs(args []string) PoolOption {
	return func(p *SessionPool) { p.additionalArgs = slices.Clone(args) }
}

func WithNamedProfilesDir(dir string) PoolOption {
	return func(p *SessionPool) { p.namedProfiles = dir }
}

func WithLifecycleConfig(cfg LifecycleConfig) PoolOption {
	return func(p *SessionPool) { p.lifecycle = cfg }
}

func WithIdleSessionTTL(d time.Duration) PoolOption {
	return func(p *SessionPool) { p.lifecycle.IdleSessionTTL = d }
}

func WithHumanAssistTTL(d time.Duration) PoolOption {
	return func(p *SessionPool) { p.lifecycle.HumanAssistTTL = d }
}

func WithBrowserIdleTTL(d time.Duration) PoolOption {
	return func(p *SessionPool) { p.lifecycle.BrowserIdleTTL = d }
}

func WithMaxTabsPerProfile(n int) PoolOption {
	return func(p *SessionPool) { p.lifecycle.MaxTabsPerProfile = n }
}

func WithReapInterval(d time.Duration) PoolOption {
	return func(p *SessionPool) { p.lifecycle.ReapInterval = d }
}

func WithKeepWarmBlank(keep bool) PoolOption {
	return func(p *SessionPool) { p.lifecycle.KeepWarmBlank = keep }
}

func NewSessionPool(userDataDir string, headless bool, opts ...PoolOption) *SessionPool {
	if userDataDir == "" {
		userDataDir = newUserDataDir()
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &SessionPool{
		tasks:          make(map[string]*taskLease),
		operatorLeases: make(map[string]*operatorLease),
		operatorWake:   make(chan struct{}),
		ctx:            ctx,
		cancel:        cancel,
		reaperDone:    make(chan struct{}),
		userDataDir:   userDataDir,
		headless:      headless,
		stealthCfg:    stealth.DefaultConfig(),
		lifecycle:     DefaultLifecycleConfig(),
		launchBrowser: LaunchBrowser,
		now:           time.Now,
	}
	for _, opt := range opts {
		opt(p)
	}
	go p.reapLoop()
	return p
}

func (p *SessionPool) currentTime() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

func (p *SessionPool) GetOrCreateSession(ctx context.Context, taskID string) (*Session, error) {
	return p.GetOrCreateProfileSession(ctx, taskID, "")
}

// GetOrCreateProfileSession uses an empty profile to inherit the task's binding or
// select the default for a new task.
func (p *SessionPool) GetOrCreateProfileSession(ctx context.Context, taskID, profile string) (*Session, error) {
	sess, release, err := p.AcquireProfileSession(ctx, taskID, profile)
	if err != nil {
		return nil, err
	}
	// Legacy callers do not track explicit lease release; release inFlight immediately while
	// keeping the session alive until idle TTL or explicit ReleaseSession.
	release()
	return sess, nil
}

// AcquireProfileSession acquires a live browser session for taskID under profile and increments
// its inFlight lease counter. Callers MUST invoke the returned release function when the action ends.
func (p *SessionPool) AcquireProfileSession(ctx context.Context, taskID, profile string) (*Session, func(), error) {
	if profile != "" {
		if err := ValidateProfileName(profile); err != nil {
			return nil, nil, err
		}
		if profile != DefaultProfile && strings.TrimSpace(taskID) == "" {
			return nil, nil, errors.New("task_id is required for a named profile")
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		now := p.currentTime()
		p.mu.Lock()
		if err := p.ctx.Err(); err != nil {
			p.mu.Unlock()
			return nil, nil, err
		}
		task, ok := p.tasks[taskID]
		if !ok {
			task = &taskLease{taskID: taskID, lastUsedAt: now}
			p.tasks[taskID] = task
		}
		if task.profile != "" && profile != "" && profile != task.profile {
			p.mu.Unlock()
			return nil, nil, fmt.Errorf("%w: %q", ErrProfileConflict, task.profile)
		}

		// Bidirectional lease guard: if another task's operator is actively interacting via Live View
		// on this profile, wait smoothly instead of stealing browser focus mid-input.
		targetProfile := normalizeProfileName(task.profile)
		if task.profile == "" {
			targetProfile = normalizeProfileName(profile)
		}
		if op := p.activeOperatorLeaseLocked(targetProfile, now); op != nil {
			if op.taskID == taskID {
				// Same task resuming automation (e.g. operator approved/continued): clear its operator lease immediately.
				delete(p.operatorLeases, targetProfile)
				p.broadcastOperatorWakeLocked()
			} else {
				remaining := op.expiresAt.Sub(now)
				if remaining > 500*time.Millisecond {
					remaining = 500 * time.Millisecond
				}
				if remaining < 20*time.Millisecond {
					remaining = 20 * time.Millisecond
				}
				wakeCh := p.operatorWake
				p.mu.Unlock()

				timer := time.NewTimer(remaining)
				select {
				case <-ctx.Done():
					timer.Stop()
					return nil, nil, ctx.Err()
				case <-p.ctx.Done():
					timer.Stop()
					return nil, nil, p.ctx.Err()
				case <-wakeCh:
					timer.Stop()
				case <-timer.C:
				}
				continue
			}
		}

		if liveSession(task.session) && !task.pendingClose {
			sess := task.session
			task.inFlight++
			task.lastUsedAt = now
			if task.runtime != nil {
				task.runtime.lastActiveAt = now
			}
			p.mu.Unlock()
			return sess, p.makeReleaseFunc(taskID, task), nil
		}
		// Clean up dead/closed session reference before starting fresh.
		if task.session != nil && !liveSession(task.session) {
			task.session = nil
			task.pendingClose = false
		}
		start := task.start
		if start == nil {
			selected := task.profile
			if selected == "" {
				selected = profile
			}
			if selected == "" {
				selected = DefaultProfile
			}
			start = &sessionStart{profile: selected, ready: make(chan struct{})}
			task.start = start
			p.starts.Add(1)
			go p.startSession(taskID, task, start)
		}
		p.mu.Unlock()

		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-start.ready:
			if start.err != nil {
				if profile == "" || profile == start.profile {
					return nil, nil, start.err
				}
				continue
			}
			if profile != "" && profile != start.profile {
				// Re-check under lock so profile conflict is reported cleanly.
				continue
			}
			// Loop around to atomically acquire inFlight lease under p.mu.
		}
	}
}

func (p *SessionPool) makeReleaseFunc(taskID string, lease *taskLease) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			var toClose *Session
			keepWarm := true
			now := p.currentTime()

			p.mu.Lock()
			if lease.inFlight > 0 {
				lease.inFlight--
			}
			lease.lastUsedAt = now
			if lease.runtime != nil {
				lease.runtime.lastActiveAt = now
			}
			if lease.inFlight == 0 && lease.pendingClose {
				toClose = lease.session
				lease.session = nil
				lease.pendingClose = false
				keepWarm = p.lifecycle.KeepWarmBlank
				if cur, exists := p.tasks[taskID]; exists && cur == lease {
					delete(p.tasks, taskID)
				}
			}
			p.mu.Unlock()

			if toClose != nil {
				closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = p.closeTaskSession(closeCtx, toClose, keepWarm)
			}
		})
	}
}

// Lifecycle returns the active lifecycle configuration for this pool.
func (p *SessionPool) Lifecycle() LifecycleConfig {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lifecycle
}

// StealthConfig returns the active stealth configuration for this pool.
func (p *SessionPool) StealthConfig() stealth.Config {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stealthCfg
}

// TouchTask refreshes lastUsedAt and profile lastActiveAt for taskID so active remote human
// intervention does not get prematurely reaped.
func (p *SessionPool) TouchTask(taskID string) {
	if strings.TrimSpace(taskID) == "" {
		return
	}
	now := p.currentTime()
	p.mu.Lock()
	if task, ok := p.tasks[taskID]; ok {
		task.lastUsedAt = now
		if task.runtime != nil {
			task.runtime.lastActiveAt = now
		}
	}
	p.mu.Unlock()
}

// MarkHumanAssist marks or clears whether a task's browser session is awaiting human intervention
// (login/CAPTCHA), granting it the extended HumanAssistTTL so the reaper won't close it prematurely.
func (p *SessionPool) MarkHumanAssist(taskID string, active bool) {
	if strings.TrimSpace(taskID) == "" {
		return
	}
	now := p.currentTime()
	p.mu.Lock()
	if task, ok := p.tasks[taskID]; ok {
		task.humanAssist = active
		task.lastUsedAt = now
		if task.runtime != nil {
			task.runtime.lastActiveAt = now
		}
	}
	p.mu.Unlock()
}

// ReleaseSession closes all Chrome tabs owned by taskID and removes its session lease.
// If an action is currently in-flight for taskID, the session is marked pendingClose and will
// be closed immediately once the in-flight action finishes.
func (p *SessionPool) ReleaseSession(ctx context.Context, taskID string) error {
	if strings.TrimSpace(taskID) == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	now := p.currentTime()

	var toClose *Session
	var keepWarm bool
	p.mu.Lock()
	task, ok := p.tasks[taskID]
	if !ok {
		p.mu.Unlock()
		return nil
	}
	if task.runtime != nil {
		task.runtime.lastActiveAt = now
	}
	if task.inFlight > 0 {
		task.pendingClose = true
		p.mu.Unlock()
		return nil
	}
	toClose = task.session
	task.session = nil
	task.humanAssist = false
	task.pendingClose = false
	keepWarm = p.lifecycle.KeepWarmBlank
	delete(p.tasks, taskID)
	p.mu.Unlock()

	if toClose != nil {
		return p.closeTaskSession(ctx, toClose, keepWarm)
	}
	return nil
}

// CloseProfile gracefully closes all task tabs and the Chromium process associated with profile.
func (p *SessionPool) CloseProfile(ctx context.Context, profile string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(profile) == "" {
		profile = DefaultProfile
	}
	if err := ValidateProfileName(profile); err != nil {
		return err
	}

	var targetRuntime *ProfileRuntime
	var sessionsToClose []*Session

	p.mu.Lock()
	for i, rt := range p.runtimes {
		if rt.profile == profile {
			targetRuntime = rt
			rt.state = ProfileDraining
			p.runtimes = slices.Delete(p.runtimes, i, i+1)
			break
		}
	}
	for id, task := range p.tasks {
		if task.profile == profile || (targetRuntime != nil && task.runtime == targetRuntime) {
			if task.session != nil {
				sessionsToClose = append(sessionsToClose, task.session)
				task.session = nil
			}
			delete(p.tasks, id)
		}
	}
	p.mu.Unlock()

	var errs error
	for _, sess := range sessionsToClose {
		errs = errors.Join(errs, p.closeTaskSession(ctx, sess, false))
	}
	if targetRuntime != nil && targetRuntime.instance != nil {
		errs = errors.Join(errs, targetRuntime.instance.Close())
		p.mu.Lock()
		targetRuntime.state = ProfileStopped
		p.mu.Unlock()
	}
	return errs
}

// LookupSession reads the existing task binding without starting Chrome or a tab.
func (p *SessionPool) LookupSession(taskID, profile string) (*Session, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	task := p.tasks[taskID]
	if task == nil {
		return nil, ErrSessionMissing
	}
	if task.profile != "" && profile != "" && profile != task.profile {
		return nil, fmt.Errorf("%w: %q", ErrProfileConflict, task.profile)
	}
	if p.ctx.Err() != nil || !liveSession(task.session) {
		return nil, ErrSessionMissing
	}
	return task.session, nil
}

func liveSession(sess *Session) bool {
	if sess == nil {
		return false
	}
	if sess.CDPClient == nil {
		return true
	}
	select {
	case <-sess.CDPClient.Done():
		return false
	default:
		return true
	}
}

func (p *SessionPool) startSession(taskID string, task *taskLease, start *sessionStart) {
	defer p.starts.Done()
	rt, err := p.runtimeForProfile(start.profile)
	var sess *Session
	if err == nil {
		if p.openTab != nil {
			sess, err = p.openTab(rt.instance, taskID)
		} else {
			sess, err = p.openTaskTab(rt.instance, taskID, start.profile)
		}
	}
	now := p.currentTime()
	p.mu.Lock()
	defer p.mu.Unlock()
	start.session = sess
	start.runtime = rt
	start.err = err
	task.start = nil
	if err == nil {
		task.profile = start.profile
		task.runtime = rt
		task.session = sess
		task.lastUsedAt = now
		if rt != nil {
			rt.lastActiveAt = now
		}
	} else if task.profile == "" {
		delete(p.tasks, taskID)
	}
	close(start.ready)
}

func (p *SessionPool) browserForProfile(profile string) (*BrowserInstance, error) {
	rt, err := p.runtimeForProfile(profile)
	if err != nil {
		return nil, err
	}
	return rt.instance, nil
}

func (p *SessionPool) runtimeForProfile(profile string) (*ProfileRuntime, error) {
	dir := p.userDataDir
	if profile != DefaultProfile {
		if p.namedProfiles == "" {
			return nil, errors.New("named profile directory is not configured")
		}
		dir = filepath.Join(p.namedProfiles, profile)
	}
	dir, err := resolveUserDataDir(dir)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("stat profile directory: %w", err)
	}

	now := p.currentTime()
	p.mu.Lock()
	for i, existing := range p.runtimes {
		if !os.SameFile(info, existing.dirInfo) {
			continue
		}
		if existing.state == ProfileDraining {
			continue
		}
		if existing.instance != nil && !existing.instance.Alive() {
			existing.state = ProfileStopped
			p.runtimes = slices.Delete(p.runtimes, i, i+1)
			break
		}
		p.mu.Unlock()
		<-existing.ready
		if existing.err != nil {
			return nil, existing.err
		}
		p.mu.Lock()
		existing.lastActiveAt = p.currentTime()
		p.mu.Unlock()
		return existing, nil
	}
	rt := &ProfileRuntime{
		profile:      profile,
		userDataDir:  dir,
		dirInfo:      info,
		state:        ProfileStarting,
		ready:        make(chan struct{}),
		lastActiveAt: now,
	}
	p.runtimes = append(p.runtimes, rt)
	p.mu.Unlock()

	instance, err := p.launchBrowser(p.ctx, BrowserConfig{
		UserDataDir:    dir,
		Headless:       p.headless,
		SandboxMode:    p.sandboxMode,
		Stealth:        p.stealthCfg,
		AdditionalArgs: p.additionalArgs,
	})
	p.mu.Lock()
	if err != nil {
		rt.err = fmt.Errorf("launch browser for profile %q: %w", profile, err)
		rt.state = ProfileStopped
		p.runtimes = slices.DeleteFunc(p.runtimes, func(entry *ProfileRuntime) bool { return entry == rt })
	} else {
		rt.instance = instance
		rt.state = ProfileRunning
		rt.lastActiveAt = p.currentTime()
	}
	close(rt.ready)
	p.mu.Unlock()
	if err != nil {
		return nil, rt.err
	}
	return rt, nil
}

func (p *SessionPool) openTaskTab(browser *BrowserInstance, taskID, profile string) (*Session, error) {
	ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
	defer cancel()
	control, err := cdp.Dial(ctx, browser.WSURL)
	if err != nil {
		return nil, fmt.Errorf("connect browser CDP: %w", err)
	}
	defer control.Close()
	var target struct {
		ID string `json:"targetId"`
	}
	if err := control.Call(ctx, "Target.createTarget", map[string]string{"url": "about:blank"}, &target); err != nil {
		return nil, fmt.Errorf("create task tab: %w", err)
	}
	if target.ID == "" {
		return nil, errors.New("Chromium did not return a task tab ID")
	}
	client, err := cdp.Dial(ctx, fmt.Sprintf("ws://127.0.0.1:%d/devtools/page/%s", browser.DebugPort, target.ID))
	if err != nil {
		cleanupCtx, cleanupCancel := context.WithTimeout(p.ctx, time.Second)
		defer cleanupCancel()
		_ = control.Call(cleanupCtx, "Target.closeTarget", map[string]string{"targetId": target.ID}, nil)
		return nil, fmt.Errorf("connect task tab CDP: %w", err)
	}
	sess := newSessionWithOptions(taskID, profile, p.stealthCfg, browser, target.ID, client)
	return sess, nil
}

func (p *SessionPool) reapLoop() {
	defer close(p.reaperDone)
	interval := p.lifecycle.ReapInterval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-ticker.C:
			p.ReapOnce(p.currentTime())
		}
	}
}

// ReapOnce executes one deterministic lifecycle reclamation pass:
// 1) prune dead/manually-closed leases & crashed browsers,
// 2) close idle task sessions past IdleSessionTTL / HumanAssistTTL,
// 3) LRU-evict oldest idle task tabs exceeding MaxTabsPerProfile,
// 4) gracefully shut down idle Chrome processes past BrowserIdleTTL when 0 tasks remain.
func (p *SessionPool) ReapOnce(now time.Time) ReapStats {
	var stats ReapStats
	type pendingTabClose struct {
		sess     *Session
		keepWarm bool
	}
	var tabsToClose []pendingTabClose
	var browsersToClose []*ProfileRuntime

	p.mu.Lock()
	cfg := p.lifecycle

	// Phase 1: Prune dead leases (e.g. tab manually closed by user or crashed Chrome).
	for id, lease := range p.tasks {
		if lease.start != nil || lease.inFlight > 0 {
			continue
		}
		if lease.session != nil && !liveSession(lease.session) {
			lease.session = nil
			delete(p.tasks, id)
			stats.DeadLeasesRemoved++
		}
	}

	// Phase 2: Reap idle sessions past IdleSessionTTL / HumanAssistTTL.
	for id, lease := range p.tasks {
		if lease.start != nil || lease.inFlight > 0 || lease.session == nil {
			continue
		}
		ttl := cfg.IdleSessionTTL
		if lease.humanAssist {
			ttl = cfg.HumanAssistTTL
		}
		if ttl > 0 && now.Sub(lease.lastUsedAt) >= ttl {
			tabsToClose = append(tabsToClose, pendingTabClose{sess: lease.session, keepWarm: cfg.KeepWarmBlank})
			if lease.runtime != nil {
				lease.runtime.lastActiveAt = now
			}
			lease.session = nil
			delete(p.tasks, id)
			stats.IdleTabsClosed++
		}
	}

	// Phase 3: Enforce MaxTabsPerProfile via LRU eviction of oldest idle (non-human-assist) tabs.
	if cfg.MaxTabsPerProfile > 0 {
		byRuntime := make(map[*ProfileRuntime][]*taskLease)
		for _, lease := range p.tasks {
			if lease.runtime != nil && lease.session != nil {
				byRuntime[lease.runtime] = append(byRuntime[lease.runtime], lease)
			}
		}
		for rt, leases := range byRuntime {
			if len(leases) <= cfg.MaxTabsPerProfile {
				continue
			}
			var evictable []*taskLease
			for _, l := range leases {
				if l.inFlight == 0 && l.start == nil && !l.humanAssist {
					evictable = append(evictable, l)
				}
			}
			sort.Slice(evictable, func(i, j int) bool {
				return evictable[i].lastUsedAt.Before(evictable[j].lastUsedAt)
			})
			excess := len(leases) - cfg.MaxTabsPerProfile
			for i := 0; i < excess && i < len(evictable); i++ {
				victim := evictable[i]
				tabsToClose = append(tabsToClose, pendingTabClose{sess: victim.session, keepWarm: cfg.KeepWarmBlank})
				rt.lastActiveAt = now
				victim.session = nil
				delete(p.tasks, victim.taskID)
				stats.LRUTabsEvicted++
			}
		}
	}

	// Phase 4: Shut down idle ProfileRuntime Chrome processes (0 active tasks & idle >= BrowserIdleTTL)
	// and remove crashed runtimes.
	remainingRuntimes := p.runtimes[:0]
	for _, rt := range p.runtimes {
		if rt.state == ProfileRunning && !rt.isAliveLocked() {
			rt.state = ProfileStopped
			continue
		}
		if rt.state != ProfileRunning {
			remainingRuntimes = append(remainingRuntimes, rt)
			continue
		}
		activeCount := 0
		for _, lease := range p.tasks {
			if lease.runtime == rt || lease.profile == rt.profile {
				activeCount++
			}
		}
		if activeCount == 0 && cfg.BrowserIdleTTL > 0 && now.Sub(rt.lastActiveAt) >= cfg.BrowserIdleTTL {
			rt.state = ProfileDraining
			browsersToClose = append(browsersToClose, rt)
			stats.BrowsersClosed++
			continue
		}
		remainingRuntimes = append(remainingRuntimes, rt)
	}
	p.runtimes = remainingRuntimes
	p.mu.Unlock()

	for _, item := range tabsToClose {
		cCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = p.closeTaskSession(cCtx, item.sess, item.keepWarm)
		cancel()
	}
	for _, rt := range browsersToClose {
		if rt.instance != nil {
			_ = rt.instance.Close()
		}
		p.mu.Lock()
		rt.state = ProfileStopped
		p.mu.Unlock()
	}
	return stats
}

// Status returns a point-in-time observability snapshot of all managed profiles and task leases.
func (p *SessionPool) Status() PoolStatus {
	now := p.currentTime()
	p.mu.Lock()
	defer p.mu.Unlock()

	profiles := make([]ProfileStatus, 0, len(p.runtimes))
	totalTasks := 0
	for _, rt := range p.runtimes {
		ps := ProfileStatus{
			Profile:     rt.profile,
			UserDataDir: rt.userDataDir,
			State:       rt.state,
			IdleSeconds: max(int64(now.Sub(rt.lastActiveAt).Seconds()), 0),
			Tasks:       []TaskLeaseStatus{},
		}
		if rt.instance != nil {
			ps.PID = rt.instance.PID()
			ps.Attached = rt.instance.IsAttached()
		}
		for _, lease := range p.tasks {
			if lease.runtime != rt && lease.profile != rt.profile {
				continue
			}
			ts := TaskLeaseStatus{
				TaskID:      lease.taskID,
				Profile:     lease.profile,
				State:       lease.leaseState(),
				InFlight:    lease.inFlight,
				HumanAssist: lease.humanAssist,
				IdleSeconds: max(int64(now.Sub(lease.lastUsedAt).Seconds()), 0),
			}
			if lease.session != nil {
				ts.TabCount = lease.session.TabCount()
				ts.CurrentURL = lease.session.PageURL()
			}
			ps.Tasks = append(ps.Tasks, ts)
			ps.ActiveTasks++
			if lease.inFlight > 0 {
				ps.InFlightTasks++
			}
			totalTasks++
		}
		profiles = append(profiles, ps)
	}
	return PoolStatus{
		Config:      p.lifecycle,
		Stealth:     p.stealthCfg,
		ProfileCnt:  len(profiles),
		ActiveTasks: totalTasks,
		Profiles:    profiles,
	}
}

// Close finishes pending setup, stops the background reaper, and closes all browser processes in parallel.
func (p *SessionPool) Close() error {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.cancel()
		p.mu.Unlock()
		<-p.reaperDone
		p.starts.Wait()

		p.mu.Lock()
		tasks := p.tasks
		p.tasks = make(map[string]*taskLease)
		runtimes := p.runtimes
		p.runtimes = nil
		p.mu.Unlock()

		for _, task := range tasks {
			if task.session != nil {
				task.session.CloseAllTabs()
			}
		}
		results := make(chan error, len(runtimes))
		for _, rt := range runtimes {
			rt := rt
			go func() {
				if rt.instance == nil {
					results <- nil
					return
				}
				results <- rt.instance.Close()
			}()
		}
		for range runtimes {
			p.closeErr = errors.Join(p.closeErr, <-results)
		}
	})
	return p.closeErr
}

func normalizeProfileName(profile string) string {
	trimmed := strings.TrimSpace(profile)
	if trimmed == "" {
		return DefaultProfile
	}
	return trimmed
}

func (p *SessionPool) broadcastOperatorWakeLocked() {
	if p.operatorWake != nil {
		close(p.operatorWake)
	}
	p.operatorWake = make(chan struct{})
}

func (p *SessionPool) activeOperatorLeaseLocked(profile string, now time.Time) *operatorLease {
	if p.operatorLeases == nil {
		return nil
	}
	op := p.operatorLeases[profile]
	if op == nil {
		return nil
	}
	if !now.Before(op.expiresAt) {
		delete(p.operatorLeases, profile)
		p.broadcastOperatorWakeLocked()
		return nil
	}
	return op
}

func (p *SessionPool) profileBusyOwnerLocked(profile, excludeTaskID string, now time.Time) (holderTaskID, reason string, busy bool) {
	for id, lease := range p.tasks {
		if lease == nil || id == excludeTaskID {
			continue
		}
		leaseProfile := lease.profile
		if leaseProfile == "" && lease.start != nil {
			leaseProfile = lease.start.profile
		}
		if normalizeProfileName(leaseProfile) != profile {
			continue
		}
		if lease.inFlight > 0 || lease.start != nil {
			return id, "automation", true
		}
	}
	if op := p.activeOperatorLeaseLocked(profile, now); op != nil && op.taskID != excludeTaskID {
		return op.taskID, "operator", true
	}
	return "", "", false
}

// ProfileBusyOwner reports whether another task currently holds an active automation
// or live-operator lease on the given browser profile.
func (p *SessionPool) ProfileBusyOwner(profile, excludeTaskID string) (holderTaskID, reason string, busy bool) {
	targetProfile := normalizeProfileName(profile)
	exclude := strings.TrimSpace(excludeTaskID)
	now := p.currentTime()

	p.mu.Lock()
	defer p.mu.Unlock()
	return p.profileBusyOwnerLocked(targetProfile, exclude, now)
}

// TryAcquireOperatorLease atomically checks for conflicting automation/operator leases on profile
// and grants or renews a short sliding operator lease for taskID when the profile is free.
func (p *SessionPool) TryAcquireOperatorLease(profile, taskID string, ttl time.Duration) (holderTaskID, reason string, expiresAt time.Time, ok bool) {
	targetProfile := normalizeProfileName(profile)
	owner := strings.TrimSpace(taskID)
	if ttl <= 0 {
		ttl = 20 * time.Second
	}
	now := p.currentTime()

	p.mu.Lock()
	defer p.mu.Unlock()

	if holder, rsn, busy := p.profileBusyOwnerLocked(targetProfile, owner, now); busy {
		return holder, rsn, time.Time{}, false
	}
	if p.operatorLeases == nil {
		p.operatorLeases = make(map[string]*operatorLease)
	}
	exp := now.Add(ttl)
	p.operatorLeases[targetProfile] = &operatorLease{
		taskID:    owner,
		expiresAt: exp,
	}
	return "", "", exp, true
}

// ReleaseOperatorLease releases the live-operator lease on profile if held by taskID (or unconditionally when taskID is empty),
// waking any automation tasks waiting in AcquireProfileSession.
func (p *SessionPool) ReleaseOperatorLease(profile, taskID string) {
	targetProfile := normalizeProfileName(profile)
	owner := strings.TrimSpace(taskID)

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.operatorLeases == nil {
		return
	}
	op := p.operatorLeases[targetProfile]
	if op == nil {
		return
	}
	if owner != "" && op.taskID != owner {
		return
	}
	delete(p.operatorLeases, targetProfile)
	p.broadcastOperatorWakeLocked()
}
