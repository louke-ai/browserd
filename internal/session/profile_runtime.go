package session

import (
	"context"
	"os"
	"time"

	"browserd/internal/stealth"
)

// ProfileState represents the explicit lifecycle state of a managed browser profile.
type ProfileState string

const (
	ProfileStopped  ProfileState = "stopped"
	ProfileStarting ProfileState = "starting"
	ProfileRunning  ProfileState = "running"
	ProfileDraining ProfileState = "draining"
)

// TaskLeaseState represents the lifecycle state of a task's browser session lease.
type TaskLeaseState string

const (
	LeaseStarting     TaskLeaseState = "starting"
	LeaseActive       TaskLeaseState = "active"
	LeaseIdle         TaskLeaseState = "idle"
	LeaseHumanAssist  TaskLeaseState = "human_assist"
	LeasePendingClose TaskLeaseState = "pending_close"
	LeaseClosed       TaskLeaseState = "closed"
)

// ProfileRuntime owns the lifecycle state of one Chrome browser process bound to a
// physical profile directory (aliased profile names resolving to the same directory share one runtime).
type ProfileRuntime struct {
	profile      string
	userDataDir  string
	dirInfo      os.FileInfo
	state        ProfileState
	ready        chan struct{}
	instance     *BrowserInstance
	err          error
	lastActiveAt time.Time
}

// taskLease tracks a single task's profile binding, live browser session, and lease counters.
type taskLease struct {
	taskID       string
	profile      string // Set once the first session is ready, and retained if the tab closes.
	runtime      *ProfileRuntime
	start        *sessionStart
	session      *Session
	inFlight     int
	lastUsedAt   time.Time
	humanAssist  bool
	pendingClose bool
}

func (l *taskLease) leaseState() TaskLeaseState {
	if l == nil {
		return LeaseClosed
	}
	if l.pendingClose {
		return LeasePendingClose
	}
	if l.start != nil {
		return LeaseStarting
	}
	if !liveSession(l.session) {
		return LeaseClosed
	}
	if l.inFlight > 0 {
		return LeaseActive
	}
	if l.humanAssist {
		return LeaseHumanAssist
	}
	return LeaseIdle
}

// TaskLeaseStatus is the observable snapshot of a single task's browser session lease.
type TaskLeaseStatus struct {
	TaskID      string         `json:"task_id"`
	Profile     string         `json:"profile"`
	State       TaskLeaseState `json:"state"`
	InFlight    int            `json:"in_flight"`
	TabCount    int            `json:"tab_count"`
	HumanAssist bool           `json:"human_assist"`
	IdleSeconds int64          `json:"idle_seconds"`
	CurrentURL  string         `json:"current_url,omitempty"`
}

// ProfileStatus is the observable snapshot of one ProfileRuntime.
type ProfileStatus struct {
	Profile       string            `json:"profile"`
	UserDataDir   string            `json:"user_data_dir"`
	State         ProfileState      `json:"state"`
	PID           int               `json:"pid,omitempty"`
	Attached      bool              `json:"attached,omitempty"`
	IdleSeconds   int64             `json:"idle_seconds"`
	ActiveTasks   int               `json:"active_tasks"`
	InFlightTasks int               `json:"in_flight_tasks"`
	Tasks         []TaskLeaseStatus `json:"tasks"`
}

// PoolStatus is the top-level observability snapshot returned by GET /status.
type PoolStatus struct {
	Config      LifecycleConfig `json:"config"`
	Stealth     stealth.Config  `json:"stealth"`
	ProfileCnt  int             `json:"profile_count"`
	ActiveTasks int             `json:"active_tasks"`
	Profiles    []ProfileStatus `json:"profiles"`
}

// ReapStats summarizes one sweep of the background lifecycle reaper.
type ReapStats struct {
	DeadLeasesRemoved int
	IdleTabsClosed    int
	LRUTabsEvicted    int
	BrowsersClosed    int
}

func (r *ProfileRuntime) isAliveLocked() bool {
	return r != nil && r.instance != nil && r.instance.Alive()
}

// closeTaskSession closes a session's tabs via the pool's configured closer (or CloseOwnedTabs).
func (p *SessionPool) closeTaskSession(ctx context.Context, sess *Session, keepWarmBlank bool) error {
	if sess == nil {
		return nil
	}
	if p.closeSession != nil {
		return p.closeSession(ctx, sess, keepWarmBlank)
	}
	return sess.CloseOwnedTabs(ctx, keepWarmBlank)
}
