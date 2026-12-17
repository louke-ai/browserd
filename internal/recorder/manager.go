package recorder

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Manager tracks ephemeral in-memory recording sessions keyed by task ID.
type Manager struct {
	mu       sync.RWMutex
	sessions map[string]*RecordingSession
	seq      int64
}

// NewManager creates an empty recording session manager.
func NewManager() *Manager {
	return &Manager{
		sessions: make(map[string]*RecordingSession),
	}
}

func normalizeTaskKey(taskID string) string {
	k := strings.TrimSpace(taskID)
	if k == "" {
		return "default"
	}
	return k
}

// Start begins a new recording session for opts.TaskID, replacing any prior inactive state.
func (m *Manager) Start(opts StartOptions) (*RecordingSession, error) {
	if m == nil {
		return nil, fmt.Errorf("recorder manager is nil")
	}
	taskKey := normalizeTaskKey(opts.TaskID)
	action := strings.TrimSpace(opts.Action)
	if action == "" {
		action = "recorded_flow"
	}
	autoMerge := true
	if opts.AutoMergeDomain != nil {
		autoMerge = *opts.AutoMergeDomain
	}
	autoShot := true
	if opts.AutoScreenshot != nil {
		autoShot = *opts.AutoScreenshot
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if existing, ok := m.sessions[taskKey]; ok && existing != nil {
		return nil, fmt.Errorf("recording already active for task %q (id=%s); call record_stop first", taskKey, existing.ID)
	}

	m.seq++
	now := time.Now().UTC()
	var sampleCopy map[string]any
	if len(opts.SampleInputs) > 0 {
		sampleCopy = make(map[string]any, len(opts.SampleInputs))
		for k, v := range opts.SampleInputs {
			sampleCopy[k] = v
		}
	}

	sess := &RecordingSession{
		ID:              fmt.Sprintf("rec-%d-%d", now.Unix(), m.seq),
		TaskID:          taskKey,
		Profile:         strings.TrimSpace(opts.Profile),
		Domain:          normalizeDomain(opts.Domain),
		InitialURL:      strings.TrimSpace(opts.InitialURL),
		Action:          sanitizeIdentifier(action, "recorded_flow"),
		Description:     strings.TrimSpace(opts.Description),
		SampleInputs:    sampleCopy,
		AutoMergeDomain: autoMerge,
		AutoScreenshot:  autoShot,
		Paused:          opts.StartPaused,
		StartedAt:       now,
		Events:          make([]RecordedEvent, 0, 16),
	}
	m.sessions[taskKey] = sess
	return cloneSession(sess), nil
}

// IsRecording reports whether taskID currently has an active (non-paused) recording session.
func (m *Manager) IsRecording(taskID string) bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	sess, ok := m.sessions[normalizeTaskKey(taskID)]
	return ok && sess != nil && !sess.Paused
}

// HasSession reports whether taskID has an active recording session (even if currently paused).
func (m *Manager) HasSession(taskID string) bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	sess, ok := m.sessions[normalizeTaskKey(taskID)]
	return ok && sess != nil
}

// SetPaused toggles paused/standby state on an active recording session.
// When resuming with zero recorded events and a non-empty currentURL, InitialURL is updated
// so the compiled playbook starts cleanly from the page where recording actually began.
func (m *Manager) SetPaused(taskID string, paused bool, currentURL string) (SessionSummary, error) {
	if m == nil {
		return SessionSummary{}, fmt.Errorf("recorder manager is nil")
	}
	taskKey := normalizeTaskKey(taskID)
	m.mu.Lock()
	sess, ok := m.sessions[taskKey]
	if !ok || sess == nil {
		m.mu.Unlock()
		return SessionSummary{Active: false, TaskID: taskKey}, fmt.Errorf("no active recording session for task %q", taskKey)
	}
	sess.Paused = paused
	if !paused && len(sess.Events) == 0 && strings.TrimSpace(currentURL) != "" {
		sess.InitialURL = strings.TrimSpace(currentURL)
		if sess.Domain == "" {
			if d := domainFromURL(sess.InitialURL); d != "" {
				sess.Domain = d
			}
		}
	}
	m.mu.Unlock()
	return m.Status(taskKey), nil
}

// ResetEvents clears all recorded events for an active recording session and enters paused/standby mode
// so the operator can cleanly restart demonstration from currentURL.
func (m *Manager) ResetEvents(taskID string, currentURL string) (SessionSummary, error) {
	if m == nil {
		return SessionSummary{}, fmt.Errorf("recorder manager is nil")
	}
	taskKey := normalizeTaskKey(taskID)
	m.mu.Lock()
	sess, ok := m.sessions[taskKey]
	if !ok || sess == nil {
		m.mu.Unlock()
		return SessionSummary{Active: false, TaskID: taskKey}, fmt.Errorf("no active recording session for task %q", taskKey)
	}
	sess.Events = sess.Events[:0]
	sess.Paused = true
	if strings.TrimSpace(currentURL) != "" {
		sess.InitialURL = strings.TrimSpace(currentURL)
	}
	m.mu.Unlock()
	return m.Status(taskKey), nil
}

// ShouldAutoScreenshot reports whether taskID is actively recording with auto_screenshot enabled.
func (m *Manager) ShouldAutoScreenshot(taskID string) bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	sess, ok := m.sessions[normalizeTaskKey(taskID)]
	return ok && sess != nil && sess.AutoScreenshot
}

// Record appends a captured action event to the task's active recording session.
func (m *Manager) Record(taskID string, evt RecordedEvent) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[normalizeTaskKey(taskID)]
	if !ok || sess == nil || sess.Paused {
		return
	}
	evt.Seq = len(sess.Events) + 1
	if evt.Timestamp.IsZero() {
		evt.Timestamp = time.Now().UTC()
	}
	if sess.Domain == "" && evt.URL != "" {
		if d := domainFromURL(evt.URL); d != "" {
			sess.Domain = d
		}
	}
	sess.Events = append(sess.Events, evt)
}

// Status returns a lightweight summary of the task's recording state.
func (m *Manager) Status(taskID string) SessionSummary {
	if m == nil {
		return SessionSummary{Active: false}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	sess, ok := m.sessions[normalizeTaskKey(taskID)]
	if !ok || sess == nil {
		return SessionSummary{Active: false, TaskID: normalizeTaskKey(taskID)}
	}
	started := sess.StartedAt
	summary := SessionSummary{
		Active:     true,
		Paused:     sess.Paused,
		ID:         sess.ID,
		TaskID:     sess.TaskID,
		Profile:    sess.Profile,
		Domain:     sess.Domain,
		Action:     sess.Action,
		StartedAt:  &started,
		EventCount: len(sess.Events),
	}
	if len(sess.SampleInputs) > 0 {
		keys := make([]string, 0, len(sess.SampleInputs))
		for k := range sess.SampleInputs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		summary.SampleInputKey = keys
	}
	if n := len(sess.Events); n > 0 {
		last := sess.Events[n-1]
		summary.LastEvent = &last
	}
	return summary
}

// Stop removes and returns the active recording session for taskID.
func (m *Manager) Stop(taskID string) (*RecordingSession, error) {
	if m == nil {
		return nil, fmt.Errorf("recorder manager is nil")
	}
	taskKey := normalizeTaskKey(taskID)
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[taskKey]
	if !ok || sess == nil {
		return nil, fmt.Errorf("no active recording session for task %q", taskKey)
	}
	delete(m.sessions, taskKey)
	return sess, nil
}

// Discard silently aborts any active recording session for taskID.
func (m *Manager) Discard(taskID string) bool {
	if m == nil {
		return false
	}
	taskKey := normalizeTaskKey(taskID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sessions[taskKey]; !ok {
		return false
	}
	delete(m.sessions, taskKey)
	return true
}

func cloneSession(src *RecordingSession) *RecordingSession {
	if src == nil {
		return nil
	}
	cp := *src
	if len(src.Events) > 0 {
		cp.Events = make([]RecordedEvent, len(src.Events))
		copy(cp.Events, src.Events)
	}
	if len(src.SampleInputs) > 0 {
		cp.SampleInputs = make(map[string]any, len(src.SampleInputs))
		for k, v := range src.SampleInputs {
			cp.SampleInputs[k] = v
		}
	}
	return &cp
}
