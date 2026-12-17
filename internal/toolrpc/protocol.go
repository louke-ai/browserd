// Package toolrpc provides a zero-dependency Go SDK for building standalone Louke tools
// speaking the unified JSON-RPC 2.0 protocol (protocol_version: 1) over Stdio NDJSON and HTTP/UDS+SSE.
package toolrpc

import (
	"encoding/json"
	"time"
)

const (
	JSONRPCVersion  = "2.0"
	ProtocolVersion = 1

	MethodDescribe      = "tool.describe"
	MethodSchemaResolve = "tool.schema.resolve"
	MethodPreview       = "tool.preview"
	MethodExecute       = "tool.execute"
	MethodJobPoll       = "tool.job.poll"
	MethodVerify        = "tool.verify"
	MethodCancel        = "tool.cancel"
	MethodTest          = "tool.test"
	MethodConfigUpdate  = "tool.config.update"

	NotifyProgress  = "notify.progress"
	NotifyLog       = "notify.log"
	NotifyArtifact  = "notify.artifact"
	NotifyHeartbeat = "notify.heartbeat"
)

type RPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      string          `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type RPCResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      string    `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *RPCError `json:"error,omitempty"`
}

type RPCNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type ResourceNeed struct {
	Kind     string `json:"kind"`
	Group    string `json:"group,omitempty"`
	Slots    int    `json:"slots"`
	Capacity int    `json:"capacity,omitempty"`
}

type DeprecationNotice struct {
	Since       string `json:"since,omitempty"`
	RemoveIn    string `json:"remove_in,omitempty"`
	Replacement string `json:"replacement,omitempty"`
	Message     string `json:"message,omitempty"`
}

type ActionSpec struct {
	Title          string                   `json:"title"`
	Description    string                   `json:"description"`
	Risk           string                   `json:"risk"` // L0 | L1 | L2 | L3
	Idempotent     bool                     `json:"idempotent,omitempty"`
	SupportsAsync  bool                     `json:"supports_async,omitempty"`
	SupportsStream bool                     `json:"supports_stream,omitempty"`
	DynamicSchema  bool                     `json:"dynamic_schema,omitempty"`
	Timeout        time.Duration            `json:"timeout,omitempty"`
	Needs          []ResourceNeed           `json:"needs,omitempty"`
	InputSchema    json.RawMessage          `json:"input_schema"`
	OutputSchema   json.RawMessage          `json:"output_schema"`
	Group          string                   `json:"group,omitempty"`
	DeferLoad      bool                     `json:"defer_load,omitempty"`
	Deprecated     *DeprecationNotice       `json:"deprecated,omitempty"`
	I18n           map[string]LocalizedText `json:"i18n,omitempty"`
}

// LocalizedText contains optional locale-specific overrides for human-facing metadata.
type LocalizedText struct {
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
}

type ToolTestCase struct {
	Name        string          `json:"name"`
	Action      string          `json:"action"`
	Input       json.RawMessage `json:"input,omitempty"`
	ExpectedSub string          `json:"expected_substring,omitempty"`
	ExpectError bool            `json:"expect_error,omitempty"`
}

type ToolTestCaseResult struct {
	Name       string        `json:"name"`
	Action     string        `json:"action,omitempty"`
	Passed     bool          `json:"passed"`
	DurationNS time.Duration `json:"duration_ns,omitempty"`
	Output     string        `json:"output,omitempty"`
	Error      string        `json:"error,omitempty"`
}

type ToolSelfTestResult struct {
	Ref         string               `json:"ref"`
	Success     bool                 `json:"success"`
	Message     string               `json:"message"`
	DurationNS  time.Duration        `json:"duration_ns"`
	Output      string               `json:"output,omitempty"`
	ExecutedAt  time.Time            `json:"executed_at"`
	TestResults []ToolTestCaseResult `json:"test_results,omitempty"`
}

type ToolDescriptor struct {
	Name               string                   `json:"name"`
	Version            string                   `json:"version"`
	ProtocolVersion    int                      `json:"protocol_version"`
	MinKernelVersion   string                   `json:"min_kernel_version,omitempty"`
	Description        string                   `json:"description,omitempty"`
	Category           string                   `json:"category,omitempty"`
	Author             string                   `json:"author,omitempty"`
	Tags               []string                 `json:"tags,omitempty"`
	Transports         []string                 `json:"transports,omitempty"`
	Actions            map[string]ActionSpec    `json:"actions"`
	Timeout            time.Duration            `json:"timeout,omitempty"`
	Needs              []ResourceNeed           `json:"needs,omitempty"`
	TestCases          []ToolTestCase           `json:"test_cases,omitempty"`
	ConfigRequirements []ConfigRequirement      `json:"config_requirements,omitempty"`
	I18n               map[string]LocalizedText `json:"i18n,omitempty"`
}

// ConfigRequirement declares one environment setting consumed by a tool.
type ConfigRequirement struct {
	Key         string                   `json:"key"`
	Title       string                   `json:"title,omitempty"`
	Description string                   `json:"description,omitempty"`
	Source      string                   `json:"source,omitempty"`
	Required    bool                     `json:"required,omitempty"`
	Secret      bool                     `json:"secret,omitempty"`
	Placeholder string                   `json:"placeholder,omitempty"`
	Default     string                   `json:"default,omitempty"`
	I18n        map[string]LocalizedText `json:"i18n,omitempty"`
	// ValueSchema declares a structured JSON value for generic kernel form rendering.
	ValueSchema json.RawMessage `json:"value_schema,omitempty"`
	UISchema    json.RawMessage `json:"ui_schema,omitempty"`
	ReloadMode  string          `json:"reload_mode,omitempty"` // restart | hot
	When        string          `json:"when,omitempty"`
	Group       string          `json:"group,omitempty"`
	Advanced    bool            `json:"advanced,omitempty"`
}

type ConfigUpdateParams struct {
	Values   map[string]string `json:"values,omitempty"`
	Revision uint64            `json:"revision,omitempty"`
}

type ConfigUpdateResult struct {
	Applied         bool   `json:"applied"`
	RestartRequired bool   `json:"restart_required,omitempty"`
	Message         string `json:"message,omitempty"`
}

func (d ToolDescriptor) Ref() string { return d.Name + "@" + d.Version }

type ExecContext struct {
	TaskID         string            `json:"task_id,omitempty"`
	StepID         string            `json:"step_id,omitempty"`
	EmployeeID     string            `json:"employee_id,omitempty"`
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
	WorkspacePath  string            `json:"workspace_path,omitempty"`
	Aliases        map[string]string `json:"aliases,omitempty"`
	DeadlineMS     int64             `json:"deadline_ms,omitempty"`
	TraceID        string            `json:"trace_id,omitempty"`
	RunID          string            `json:"run_id,omitempty"`
}

type ActionCallParams struct {
	Action     string          `json:"action"`
	Input      json.RawMessage `json:"input,omitempty"`
	PrevOutput json.RawMessage `json:"prev_output,omitempty"`
	Context    *ExecContext    `json:"context,omitempty"`
}

type SchemaResolveParams struct {
	Action       string          `json:"action"`
	PartialInput json.RawMessage `json:"partial_input,omitempty"`
	Context      *ExecContext    `json:"context,omitempty"`
}

type DynamicSchemaResponse struct {
	InputSchema  json.RawMessage `json:"input_schema"`
	OutputSchema json.RawMessage `json:"output_schema,omitempty"`
	ActiveBranch string          `json:"active_branch,omitempty"`
}

type JobParams struct {
	JobID   string       `json:"job_id"`
	Context *ExecContext `json:"context,omitempty"`
}

type PreviewPlan struct {
	Summary string          `json:"summary"`
	Details json.RawMessage `json:"details,omitempty"`
}

type ExecuteOutcome string

const (
	OutcomeCompleted   ExecuteOutcome = "completed"
	OutcomeAsync       ExecuteOutcome = "async"
	OutcomeHumanAssist ExecuteOutcome = "human_assist"
	OutcomeFailed      ExecuteOutcome = "failed"
)

// EvidenceBlock is a business-agnostic structured review item rendered by Studio and remote channels.
// It mirrors louke/internal/contract.EvidenceBlock JSON schema.
type EvidenceBlock struct {
	Type    string         `json:"type"`
	Title   string         `json:"title,omitempty"`
	Content string         `json:"content,omitempty"`
	Lang    string         `json:"lang,omitempty"`
	URL     string         `json:"url,omitempty"`
	Label   string         `json:"label,omitempty"`
	Items   map[string]any `json:"items,omitempty"`
	Digest  string         `json:"digest,omitempty"`
	Mime    string         `json:"mime,omitempty"`
}

type HumanAssistRequest struct {
	Reason         string          `json:"reason"`
	GuardCode      string          `json:"guard_code,omitempty"`
	Instructions   string          `json:"instructions"`
	Evidence       []EvidenceBlock `json:"evidence,omitempty"`
	ResponseSchema json.RawMessage `json:"response_schema,omitempty"`
	Diagnostics    json.RawMessage `json:"diagnostics,omitempty"`
}

type ToolError struct {
	Code      string          `json:"code"`
	Message   string          `json:"message"`
	Retryable bool            `json:"retryable,omitempty"`
	Details   json.RawMessage `json:"details,omitempty"`
}

type ExecuteResult struct {
	Outcome     ExecuteOutcome      `json:"outcome"`
	Output      json.RawMessage     `json:"output,omitempty"`
	AsyncJobID  string              `json:"async_job_id,omitempty"`
	HumanAssist *HumanAssistRequest `json:"human_assist,omitempty"`
	Error       *ToolError          `json:"error,omitempty"`
}

type AsyncJobStatus struct {
	JobID    string          `json:"job_id"`
	State    string          `json:"state"` // running | completed | failed | cancelled
	Progress int             `json:"progress"`
	Message  string          `json:"message,omitempty"`
	Output   json.RawMessage `json:"output,omitempty"`
	Error    string          `json:"error,omitempty"`
}

type VerifyResult struct {
	Status          string          `json:"status"` // pass | fail | unknown
	Evidence        json.RawMessage `json:"evidence,omitempty"`
	RecoveredOutput json.RawMessage `json:"recovered_output,omitempty"`
	Message         string          `json:"message,omitempty"`
}

// Helper constructors for ExecuteResult
func Completed(output any) (ExecuteResult, error) {
	raw, err := json.Marshal(output)
	if err != nil {
		return ExecuteResult{}, err
	}
	return ExecuteResult{Outcome: OutcomeCompleted, Output: raw}, nil
}

func HumanAssist(reason, guardCode, instructions string, diagnostics any, output any) ExecuteResult {
	return HumanAssistWithEvidence(reason, guardCode, instructions, nil, diagnostics, output)
}

func HumanAssistWithEvidence(reason, guardCode, instructions string, evidence []EvidenceBlock, diagnostics any, output any) ExecuteResult {
	var diagRaw, outRaw json.RawMessage
	if diagnostics != nil {
		diagRaw, _ = json.Marshal(diagnostics)
	}
	if output != nil {
		outRaw, _ = json.Marshal(output)
	}
	return ExecuteResult{
		Outcome: OutcomeHumanAssist,
		Output:  outRaw,
		HumanAssist: &HumanAssistRequest{
			Reason:       reason,
			GuardCode:    guardCode,
			Instructions: instructions,
			Evidence:     evidence,
			Diagnostics:  diagRaw,
		},
	}
}

func Failed(code, message string, retryable bool) ExecuteResult {
	return ExecuteResult{
		Outcome: OutcomeFailed,
		Error: &ToolError{
			Code:      code,
			Message:   message,
			Retryable: retryable,
		},
	}
}
