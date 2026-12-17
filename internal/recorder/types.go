package recorder

import (
	"time"

	"browserd/internal/automation"
)

// StartOptions configures a new per-task browser action recording session.
type StartOptions struct {
	TaskID          string         `json:"task_id"`
	Profile         string         `json:"profile,omitempty"`
	Domain          string         `json:"domain,omitempty"`
	InitialURL      string         `json:"initial_url,omitempty"`
	Action          string         `json:"action,omitempty"`
	Description     string         `json:"description,omitempty"`
	SampleInputs    map[string]any `json:"sample_inputs,omitempty"`
	AutoMergeDomain *bool          `json:"auto_merge_domain,omitempty"`
	AutoScreenshot  *bool          `json:"auto_screenshot,omitempty"`
	StartPaused     bool           `json:"start_paused,omitempty"`
}

// RecordedEvent captures one successful browser action and its element target metadata.
type RecordedEvent struct {
	Seq           int                `json:"seq"`
	Timestamp     time.Time          `json:"timestamp"`
	Action        string             `json:"action"`
	URL           string             `json:"url,omitempty"`
	Target        *automation.Target `json:"target,omitempty"`
	Secondary     *automation.Target `json:"secondary_target,omitempty"` // For drag_drop destination
	SuggestedName string             `json:"suggested_name,omitempty"`
	ParamName     string             `json:"param_name,omitempty"`
	InputValue    string             `json:"input_value,omitempty"`
	InputValues   []string           `json:"input_values,omitempty"`
	FromFile      bool               `json:"from_file,omitempty"`
	Options       map[string]any     `json:"options,omitempty"`
}

// RecordingSession holds the ephemeral in-memory state of an active recording for one task.
type RecordingSession struct {
	ID              string          `json:"id"`
	TaskID          string          `json:"task_id"`
	Profile         string          `json:"profile,omitempty"`
	Domain          string          `json:"domain,omitempty"`
	InitialURL      string          `json:"initial_url,omitempty"`
	Action          string          `json:"action"`
	Description     string          `json:"description,omitempty"`
	SampleInputs    map[string]any  `json:"sample_inputs,omitempty"`
	AutoMergeDomain bool            `json:"auto_merge_domain"`
	AutoScreenshot  bool            `json:"auto_screenshot"`
	Paused          bool            `json:"paused,omitempty"`
	StartedAt       time.Time       `json:"started_at"`
	Events          []RecordedEvent `json:"events"`
}

// SessionSummary is a lightweight status view of an active recording session.
type SessionSummary struct {
	Active         bool           `json:"active"`
	Paused         bool           `json:"paused,omitempty"`
	ID             string         `json:"id,omitempty"`
	TaskID         string         `json:"task_id,omitempty"`
	Profile        string         `json:"profile,omitempty"`
	Domain         string         `json:"domain,omitempty"`
	Action         string         `json:"action,omitempty"`
	StartedAt      *time.Time     `json:"started_at,omitempty"`
	EventCount     int            `json:"event_count"`
	SampleInputKey []string       `json:"sample_input_keys,omitempty"`
	LastEvent      *RecordedEvent `json:"last_event,omitempty"`
}

// StopOptions controls how a stopped recording is compiled, validated, and optionally persisted.
type StopOptions struct {
	Save             bool   `json:"save,omitempty"`
	PlaybooksDir     string `json:"playbooks_dir,omitempty"`
	ExtractOutputURL string `json:"extract_output_url,omitempty"`
	Discard          bool   `json:"discard,omitempty"`
}

// CompileResult holds the compiled Playbook v1.0 template, merged domain profile, and diagnostics.
type CompileResult struct {
	Domain            string                    `json:"domain"`
	Action            string                    `json:"action"`
	Template          *automation.Template      `json:"template,omitempty"`
	DomainProfile     *automation.DomainProfile `json:"domain_profile,omitempty"`
	Trace             []RecordedEvent           `json:"trace,omitempty"`
	ParameterBindings map[string]string         `json:"parameter_bindings,omitempty"`
	ValidationErrors  []string                  `json:"validation_errors,omitempty"`
	Valid             bool                      `json:"valid"`
	SavedTemplatePath string                    `json:"saved_template_path,omitempty"`
	SavedDomainPath   string                    `json:"saved_domain_path,omitempty"`
}
