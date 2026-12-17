package automation

import (
	"encoding/json"
	"time"
)

// SchemaVersion is the canonical template schema version (v1 clean-slate redesign).
const SchemaVersion = "1.0"

// Hard safety caps enforced during both static validation and runtime execution.
const (
	DefaultMaxIterations = 20
	HardMaxIterations    = 200
	DefaultMaxCallDepth  = 5
	DefaultMaxTriggers   = 2
	DefaultStepTimeoutMs = 8000
	HardMaxStepTimeoutMs = 120000
	DefaultWaitPollMs    = 150
)

// RunStatus represents the structured terminal state of a template run.
type RunStatus string

const (
	StatusSucceeded   RunStatus = "succeeded"
	StatusFailed      RunStatus = "failed"
	StatusHumanAssist RunStatus = "human_assist"
	StatusAgentAssist RunStatus = "agent_assist"
	StatusAborted     RunStatus = "aborted"
	StatusCancelled   RunStatus = "cancelled"
)

// RetryPolicy controls step-level automatic retries with backoff and optional jitter.
type RetryPolicy struct {
	MaxAttempts int `json:"max_attempts,omitempty"` // Total attempts including first try (default 1)
	BackoffMs   int `json:"backoff_ms,omitempty"`   // Base wait between attempts (default 300ms)
	JitterMs    int `json:"jitter_ms,omitempty"`    // Random additive jitter (default 0)
}

// DialogPolicy controls automatic handling of native JS alert/confirm/prompt/beforeunload dialogs.
type DialogPolicy struct {
	Mode       string `json:"mode,omitempty"`        // "dismiss" (default) or "accept"
	PromptText string `json:"prompt_text,omitempty"` // Input text for prompt() when mode == "accept"
}

// DefaultsConfig defines default execution resilience & diagnostic settings at domain or template level.
type DefaultsConfig struct {
	StepTimeoutMs    int           `json:"step_timeout_ms,omitempty"`
	Retry            *RetryPolicy  `json:"retry,omitempty"`
	CaptureOnFailure *bool         `json:"capture_on_failure,omitempty"`
	DialogPolicy     *DialogPolicy `json:"dialog_policy,omitempty"`
}

// InheritPolicy controls granular inheritance from _domains/<domain>.json.
// Nil fields default to true.
type InheritPolicy struct {
	Guards   *bool `json:"guards,omitempty"`
	Locators *bool `json:"locators,omitempty"`
	Defaults *bool `json:"defaults,omitempty"`
}

func (p *InheritPolicy) inheritGuards() bool {
	if p == nil || p.Guards == nil {
		return true
	}
	return *p.Guards
}

func (p *InheritPolicy) inheritLocators() bool {
	if p == nil || p.Locators == nil {
		return true
	}
	return *p.Locators
}

func (p *InheritPolicy) inheritDefaults() bool {
	if p == nil || p.Defaults == nil {
		return true
	}
	return *p.Defaults
}

// AXLocator locates an element in the pruned accessibility tree by ARIA role and/or name.
type AXLocator struct {
	Role  string `json:"role,omitempty"`
	Name  string `json:"name,omitempty"`
	Exact bool   `json:"exact,omitempty"`
}

// CoordsLocator targets an explicit viewport coordinate box.
type CoordsLocator struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w,omitempty"`
	H float64 `json:"h,omitempty"`
}

// Locator represents a single element-matching strategy within a fallback chain.
type Locator struct {
	CSS    string         `json:"css,omitempty"`
	AX     *AXLocator     `json:"ax,omitempty"`
	Text   string         `json:"text,omitempty"`
	XPath  string         `json:"xpath,omitempty"`
	Coords *CoordsLocator `json:"coords,omitempty"`
	Exact  bool           `json:"exact,omitempty"`  // For Text strategy: exact match instead of contains
	Nth    int            `json:"nth,omitempty"`    // Zero-based match index (negative counts from end)
	Pierce bool           `json:"pierce,omitempty"` // Traverse Open Shadow DOM roots
}

// Strategy returns the primary locator strategy name and summary string.
func (l Locator) Strategy() string {
	switch {
	case l.CSS != "":
		return "css"
	case l.AX != nil:
		return "ax"
	case l.Text != "":
		return "text"
	case l.XPath != "":
		return "xpath"
	case l.Coords != nil:
		return "coords"
	default:
		return ""
	}
}

// Target specifies how to locate a DOM/accessibility target.
// It supports either a single inline locator, a fallback chain (Any), or a named reference (Ref)
// declared in template or domain locators, optionally scoped to an iframe (Frame).
type Target struct {
	Ref    string         `json:"ref,omitempty"`
	Any    []Locator      `json:"any,omitempty"`
	CSS    string         `json:"css,omitempty"`
	AX     *AXLocator     `json:"ax,omitempty"`
	Text   string         `json:"text,omitempty"`
	XPath  string         `json:"xpath,omitempty"`
	Coords *CoordsLocator `json:"coords,omitempty"`
	Exact  bool           `json:"exact,omitempty"`
	Nth    int            `json:"nth,omitempty"`
	Pierce bool           `json:"pierce,omitempty"`
	Frame  string         `json:"frame,omitempty"` // Optional iframe CSS selector for one-shot frame scoping
}

// IsEmpty returns true when Target specifies no ref and no locator strategies.
func (t *Target) IsEmpty() bool {
	if t == nil {
		return true
	}
	return t.Ref == "" && len(t.Any) == 0 && t.CSS == "" && t.AX == nil && t.Text == "" && t.XPath == "" && t.Coords == nil
}

// InlineLocators returns the normalized fallback chain defined directly on Target (ignoring Ref).
func (t Target) InlineLocators() []Locator {
	if len(t.Any) > 0 {
		out := make([]Locator, len(t.Any))
		copy(out, t.Any)
		for i := range out {
			if t.Pierce && !out[i].Pierce {
				out[i].Pierce = true
			}
			if t.Nth != 0 && out[i].Nth == 0 {
				out[i].Nth = t.Nth
			}
		}
		return out
	}
	loc := Locator{
		CSS:    t.CSS,
		AX:     t.AX,
		Text:   t.Text,
		XPath:  t.XPath,
		Coords: t.Coords,
		Exact:  t.Exact,
		Nth:    t.Nth,
		Pierce: t.Pierce,
	}
	if loc.Strategy() != "" {
		return []Locator{loc}
	}
	return nil
}

// ConditionExpr is the unified recursive condition AST shared by Guards, Step.When, If, Switch, While, Wait, and Assert.
type ConditionExpr struct {
	// Logical combinators (mutually exclusive with atomic Type)
	All []ConditionExpr `json:"all,omitempty"`
	Any []ConditionExpr `json:"any,omitempty"`
	Not *ConditionExpr  `json:"not,omitempty"`

	// Atomic condition fields
	Type    string  `json:"type,omitempty"`    // exists, attached, visible, hidden, enabled, disabled, checked, count_gte, count_eq, url_contains, url_matches, title_contains, text_contains, cookie_exists, cookie_equals, storage_exists, storage_equals, tab_count_gte, var_equals, var_contains, var_empty, var_truthy
	Target  *Target `json:"target,omitempty"`  // Element target for DOM/text conditions
	Value   string  `json:"value,omitempty"`   // Expected substring, regex, cookie/storage/var comparison value
	Count   int     `json:"count,omitempty"`   // Threshold for count_gte, count_eq, tab_count_gte
	Name    string  `json:"name,omitempty"`    // Cookie or storage key name
	Domain  string  `json:"domain,omitempty"`  // Optional cookie domain filter
	Storage string  `json:"storage,omitempty"` // "local" (default) or "session"
	Var     string  `json:"var,omitempty"`     // Variable path e.g. "inputs.cover", "vars.status", "loop.index"
	Negate  bool    `json:"negate,omitempty"`  // Inverts atomic or group result
}

// IsEmpty returns true if no logical combinator or atomic type is specified.
func (c *ConditionExpr) IsEmpty() bool {
	if c == nil {
		return true
	}
	return len(c.All) == 0 && len(c.Any) == 0 && c.Not == nil && c.Type == ""
}

// GuardCallSpec describes a reusable recovery sub-template invoked when Guard.Action == "call".
type GuardCallSpec struct {
	Domain string         `json:"domain,omitempty"`
	Action string         `json:"action"`
	Inputs map[string]any `json:"inputs,omitempty"`
}

// Guard defines a declarative global or template-level interceptor evaluated at lifecycle hooks.
type Guard struct {
	Name         string         `json:"name"`
	Code         string         `json:"code,omitempty"`
	Message      string         `json:"message,omitempty"`
	When         []string       `json:"when,omitempty"` // before_run, after_navigate, before_action, after_action, on_error, after_run
	Condition    ConditionExpr  `json:"condition"`
	Action       string         `json:"action,omitempty"` // human_assist, agent_assist, abort (default), recover, call
	RecoverSteps []Step         `json:"recover_steps,omitempty"`
	Call         *GuardCallSpec `json:"call,omitempty"`
	MaxTriggers  int            `json:"max_triggers,omitempty"` // Max times a recover/call guard can trigger (default 2)
}

// GuardResult records a guard that triggered and altered or halted execution.
type GuardResult struct {
	Name    string `json:"name"`
	Code    string `json:"code,omitempty"`
	Action  string `json:"action"`
	Hook    string `json:"hook"`
	StepID  string `json:"step_id,omitempty"`
	Message string `json:"message,omitempty"`
}

// InputSpec declares a typed input parameter contract for a template.
type InputSpec struct {
	Type              string            `json:"type"` // string, number, boolean, file, array, object
	Required          bool              `json:"required,omitempty"`
	Default           any               `json:"default,omitempty"`
	Title             string            `json:"title,omitempty"`
	Description       string            `json:"description,omitempty"`
	Group             string            `json:"group,omitempty"`        // e.g. "core", "platform_options", "advanced"
	ControlType       string            `json:"control_type,omitempty"` // e.g. "checkbox", "radio", "select", "tags", "textarea", "password"
	Enum              []any             `json:"enum,omitempty"`
	EnumLabels        map[string]string `json:"enum_labels,omitempty"`
	AllowedExtensions []string          `json:"allowed_extensions,omitempty"`
}

// Step is the discriminated-union step envelope.
// Common orchestration policies live on Step; op-specific payload lives in With.
type Step struct {
	ID         string          `json:"id"`
	Op         string          `json:"op"`
	Desc       string          `json:"desc,omitempty"`
	When       *ConditionExpr  `json:"when,omitempty"` // Optional precondition; if false, step is skipped cleanly
	TimeoutMs  int             `json:"timeout_ms,omitempty"`
	Retry      *RetryPolicy    `json:"retry,omitempty"`
	OnError    string          `json:"on_error,omitempty"` // "fail" (default) | "continue"
	SkipGuards bool            `json:"skip_guards,omitempty"`
	With       json.RawMessage `json:"with,omitempty"`
}

// DomainProfile holds domain-wide shared guards, named locators, and defaults (_domains/<domain>.json).
type DomainProfile struct {
	SchemaVersion string            `json:"schema_version"`
	Domain        string            `json:"domain"`
	Version       int               `json:"version,omitempty"`
	Description   string            `json:"description,omitempty"`
	Defaults      *DefaultsConfig   `json:"defaults,omitempty"`
	Locators      map[string]Target `json:"locators,omitempty"`
	Guards        []Guard           `json:"guards,omitempty"`
	UpdatedAt     time.Time         `json:"updated_at,omitempty"`
}

// Template is the top-level declarative automation blueprint (<domain>_<action>.json).
type Template struct {
	SchemaVersion string               `json:"schema_version"`
	ID            string               `json:"id"`
	Domain        string               `json:"domain"`
	Action        string               `json:"action"`
	Version       int                  `json:"version,omitempty"`
	Description   string               `json:"description,omitempty"`
	InheritDomain *InheritPolicy       `json:"inherit_domain,omitempty"`
	Defaults      *DefaultsConfig      `json:"defaults,omitempty"`
	Inputs        map[string]InputSpec `json:"inputs,omitempty"`
	Outputs       map[string]any       `json:"outputs,omitempty"`
	Locators      map[string]Target    `json:"locators,omitempty"`
	Guards        []Guard              `json:"guards,omitempty"`
	Steps         []Step               `json:"steps"`
	UpdatedAt     time.Time            `json:"updated_at,omitempty"`
}

// StepTrace captures structured execution telemetry for one executed step.
type StepTrace struct {
	Path           string `json:"path"`
	StepID         string `json:"step_id"`
	Op             string `json:"op"`
	Status         string `json:"status"` // ok, skipped, failed, recovered, guard_halted
	Attempts       int    `json:"attempts,omitempty"`
	MatchedLocator string `json:"matched_locator,omitempty"`
	DurationMs     int64  `json:"duration_ms"`
	Error          string `json:"error,omitempty"`
}

// Diagnostics captures live page context on failure or human_assist for debugging & self-healing.
type Diagnostics struct {
	CurrentURL              string `json:"current_url,omitempty"`
	PageTitle               string `json:"page_title,omitempty"`
	ActiveTabCount          int    `json:"active_tab_count,omitempty"`
	ScreenshotBase64        string `json:"screenshot_base64,omitempty"`
	ScreenshotMIMEType      string `json:"screenshot_mime_type,omitempty"`
	ScreenshotOmittedReason string `json:"screenshot_omitted_reason,omitempty"`
	AXTreeSnippet           string `json:"ax_tree_snippet,omitempty"`
}

// RunResult is the complete structured outcome returned by Engine.Run.
type RunResult struct {
	Status              RunStatus      `json:"status"`
	Success             bool           `json:"success"`
	RequiresHumanAssist bool           `json:"requires_human_assist,omitempty"`
	RequiresAgentAssist bool           `json:"requires_agent_assist,omitempty"`
	Domain              string         `json:"domain"`
	Action              string         `json:"action"`
	TemplateID          string         `json:"template_id,omitempty"`
	Outputs             map[string]any `json:"outputs,omitempty"`
	Guard               *GuardResult   `json:"guard,omitempty"`
	RecoveredGuards     []string       `json:"recovered_guards,omitempty"`
	FailedStepID        string         `json:"failed_step_id,omitempty"`
	Error               string         `json:"error,omitempty"`
	Message             string         `json:"message,omitempty"`
	Trace               []StepTrace    `json:"trace,omitempty"`
	Diagnostics         *Diagnostics   `json:"diagnostics,omitempty"`
	DurationMs          int64          `json:"duration_ms"`
}
