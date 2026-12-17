package live

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrSessionNotFound = errors.New("live session not found or expired")
	ErrSessionClosed   = errors.New("live session has been closed")
	ErrInvalidInput    = errors.New("invalid live input event")
	ErrProfileBusy     = errors.New("browser profile is busy with another task")
)

// ProfileBusyError carries structured metadata when a live interaction is blocked by an active task lease.
type ProfileBusyError struct {
	Profile      string
	HolderTaskID string
	Reason       string // "automation" | "operator"
}

func (e *ProfileBusyError) Error() string {
	profile := strings.TrimSpace(e.Profile)
	if profile == "" {
		profile = "default"
	}
	if e.Reason == "operator" {
		if e.HolderTaskID != "" {
			return fmt.Sprintf("浏览器正忙：profile %q 当前正由任务 %s 的远程操作占用，请稍后再试", profile, e.HolderTaskID)
		}
		return fmt.Sprintf("浏览器正忙：profile %q 当前正由另一远程操作占用，请稍后再试", profile)
	}
	if e.HolderTaskID != "" {
		return fmt.Sprintf("浏览器正忙：profile %q 当前正由任务 %s 执行中，请稍后再操作", profile, e.HolderTaskID)
	}
	return fmt.Sprintf("浏览器正忙：profile %q 当前正由其他任务执行中，请稍后再操作", profile)
}

func (e *ProfileBusyError) Unwrap() error { return ErrProfileBusy }

// ProfileLeaseGuard coordinates exclusive profile ownership between automation tasks and live remote operators.
type ProfileLeaseGuard interface {
	ProfileBusyOwner(profile, excludeTaskID string) (holderTaskID, reason string, busy bool)
	TryAcquireOperatorLease(profile, taskID string, ttl time.Duration) (holderTaskID, reason string, expiresAt time.Time, ok bool)
	ReleaseOperatorLease(profile, taskID string)
}

// StatusPayload is emitted as SSE `event: status` whenever profile busy/operator lease state changes.
type StatusPayload struct {
	Busy            bool       `json:"busy"`
	Profile         string     `json:"profile"`
	BusyTaskID      string     `json:"busy_task_id,omitempty"`
	BusyReason      string     `json:"busy_reason,omitempty"`
	OperatorHolding bool       `json:"operator_holding,omitempty"`
	LeaseExpiresAt  *time.Time `json:"lease_expires_at,omitempty"`
	Message         string     `json:"message,omitempty"`
}

// TargetSession is the minimal browser session interface needed for CDP screencast and interactive takeover.
type TargetSession interface {
	Activate(ctx context.Context) error
	StartScreencast(ctx context.Context, quality, maxWidth, maxHeight, everyNthFrame int) (<-chan json.RawMessage, func(), error)
	AckScreencastFrame(ctx context.Context, sessionID int) error
	CaptureJPEG(ctx context.Context, quality int) (string, error)
	DispatchRawMouseEvent(ctx context.Context, params map[string]any) error
	DispatchRawKeyEvent(ctx context.Context, params map[string]any) error
	InsertText(ctx context.Context, text string) error
	CurrentPageMeta(ctx context.Context) (pageURL, title string, width, height float64)
	Navigate(ctx context.Context, targetURL, waitUntil string, settleMs int) error
	GoHistory(ctx context.Context, delta int) error
	Reload(ctx context.Context, ignoreCache bool, waitUntil string, waitMs int) error
	SwitchTabByCriteria(ctx context.Context, alias string, index *int, urlContains, titleContains string, latest, main bool) error
}

// Config controls CDP screencast bandwidth, quality, session TTL, operator lease TTL, and optional external noVNC fallback.
type Config struct {
	MaxFPS           int           `json:"max_fps"`
	Quality          int           `json:"quality"`
	MaxWidth         int           `json:"max_width"`
	MaxHeight        int           `json:"max_height"`
	SessionTTL       time.Duration `json:"session_ttl"`
	OperatorLeaseTTL time.Duration `json:"operator_lease_ttl"`
	FallbackNoVNCURL string        `json:"fallback_novnc_url,omitempty"`
}

// DefaultConfig resolves live view configuration from environment variables with balanced defaults.
func DefaultConfig() Config {
	return Config{
		MaxFPS:           envInt("LOUKE_BROWSER_LIVE_FPS", 8, 1, 15),
		Quality:          envInt("LOUKE_BROWSER_LIVE_QUALITY", 88, 20, 95),
		MaxWidth:         envInt("LOUKE_BROWSER_LIVE_MAX_WIDTH", 1920, 320, 3840),
		MaxHeight:        envInt("LOUKE_BROWSER_LIVE_MAX_HEIGHT", 1200, 240, 2160),
		SessionTTL:       envDuration("LOUKE_BROWSER_ASSIST_TTL", 60*time.Minute),
		OperatorLeaseTTL: envDuration("LOUKE_BROWSER_LIVE_OPERATOR_LEASE_TTL", 20*time.Second),
		FallbackNoVNCURL: strings.TrimSpace(os.Getenv("LOUKE_BROWSER_NOVNC_URL")),
	}
}

func envInt(key string, fallback, minVal, maxVal int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}

func envDuration(key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return fallback
	}
	return d
}

// SessionInfo is the public metadata returned to callers and attached to live_view EvidenceBlock.
type SessionInfo struct {
	Token            string    `json:"session_token"`
	TaskID           string    `json:"task_id"`
	Profile          string    `json:"profile"`
	Protocol         string    `json:"protocol"`
	StreamPath       string    `json:"stream_path"`
	InputPath        string    `json:"input_path"`
	UIPath           string    `json:"ui_path"`
	FallbackNoVNCURL string    `json:"fallback_novnc_url,omitempty"`
	CurrentURL       string    `json:"current_url,omitempty"`
	ViewportWidth    int       `json:"viewport_width"`
	ViewportHeight   int       `json:"viewport_height"`
	RecordControls   bool      `json:"record_controls,omitempty"`
	ExpiresAt        time.Time `json:"expires_at"`
}

// OpenOptions configures optional features for a live view session.
type OpenOptions struct {
	RecordControls bool
}

// RecordingState is the lightweight recording status rendered in the Live View recording control bar.
type RecordingState struct {
	Active     bool   `json:"active"`
	Paused     bool   `json:"paused"`
	EventCount int    `json:"event_count"`
	Domain     string `json:"domain,omitempty"`
	Action     string `json:"action,omitempty"`
}

// RecordingController bridges the Live View recording toolbar to the underlying recorder.Manager.
type RecordingController interface {
	Status(taskID string) RecordingState
	SetPaused(taskID string, paused bool, currentURL string) (RecordingState, error)
	Reset(taskID string, currentURL string) (RecordingState, error)
}

type liveEntry struct {
	token          string
	taskID         string
	profile        string
	recordControls bool
	target         TargetSession
	createdAt      time.Time
	expiresAt      time.Time
	viewportWidth  float64
	viewportHeight float64
	currentURL     string
	currentTitle   string

	streamMu           sync.Mutex
	activeCancel       context.CancelFunc
	closed             bool
	lastActivatedAt    time.Time
	operatorLeaseUntil time.Time
	inputNotifyCh      chan struct{}
	resubscribeCh      chan struct{}
	statusNotifyCh     chan struct{}
}

func (e *liveEntry) setOperatorLease(until time.Time) {
	e.streamMu.Lock()
	e.operatorLeaseUntil = until
	e.streamMu.Unlock()
	e.notifyStatus()
}

func (e *liveEntry) clearOperatorLease() {
	e.streamMu.Lock()
	wasSet := !e.operatorLeaseUntil.IsZero()
	e.operatorLeaseUntil = time.Time{}
	e.streamMu.Unlock()
	if wasSet {
		e.notifyStatus()
	}
}

func (e *liveEntry) operatorLeaseExpiry() time.Time {
	e.streamMu.Lock()
	defer e.streamMu.Unlock()
	return e.operatorLeaseUntil
}

func (e *liveEntry) notifyStatus() {
	if e.statusNotifyCh == nil {
		return
	}
	select {
	case e.statusNotifyCh <- struct{}{}:
	default:
	}
}

func (e *liveEntry) ensureActivated(ctx context.Context, force bool) {
	e.streamMu.Lock()
	if !force && !e.lastActivatedAt.IsZero() && time.Since(e.lastActivatedAt) < 1500*time.Millisecond {
		e.streamMu.Unlock()
		return
	}
	e.lastActivatedAt = time.Now()
	target := e.target
	e.streamMu.Unlock()

	if target == nil {
		return
	}
	actCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_ = target.Activate(actCtx)
}

func (e *liveEntry) notifyInput() {
	if e.inputNotifyCh == nil {
		return
	}
	select {
	case e.inputNotifyCh <- struct{}{}:
	default:
	}
}

func (e *liveEntry) notifyResubscribe() {
	if e.resubscribeCh == nil {
		return
	}
	select {
	case e.resubscribeCh <- struct{}{}:
	default:
	}
}

func (e *liveEntry) setViewport(w, h float64, url, title string) {
	e.streamMu.Lock()
	if w > 0 && h > 0 {
		e.viewportWidth = w
		e.viewportHeight = h
	}
	if url != "" {
		e.currentURL = url
	}
	if title != "" {
		e.currentTitle = title
	}
	e.streamMu.Unlock()
}

func (e *liveEntry) viewport() (float64, float64) {
	e.streamMu.Lock()
	defer e.streamMu.Unlock()
	w, h := e.viewportWidth, e.viewportHeight
	if w <= 0 || h <= 0 {
		return 1280, 800
	}
	return w, h
}

func (e *liveEntry) closeStream() {
	e.streamMu.Lock()
	e.closed = true
	cancel := e.activeCancel
	e.activeCancel = nil
	e.streamMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// BeforeInputHook runs right before DispatchInput executes a manual operator action (returning optional opaque state).
type BeforeInputHook func(ctx context.Context, taskID string, target TargetSession, evt InputEvent, x, y float64) any

// AfterInputHook runs after DispatchInput succeeds, receiving the state captured by BeforeInputHook.
type AfterInputHook func(ctx context.Context, taskID string, target TargetSession, evt InputEvent, x, y float64, preState any)

// Manager supervises ephemeral in-memory remote live-view sessions bound to browser tasks.
type Manager struct {
	mu          sync.Mutex
	cfg         Config
	byToken     map[string]*liveEntry
	byTask      map[string]*liveEntry
	onTouch     func(taskID string)
	leaseGuard  ProfileLeaseGuard
	beforeInput BeforeInputHook
	afterInput  AfterInputHook
	recCtrl     RecordingController
	now         func() time.Time
}

// SetRecordingController attaches a RecordingController to power the optional Live View recording toolbar.
func (m *Manager) SetRecordingController(ctrl RecordingController) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.recCtrl = ctrl
	m.mu.Unlock()
}

// HandleRecordControl executes a recording toolbar operation ("status" | "start" | "pause" | "reset")
// scoped to the live session identified by token.
func (m *Manager) HandleRecordControl(ctx context.Context, token, op string) (RecordingState, error) {
	m.mu.Lock()
	entry := m.lookupLocked(token)
	ctrl := m.recCtrl
	m.mu.Unlock()
	if entry == nil {
		return RecordingState{}, ErrSessionNotFound
	}
	if ctrl == nil {
		return RecordingState{Active: false}, nil
	}
	var curURL string
	if op == "start" || op == "reset" {
		if entry.target != nil {
			u, _, _, _ := entry.target.CurrentPageMeta(ctx)
			curURL = strings.TrimSpace(u)
		}
	}
	switch strings.ToLower(strings.TrimSpace(op)) {
	case "", "status":
		return ctrl.Status(entry.taskID), nil
	case "start", "resume":
		return ctrl.SetPaused(entry.taskID, false, curURL)
	case "pause":
		return ctrl.SetPaused(entry.taskID, true, "")
	case "reset", "clear":
		return ctrl.Reset(entry.taskID, curURL)
	default:
		return RecordingState{}, fmt.Errorf("unsupported record control op %q", op)
	}
}

// SetInputHooks attaches optional pre/post hooks for manual operator inputs (e.g., Live View recording).
func (m *Manager) SetInputHooks(before BeforeInputHook, after AfterInputHook) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.beforeInput = before
	m.afterInput = after
	m.mu.Unlock()
}

// NewManager creates an ephemeral live-view manager.
func NewManager(cfg Config, onTouch func(taskID string)) *Manager {
	if cfg.MaxFPS <= 0 {
		cfg.MaxFPS = 8
	}
	if cfg.Quality < 20 || cfg.Quality > 95 {
		cfg.Quality = 88
	}
	if cfg.MaxWidth <= 0 {
		cfg.MaxWidth = 1920
	}
	if cfg.MaxHeight <= 0 {
		cfg.MaxHeight = 1200
	}
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = 60 * time.Minute
	}
	if cfg.OperatorLeaseTTL <= 0 {
		cfg.OperatorLeaseTTL = 20 * time.Second
	}
	return &Manager{
		cfg:     cfg,
		byToken: make(map[string]*liveEntry),
		byTask:  make(map[string]*liveEntry),
		onTouch: onTouch,
		now:     time.Now,
	}
}

// SetLeaseGuard attaches a ProfileLeaseGuard for bidirectional browser lease coordination.
func (m *Manager) SetLeaseGuard(guard ProfileLeaseGuard) {
	m.mu.Lock()
	m.leaseGuard = guard
	m.mu.Unlock()
}

func (m *Manager) getLeaseGuard() ProfileLeaseGuard {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.leaseGuard
}

func (m *Manager) checkBusy(profile, taskID string) *ProfileBusyError {
	guard := m.getLeaseGuard()
	if guard == nil {
		return nil
	}
	if holder, reason, busy := guard.ProfileBusyOwner(profile, taskID); busy {
		return &ProfileBusyError{
			Profile:      profile,
			HolderTaskID: holder,
			Reason:       reason,
		}
	}
	return nil
}

func (m *Manager) tryAcquireOperatorLease(entry *liveEntry) *ProfileBusyError {
	guard := m.getLeaseGuard()
	if guard == nil {
		return nil
	}
	m.mu.Lock()
	ttl := m.cfg.OperatorLeaseTTL
	m.mu.Unlock()
	if ttl <= 0 {
		ttl = 20 * time.Second
	}
	holder, reason, exp, ok := guard.TryAcquireOperatorLease(entry.profile, entry.taskID, ttl)
	if !ok {
		entry.clearOperatorLease()
		return &ProfileBusyError{
			Profile:      entry.profile,
			HolderTaskID: holder,
			Reason:       reason,
		}
	}
	entry.setOperatorLease(exp)
	return nil
}

func (m *Manager) releaseOperatorLease(entry *liveEntry) {
	if entry == nil {
		return
	}
	entry.clearOperatorLease()
	if guard := m.getLeaseGuard(); guard != nil {
		guard.ReleaseOperatorLease(entry.profile, entry.taskID)
	}
}

// Config returns the active live view configuration.
func (m *Manager) Config() Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

// OpenForTask mints or reuses an ephemeral live takeover session for taskID.
func (m *Manager) OpenForTask(ctx context.Context, taskID, profile string, target TargetSession) (SessionInfo, error) {
	return m.OpenForTaskWithOptions(ctx, taskID, profile, target, OpenOptions{})
}

// OpenForTaskWithOptions mints or reuses an ephemeral live takeover session for taskID with optional UI controls.
func (m *Manager) OpenForTaskWithOptions(ctx context.Context, taskID, profile string, target TargetSession, opts OpenOptions) (SessionInfo, error) {
	if target == nil {
		return SessionInfo{}, errors.New("live: target session is nil")
	}
	taskKey := strings.TrimSpace(taskID)
	if taskKey == "" {
		taskKey = "__default__"
	}
	if strings.TrimSpace(profile) == "" {
		profile = "default"
	}

	pageURL, pageTitle, vw, vh := target.CurrentPageMeta(ctx)
	if vw <= 0 || vh <= 0 {
		vw = float64(m.cfg.MaxWidth)
		vh = float64(m.cfg.MaxHeight)
	}

	now := m.now()
	expiresAt := now.Add(m.cfg.SessionTTL)

	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneExpiredLocked(now)

	if existing, ok := m.byTask[taskKey]; ok && existing != nil && !existing.closed {
		existing.target = target
		existing.profile = profile
		existing.recordControls = opts.RecordControls
		existing.expiresAt = expiresAt
		existing.setViewport(vw, vh, pageURL, pageTitle)
		return m.infoLocked(existing), nil
	}

	token, err := generateToken()
	if err != nil {
		return SessionInfo{}, fmt.Errorf("generate live token: %w", err)
	}
	entry := &liveEntry{
		token:          token,
		taskID:         taskKey,
		profile:        profile,
		recordControls: opts.RecordControls,
		target:         target,
		createdAt:      now,
		expiresAt:      expiresAt,
		viewportWidth:  vw,
		viewportHeight: vh,
		currentURL:     pageURL,
		currentTitle:   pageTitle,
		inputNotifyCh:  make(chan struct{}, 1),
		resubscribeCh:  make(chan struct{}, 1),
		statusNotifyCh: make(chan struct{}, 1),
	}
	m.byToken[token] = entry
	m.byTask[taskKey] = entry
	return m.infoLocked(entry), nil
}

// LookupInfo returns metadata for an active live token without starting a stream.
func (m *Manager) LookupInfo(token string) (SessionInfo, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.lookupLocked(token)
	if entry == nil {
		return SessionInfo{}, false
	}
	return m.infoLocked(entry), true
}

// ActiveCount returns the number of currently active live sessions.
func (m *Manager) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneExpiredLocked(m.now())
	return len(m.byToken)
}

// RevokeByTask revokes and terminates any live view session bound to taskID.
func (m *Manager) RevokeByTask(taskID string) bool {
	taskKey := strings.TrimSpace(taskID)
	if taskKey == "" {
		taskKey = "__default__"
	}
	m.mu.Lock()
	entry, ok := m.byTask[taskKey]
	if ok {
		delete(m.byTask, taskKey)
		delete(m.byToken, entry.token)
	}
	m.mu.Unlock()
	if ok && entry != nil {
		m.releaseOperatorLease(entry)
		entry.closeStream()
		return true
	}
	return false
}

// RevokeByToken revokes a specific live view session by token.
func (m *Manager) RevokeByToken(token string) bool {
	m.mu.Lock()
	entry, ok := m.byToken[token]
	if ok {
		delete(m.byToken, token)
		if cur, exists := m.byTask[entry.taskID]; exists && cur == entry {
			delete(m.byTask, entry.taskID)
		}
	}
	m.mu.Unlock()
	if ok && entry != nil {
		m.releaseOperatorLease(entry)
		entry.closeStream()
		return true
	}
	return false
}

// RevokeByProfile revokes all live sessions associated with profile.
func (m *Manager) RevokeByProfile(profile string) int {
	targetProfile := strings.TrimSpace(profile)
	if targetProfile == "" {
		targetProfile = "default"
	}
	var toClose []*liveEntry
	m.mu.Lock()
	for tok, entry := range m.byToken {
		if entry.profile == targetProfile {
			delete(m.byToken, tok)
			if cur, exists := m.byTask[entry.taskID]; exists && cur == entry {
				delete(m.byTask, entry.taskID)
			}
			toClose = append(toClose, entry)
		}
	}
	m.mu.Unlock()
	for _, entry := range toClose {
		m.releaseOperatorLease(entry)
		entry.closeStream()
	}
	return len(toClose)
}

// CloseAll terminates all active live sessions (called on daemon shutdown).
func (m *Manager) CloseAll() {
	m.mu.Lock()
	entries := make([]*liveEntry, 0, len(m.byToken))
	for _, e := range m.byToken {
		entries = append(entries, e)
	}
	m.byToken = make(map[string]*liveEntry)
	m.byTask = make(map[string]*liveEntry)
	m.mu.Unlock()
	for _, e := range entries {
		m.releaseOperatorLease(e)
		e.closeStream()
	}
}

func (m *Manager) lookupLocked(token string) *liveEntry {
	now := m.now()
	m.pruneExpiredLocked(now)
	entry, ok := m.byToken[strings.TrimSpace(token)]
	if !ok || entry == nil || entry.closed {
		return nil
	}
	return entry
}

func (m *Manager) pruneExpiredLocked(now time.Time) {
	for tok, entry := range m.byToken {
		if entry == nil || entry.closed || !now.Before(entry.expiresAt) {
			delete(m.byToken, tok)
			if entry != nil {
				if cur, exists := m.byTask[entry.taskID]; exists && cur == entry {
					delete(m.byTask, entry.taskID)
				}
				entry.closeStream()
			}
		}
	}
}

func (m *Manager) infoLocked(e *liveEntry) SessionInfo {
	w, h := e.viewport()
	e.streamMu.Lock()
	curURL := e.currentURL
	e.streamMu.Unlock()
	return SessionInfo{
		Token:            e.token,
		TaskID:           e.taskID,
		Profile:          e.profile,
		Protocol:         "louke-live-sse",
		StreamPath:       "/live/" + e.token + "/stream",
		InputPath:        "/live/" + e.token + "/input",
		UIPath:           "/live/" + e.token + "/ui",
		FallbackNoVNCURL: m.cfg.FallbackNoVNCURL,
		CurrentURL:       curURL,
		ViewportWidth:    int(w),
		ViewportHeight:   int(h),
		RecordControls:   e.recordControls,
		ExpiresAt:        e.expiresAt.UTC(),
	}
}

func (m *Manager) touchTask(taskID string) {
	if m.onTouch != nil && taskID != "" && taskID != "__default__" {
		m.onTouch(taskID)
	}
}

func generateToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "live_" + hex.EncodeToString(buf), nil
}
