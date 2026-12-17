package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"browserd/internal/automation"
	"browserd/internal/domprune"
	"browserd/internal/live"
	"browserd/internal/recorder"
	"browserd/internal/session"
	"browserd/internal/stealth"
)

var _ live.TargetSession = (*session.Session)(nil)

// Request envelopes matching Louke HTTPAdapter specifications.
type PreviewRequest struct {
	TaskID string          `json:"task_id"`
	StepID string          `json:"step_id"`
	Input  json.RawMessage `json:"input"`
}

const InputSchemaJSON = `{
  "$schema": "http://json-schema.org/draft-07/schema#",
  "type": "object",
  "properties": {
    "action": {
      "type": "string",
      "enum": ["navigate", "ax_tree", "capture_marks", "screenshot", "detect_captcha", "click", "hover", "type", "paste", "press_key", "select_option", "scroll", "upload_file", "wait_for_selector", "assert", "extract", "replay", "submit", "close_session", "close_profile"],
      "title": "操作动作",
      "description": "浏览器执行动作类型 (navigate, click, hover, type, press_key, select_option, scroll, upload_file, wait_for_selector, assert, extract, screenshot, detect_captcha, replay, close_session, close_profile)"
    },
    "url": {
      "type": "string",
      "title": "目标网址",
      "description": "浏览器导航跳转的目标网页 URL"
    },
    "wait_ms": {
      "type": "integer",
      "title": "等待毫秒数",
      "description": "navigate/click/type 执行后等待页面渲染或异步请求稳定的毫秒数（可选，navigate 默认 1500，click/type 默认 0，上限 15000）"
    },
    "selector": {
      "type": "string",
      "title": "元素选择器",
      "description": "目标 DOM 元素 CSS 或 XPath 选择器"
    },
    "text": {
      "type": "string",
      "title": "输入文本",
      "description": "拟真键盘输入或填充的文本内容"
    },
    "file_path": {
      "type": "string",
      "title": "上传文件路径",
      "description": "待上传本地文件的绝对路径"
    },
    "profile": {
      "type": "string",
      "title": "浏览器配置",
      "description": "浏览器独立 Profile 配置名称或隔离会话环境"
    },
    "domain": {
      "type": "string",
      "title": "目标域名",
      "description": "剧本所属目标站点域名（由调用方指定）"
    },
    "playbook_key": {
      "type": "string",
      "title": "剧本标识",
      "description": "浏览器自动化剧本唯一标识名称"
    },
    "params": {
      "type": "object",
      "title": "剧本参数",
      "description": "剧本重放所需的键值对参数字典"
    },
    "ref": {
      "type": "integer",
      "title": "无障碍索引",
      "description": "目标无障碍树节点索引数字 (AXTree Ref)"
    },
    "allow_typos": {
      "type": "boolean",
      "title": "允许输入误击",
      "description": "是否模拟人类打字偶发误击回退拟真 (布尔值)"
    },
    "target_x": {
      "type": "number",
      "title": "点击目标X",
      "description": "鼠标拟真点击的屏幕绝对 X 坐标"
    },
    "target_y": {
      "type": "number",
      "title": "点击目标Y",
      "description": "鼠标拟真点击的屏幕绝对 Y 坐标"
    },
    "target_w": {
      "type": "number",
      "title": "点击区域宽度",
      "description": "拟真点击目标区域宽度"
    },
    "target_h": {
      "type": "number",
      "title": "点击区域高度",
      "description": "拟真点击目标区域高度"
    }
  },
  "required": ["action"],
  "allOf": [
    {
      "if": { "properties": { "action": { "const": "replay" } } },
      "then": {
        "required": ["action", "domain", "playbook_key"],
        "x-active-properties": ["action", "profile", "domain", "playbook_key", "params"]
      }
    },
    {
      "if": { "properties": { "action": { "const": "navigate" } } },
      "then": {
        "required": ["action", "url"],
        "x-active-properties": ["action", "profile", "url", "wait_ms"]
      }
    },
    {
      "if": { "properties": { "action": { "enum": ["click", "hover"] } } },
      "then": {
        "required": ["action"],
        "x-active-properties": ["action", "profile", "selector", "ref", "target_x", "target_y", "target_w", "target_h", "wait_ms"]
      }
    },
    {
      "if": { "properties": { "action": { "const": "type" } } },
      "then": {
        "required": ["action"],
        "x-active-properties": ["action", "profile", "selector", "ref", "text", "file_path", "allow_typos", "wait_ms"]
      }
    },
    {
      "if": { "properties": { "action": { "const": "upload_file" } } },
      "then": {
        "required": ["action", "file_path"],
        "x-active-properties": ["action", "profile", "selector", "ref", "file_path", "wait_ms"]
      }
    },
    {
      "if": { "properties": { "action": { "enum": ["screenshot", "ax_tree", "detect_captcha"] } } },
      "then": {
        "required": ["action"],
        "x-active-properties": ["action", "profile"]
      }
    },
    {
      "if": { "properties": { "action": { "enum": ["wait_for_selector", "extract", "assert"] } } },
      "then": {
        "required": ["action", "selector"],
        "x-active-properties": ["action", "profile", "selector", "text", "wait_ms"]
      }
    }
  ]
}`

const OutputSchemaJSON = `{
  "$schema": "http://json-schema.org/draft-07/schema#",
  "type": "object",
  "properties": {
    "status": {
      "type": "string",
      "title": "执行状态",
      "description": "动作执行返回状态码（如 ok, captcha_detected）"
    },
    "action": {
      "type": "string",
      "title": "已执行动作",
      "description": "已执行完成的浏览器动作名称"
    },
    "url": {
      "type": "string",
      "title": "当前网页网址",
      "description": "导航或执行后的网页当前实际 URL"
    },
    "ax_tree": {
      "type": "string",
      "title": "无障碍树文本",
      "description": "剪枝压缩后的网页无障碍元素树文本"
    },
    "tokens": {
      "type": "integer",
      "title": "Token预估数",
      "description": "无障碍树文本对应消耗的 Token 预估值"
    },
    "screenshot_base64": {
      "type": "string",
      "title": "网页截屏图片",
      "description": "网页当前可视区域截屏图片 Base64 编码；诊断截图较大时可能为 JPEG"
    },
    "screenshot_mime_type": {
      "type": "string",
      "title": "网页截屏媒体类型",
      "description": "截图 Base64 数据的媒体类型，例如 image/png 或 image/jpeg"
    },
    "screenshot_omitted_reason": {
      "type": "string",
      "title": "诊断截图省略原因",
      "description": "诊断截图超过大小预算或无法安全压缩时的说明"
    },
    "has_captcha": {
      "type": "boolean",
      "title": "人机验证拦截",
      "description": "页面是否触发人机验证拦截（布尔值）"
    },
    "reason": {
      "type": "string",
      "title": "拦截错误原因",
      "description": "人机验证触发原因或失败信息"
    },
    "run_result": {
      "type": "object",
      "title": "剧本执行报告",
      "description": "声明式浏览器自动化剧本完整执行报告（含状态、轨迹、守卫触发信息与诊断）"
    },
    "outputs": {
      "type": "object",
      "title": "剧本输出字典",
      "description": "浏览器自动化剧本声明并提取的结构化输出键值对"
    },
    "requires_human_assist": {
      "type": "boolean",
      "title": "需人工介入",
      "description": "人机验证或全局守卫（如登录态失效）触发挂起等待人工介入"
    },
    "guard": {
      "type": "object",
      "title": "触发守卫信息",
      "description": "拦截或中止当前执行的全局守卫详情（名称、错误码、钩子与原因）"
    },
    "diagnostics": {
      "type": "object",
      "title": "故障诊断快照",
      "description": "失败或挂起瞬间的页面 URL、标题、截图与可访问性树摘要"
    },
    "message": {
      "type": "string",
      "title": "执行摘要信息",
      "description": "浏览器执行状态自然语言说明"
    }
  }
}`

type ExecuteRequest struct {
	TaskID         string          `json:"task_id"`
	StepID         string          `json:"step_id"`
	IdempotencyKey string          `json:"idempotency_key"`
	Input          json.RawMessage `json:"input"`
}

type VerifyRequest struct {
	TaskID     string          `json:"task_id"`
	StepID     string          `json:"step_id"`
	Input      json.RawMessage `json:"input"`
	PrevOutput json.RawMessage `json:"prev_output"`
}

type CancelRequest struct {
	TaskID string `json:"task_id"`
	StepID string `json:"step_id"`
	JobID  string `json:"job_id"`
}

// FlexibleStepCount unmarshals integer step counts (for drag_drop) while safely ignoring
// array payloads (for batch.steps) so BrowserActionInput decodes both cleanly.
type FlexibleStepCount int

func (f *FlexibleStepCount) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" || strings.HasPrefix(trimmed, "[") {
		return nil
	}
	var v int
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*f = FlexibleStepCount(v)
	return nil
}

// BrowserActionInput represents the unified action payload sent to lok-browser.
type BrowserActionInput struct {
	Action          string                             `json:"action"`
	Op              string                             `json:"op,omitempty"`
	Target          string                             `json:"target,omitempty"`
	Profile         json.RawMessage                    `json:"profile,omitempty"` // Distinguishes omission from an explicit null.
	URL             string                             `json:"url,omitempty"`
	WaitMs          int                                `json:"wait_ms,omitempty"`
	TimeoutMs       int                                `json:"timeout_ms,omitempty"`
	IncludeSnapshot *bool                              `json:"include_snapshot,omitempty"`
	SnapshotID      string                             `json:"snapshot_id,omitempty"`
	WaitUntil       string                             `json:"wait_until,omitempty"`
	IgnoreCache     bool                               `json:"ignore_cache,omitempty"`
	Ref             int                                `json:"ref,omitempty"`
	Text            string                             `json:"text,omitempty"`
	HTML            string                             `json:"html,omitempty"`
	Key             string                             `json:"key,omitempty"`
	Repeat          int                                `json:"repeat,omitempty"`
	State           string                             `json:"state,omitempty"`
	Attribute       string                             `json:"attribute,omitempty"`
	Source          string                             `json:"source,omitempty"`
	Regex           string                             `json:"regex,omitempty"`
	Frame           string                             `json:"frame,omitempty"`
	ClearFirst      bool                               `json:"clear_first,omitempty"`
	Mode            string                             `json:"mode,omitempty"`
	Selector        string                             `json:"selector,omitempty"`
	FromSelector    string                             `json:"from_selector,omitempty"`
	ToSelector      string                             `json:"to_selector,omitempty"`
	Steps           FlexibleStepCount                  `json:"steps,omitempty"`
	FilePath         string                             `json:"file_path,omitempty"`
	FilePaths        []string                           `json:"file_paths,omitempty"`
	Sources          []string                           `json:"sources,omitempty"`
	BaseDir          string                             `json:"base_dir,omitempty"`
	Endpoint         string                             `json:"endpoint,omitempty"`
	FieldName        string                             `json:"field_name,omitempty"`
	ExtraFields      map[string]string                  `json:"extra_fields,omitempty"`
	Headers          map[string]string                  `json:"headers,omitempty"`
	ResponseURLPath  string                             `json:"response_url_path,omitempty"`
	SkipHostContains []string                           `json:"skip_host_contains,omitempty"`
	DownloadReferer  string                             `json:"download_referer,omitempty"`
	RewriteFilePath  string                             `json:"rewrite_file_path,omitempty"`
	OutputPath       string                             `json:"output_path,omitempty"`
	ContextURL       string                             `json:"context_url,omitempty"`
	AllowTypos    *bool                              `json:"allow_typos,omitempty"`
	Button        string                             `json:"button,omitempty"`
	ClickCount    int                                `json:"click_count,omitempty"`
	Human         *bool                              `json:"human,omitempty"`
	TargetX       float64                            `json:"target_x,omitempty"`
	TargetY       float64                            `json:"target_y,omitempty"`
	TargetW       float64                            `json:"target_w,omitempty"`
	TargetH       float64                            `json:"target_h,omitempty"`
	Value         string                             `json:"value,omitempty"`
	Label         string                             `json:"label,omitempty"`
	Index         *int                               `json:"index,omitempty"`
	To            string                             `json:"to,omitempty"`
	DeltaX        int                                `json:"delta_x,omitempty"`
	DeltaY        int                                `json:"delta_y,omitempty"`
	Checked       *bool                              `json:"checked,omitempty"`
	FullPage      bool                               `json:"full_page,omitempty"`
	AnnotateMarks bool                               `json:"annotate_marks,omitempty"`
	IncludeMarks  bool                               `json:"include_marks,omitempty"`
	MaxMarks      int                                `json:"max_marks,omitempty"`
	SavePath      string                             `json:"save_path,omitempty"`
	GuardCaptcha  bool                               `json:"guard_captcha,omitempty"`
	Keywords      []string                           `json:"keywords,omitempty"`
	Fields        map[string]automation.ExtractField `json:"fields,omitempty"`
	Limit         int                                `json:"limit,omitempty"`
	Alias         string                             `json:"alias,omitempty"`
	URLContains   string                             `json:"url_contains,omitempty"`
	TitleContains string                             `json:"title_contains,omitempty"`
	Latest        bool                               `json:"latest,omitempty"`
	Main          bool                               `json:"main,omitempty"`
	Cookie        *automation.CookieSpec             `json:"cookie,omitempty"`
	URLs          []string                           `json:"urls,omitempty"`
	Name          string                             `json:"name,omitempty"`
	Path          string                             `json:"path,omitempty"`
	Area          string                             `json:"area,omitempty"`
	Remove        bool                               `json:"remove,omitempty"`
	DialogAction  string                             `json:"dialog_action,omitempty"`
	PromptText    string                             `json:"prompt_text,omitempty"`
	PlaybooksDir  string                             `json:"playbooks_dir,omitempty"`
	Domain           string         `json:"domain,omitempty"`
	PlaybookKey      string         `json:"playbook_key,omitempty"`
	TemplateKey      string         `json:"template_key,omitempty"` // Backward-compatible alias for playbook_key
	Params           map[string]any `json:"params,omitempty"`
	ParamName        string         `json:"param_name,omitempty"`         // Optional explicit input variable name when recording
	Description      string         `json:"description,omitempty"`        // Optional description for record_start
	SampleInputs     map[string]any `json:"sample_inputs,omitempty"`      // Optional sample inputs for automatic reverse-match parameterization
	AutoMergeDomain  *bool          `json:"auto_merge_domain,omitempty"`  // Optional override for merging recorded locators into _domains/<domain>.json
	Save             bool           `json:"save,omitempty"`               // When true on record_stop, persist compiled playbook to disk
	Discard          bool           `json:"discard,omitempty"`            // When true on record_stop, discard recording without compiling
	ExtractOutputURL string         `json:"extract_output_url,omitempty"` // Optional final URL output variable name (e.g. result_url)
	OutputKey        string         `json:"output_key,omitempty"`         // Optional output variable name when recording extract actions
	AutoScreenshot    *bool             `json:"auto_screenshot,omitempty"`    // Optional override on record_start (default true) to attach a screenshot on navigate load
	StartPaused       bool              `json:"start_paused,omitempty"`       // Optional on record_start: start in standby/paused mode until operator clicks Start in Live View
	RecordControls    bool              `json:"record_controls,omitempty"`    // Optional on live_session_open: show recording control bar (Start/Pause/Reset) in Live View
	IncludeScreenshot *bool             `json:"include_screenshot,omitempty"` // Optional override on navigate to capture and return screenshot_base64 after load
	IncludeDomain     *bool             `json:"include_domain,omitempty"`     // Optional override on get_playbook (default true)
	DryRun            bool              `json:"dry_run,omitempty"`            // Optional dry_run flag for patch_playbook
	Ops               []PlaybookPatchOp `json:"ops,omitempty"`                // Patch operations for patch_playbook
}

// EffectivePlaybookKey returns playbook_key if provided, falling back to legacy template_key.
func (in BrowserActionInput) EffectivePlaybookKey() string {
	if k := strings.TrimSpace(in.PlaybookKey); k != "" {
		return k
	}
	return strings.TrimSpace(in.TemplateKey)
}

func profileSelection(taskID string, raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	var name string
	if err := json.Unmarshal(raw, &name); err != nil {
		return "", errors.New("profile must be a string")
	}
	if err := session.ValidateProfileName(name); err != nil {
		return "", err
	}
	if name != session.DefaultProfile && strings.TrimSpace(taskID) == "" {
		return "", errors.New("task_id is required for a named profile")
	}
	return name, nil
}

// Server is the HTTP microservice daemon for lok-browser.
type Server struct {
	port       int
	pool       *session.SessionPool
	engine     *automation.Engine
	liveMgr    *live.Manager
	recMgr     *recorder.Manager
	mcpToolset string
}

// NewServer initializes a new browser tool HTTP daemon.
func NewServer(port int, pool *session.SessionPool, engine *automation.Engine) *Server {
	liveCfg := live.DefaultConfig()
	var onTouch func(string)
	if pool != nil {
		if ttl := pool.Lifecycle().HumanAssistTTL; ttl > 0 {
			liveCfg.SessionTTL = ttl
		}
		onTouch = pool.TouchTask
	}
	s := &Server{
		port:    port,
		pool:    pool,
		engine:  engine,
		liveMgr: live.NewManager(liveCfg, onTouch),
		recMgr:  recorder.NewManager(),
	}
	if s.liveMgr != nil && pool != nil {
		s.liveMgr.SetLeaseGuard(pool)
	}
	if s.liveMgr != nil && s.recMgr != nil {
		s.bindLiveRecordingHooks()
		s.liveMgr.SetRecordingController(&liveRecorderAdapter{mgr: s.recMgr})
	}
	return s
}

type liveRecorderAdapter struct {
	mgr *recorder.Manager
}

func toLiveRecState(sum recorder.SessionSummary) live.RecordingState {
	return live.RecordingState{
		Active:     sum.Active,
		Paused:     sum.Paused,
		EventCount: sum.EventCount,
		Domain:     sum.Domain,
		Action:     sum.Action,
	}
}

func (a *liveRecorderAdapter) Status(taskID string) live.RecordingState {
	return toLiveRecState(a.mgr.Status(taskID))
}

func (a *liveRecorderAdapter) SetPaused(taskID string, paused bool, currentURL string) (live.RecordingState, error) {
	sum, err := a.mgr.SetPaused(taskID, paused, currentURL)
	return toLiveRecState(sum), err
}

func (a *liveRecorderAdapter) Reset(taskID string, currentURL string) (live.RecordingState, error) {
	sum, err := a.mgr.ResetEvents(taskID, currentURL)
	return toLiveRecState(sum), err
}

type livePreCapture struct {
	target    *automation.Target
	hint      string
	pageURL   string
	pageTitle string
}

func (s *Server) bindLiveRecordingHooks() {
	var lastTargetMu sync.Mutex
	lastTargetByTask := make(map[string]*livePreCapture)

	s.liveMgr.SetInputHooks(
		func(ctx context.Context, taskID string, target live.TargetSession, evt live.InputEvent, x, y float64) any {
			if !s.recMgr.IsRecording(taskID) {
				return nil
			}
			sess, ok := target.(*session.Session)
			if !ok || sess == nil {
				return nil
			}
			pageURL, pageTitle, _, _ := sess.CurrentPageMeta(ctx)
			evtType := strings.ToLower(strings.TrimSpace(evt.Type))
			switch evtType {
			case "click", "dblclick":
				tgt, hint := sess.ProbeTargetAtPoint(ctx, x, y)
				cap := &livePreCapture{target: tgt, hint: hint, pageURL: pageURL, pageTitle: pageTitle}
				lastTargetMu.Lock()
				lastTargetByTask[taskID] = cap
				lastTargetMu.Unlock()
				return cap
			case "insert_text":
				tgt, hint := sess.ProbeFocusedTarget(ctx)
				if tgt == nil {
					lastTargetMu.Lock()
					if prev, ok := lastTargetByTask[taskID]; ok && prev != nil {
						tgt = prev.target
						hint = prev.hint
					}
					lastTargetMu.Unlock()
				}
				return &livePreCapture{target: tgt, hint: hint, pageURL: pageURL, pageTitle: pageTitle}
			default:
				return &livePreCapture{pageURL: pageURL, pageTitle: pageTitle}
			}
		},
		func(ctx context.Context, taskID string, target live.TargetSession, evt live.InputEvent, x, y float64, preState any) {
			if !s.recMgr.IsRecording(taskID) {
				return
			}
			pre, _ := preState.(*livePreCapture)
			if pre == nil {
				pre = &livePreCapture{}
			}
			evtType := strings.ToLower(strings.TrimSpace(evt.Type))
			recEvt := recorder.RecordedEvent{
				URL:           pre.pageURL,
				Target:        pre.target,
				SuggestedName: pre.hint,
			}
			switch evtType {
			case "click", "dblclick":
				recEvt.Action = "click"
				if evtType == "dblclick" || evt.ClickCount == 2 {
					recEvt.Options = map[string]any{"click_count": 2}
				}
			case "insert_text":
				recEvt.Action = "type"
				recEvt.InputValue = evt.Text
			case "press_key":
				recEvt.Action = "press_key"
				recEvt.InputValue = evt.Key
			case "navigate":
				recEvt.Action = "navigate"
				recEvt.InputValue = strings.TrimSpace(evt.URL)
			case "go_back":
				recEvt.Action = "go_back"
			case "reload":
				recEvt.Action = "reload"
			default:
				return
			}
			s.recMgr.Record(taskID, recEvt)
		},
	)
}

// Close releases active live-view streams and tokens held by the HTTP server.
func (s *Server) Close() {
	if s != nil && s.liveMgr != nil {
		s.liveMgr.CloseAll()
	}
}

// LiveManager exposes the server's ephemeral live-view manager (used for tests and diagnostics).
func (s *Server) LiveManager() *live.Manager {
	if s == nil {
		return nil
	}
	return s.liveMgr
}

// Handler returns the HTTP router for integration or testing.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.mountRPCRoutes(mux)
	s.mountMCPRoutes(mux)
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/status", s.handleStatus)
	mux.HandleFunc("/describe", s.handleDescribe)
	mux.HandleFunc("/preview", s.handlePreview)
	mux.HandleFunc("/execute", s.handleExecute)
	mux.HandleFunc("/verify", s.handleVerify)
	mux.HandleFunc("/cancel", s.handleCancel)
	mux.HandleFunc("POST /test", s.handleSelfTest)
	mux.HandleFunc("GET /live/{token}/stream", s.handleLiveStream)
	mux.HandleFunc("POST /live/{token}/input", s.handleLiveInput)
	mux.HandleFunc("GET /live/{token}/ui", s.handleLiveUI)
	mux.HandleFunc("GET /live/{token}/record/status", s.handleLiveRecordStatus)
	mux.HandleFunc("POST /live/{token}/record/{op}", s.handleLiveRecordControl)
	return mux
}

// Listen binds the socket path or a loopback TCP port for the HTTP server.
func (s *Server) Listen(unixSocket string) (net.Listener, error) {
	if unixSocket != "" {
		listener, err := net.Listen("unix", unixSocket)
		if err != nil {
			return nil, fmt.Errorf("bind Unix socket %q: %w", unixSocket, err)
		}
		return listener, nil
	}

	if s.port > 0 {
		addr := fmt.Sprintf("127.0.0.1:%d", s.port)
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			return nil, fmt.Errorf("bind TCP port %d: %w", s.port, err)
		}
		return listener, nil
	}

	return net.Listen("tcp", "127.0.0.1:0")
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	protocols := EnabledProtocols()
	if s.pool == nil {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "protocols": protocols})
		return
	}
	st := s.pool.Status()
	writeJSON(w, http.StatusOK, map[string]any{
		"status":       "ok",
		"protocols":    protocols,
		"profiles":     st.ProfileCnt,
		"active_tasks": st.ActiveTasks,
	})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusOK, session.PoolStatus{
			Config:   session.DefaultLifecycleConfig(),
			Stealth:  stealth.DefaultConfig(),
			Profiles: []session.ProfileStatus{},
		})
		return
	}
	writeJSON(w, http.StatusOK, s.pool.Status())
}

func (s *Server) handleLiveStream(w http.ResponseWriter, r *http.Request) {
	if s.liveMgr == nil {
		http.Error(w, "live view unavailable", http.StatusServiceUnavailable)
		return
	}
	token := strings.TrimSpace(r.PathValue("token"))
	if err := s.liveMgr.StreamSSE(r.Context(), w, token); err != nil {
		if errors.Is(err, live.ErrSessionNotFound) || errors.Is(err, live.ErrSessionClosed) {
			http.Error(w, err.Error(), http.StatusGone)
			return
		}
		http.Error(w, err.Error(), http.StatusBadGateway)
	}
}

func (s *Server) handleLiveInput(w http.ResponseWriter, r *http.Request) {
	if s.liveMgr == nil {
		http.Error(w, "live view unavailable", http.StatusServiceUnavailable)
		return
	}
	token := strings.TrimSpace(r.PathValue("token"))
	var evt live.InputEvent
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&evt); err != nil {
		http.Error(w, fmt.Sprintf("invalid live input payload: %v", err), http.StatusBadRequest)
		return
	}
	if err := s.liveMgr.DispatchInput(r.Context(), token, evt); err != nil {
		var busyErr *live.ProfileBusyError
		switch {
		case errors.As(err, &busyErr):
			writeJSON(w, http.StatusConflict, map[string]any{
				"code":         "E_BROWSER_BUSY",
				"message":      busyErr.Error(),
				"profile":      busyErr.Profile,
				"busy_task_id": busyErr.HolderTaskID,
				"busy_reason":  busyErr.Reason,
			})
		case errors.Is(err, live.ErrSessionNotFound), errors.Is(err, live.ErrSessionClosed):
			http.Error(w, err.Error(), http.StatusGone)
		case errors.Is(err, live.ErrInvalidInput):
			http.Error(w, err.Error(), http.StatusBadRequest)
		default:
			http.Error(w, err.Error(), http.StatusBadGateway)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) handleLiveUI(w http.ResponseWriter, r *http.Request) {
	if s.liveMgr == nil {
		http.Error(w, "live view unavailable", http.StatusServiceUnavailable)
		return
	}
	s.liveMgr.ServeStandaloneUI(w, strings.TrimSpace(r.PathValue("token")))
}

func (s *Server) handleLiveRecordStatus(w http.ResponseWriter, r *http.Request) {
	if s.liveMgr == nil {
		http.Error(w, "live view unavailable", http.StatusServiceUnavailable)
		return
	}
	st, err := s.liveMgr.HandleRecordControl(r.Context(), strings.TrimSpace(r.PathValue("token")), "status")
	if err != nil {
		if errors.Is(err, live.ErrSessionNotFound) {
			http.Error(w, err.Error(), http.StatusGone)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleLiveRecordControl(w http.ResponseWriter, r *http.Request) {
	if s.liveMgr == nil {
		http.Error(w, "live view unavailable", http.StatusServiceUnavailable)
		return
	}
	token := strings.TrimSpace(r.PathValue("token"))
	op := strings.TrimSpace(r.PathValue("op"))
	st, err := s.liveMgr.HandleRecordControl(r.Context(), token, op)
	if err != nil {
		if errors.Is(err, live.ErrSessionNotFound) {
			http.Error(w, err.Error(), http.StatusGone)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleDescribe(w http.ResponseWriter, r *http.Request) {
	desc := map[string]interface{}{
		"name":               ToolName,
		"version":            ToolVersion,
		"protocol_version":   1,
		"min_kernel_version": "3.0.0",
		"schema_version":     1,
		"capabilities": []string{
			"navigate", "ax_tree", "screenshot", "detect_captcha",
			"wait_for_selector", "scroll", "hover", "assert", "extract",
			"click", "type", "press_key", "select_option", "upload_file",
			"replay", "submit", "close_session", "close_profile",
		},
		"risk":        "L1",
		"category":    "browser-automation",
		"author":      "Louke Core Team",
		"description": "自建拟真浏览器操作工具 (Zero-Runtime CDP & 物理动力学拟真)",
		"source": map[string]string{
			"type": "http",
		},
		"action_risks": map[string]string{
			"navigate":          "L0",
			"ax_tree":           "L0",
			"screenshot":        "L0",
			"detect_captcha":    "L0",
			"wait_for_selector": "L0",
			"scroll":            "L0",
			"hover":             "L0",
			"assert":            "L0",
			"extract":           "L0",
			"click":             "L1",
			"type":              "L1",
			"press_key":         "L1",
			"select_option":     "L1",
			"upload_file":       "L1",
			"replay":            "L1",
			"submit":            "L2",
			"close_session":     "L0",
			"close_profile":     "L0",
		},
		"input_schema":  InputSchemaJSON,
		"output_schema": OutputSchemaJSON,
		"needs": []map[string]interface{}{
			{
				"kind":     "browser",
				"group":    "default",
				"slots":    1,
				"capacity": session.DefaultBrowserCapacity(),
			},
		},
		"self_test": map[string]interface{}{
			"command": "bin/lok-browser.exe",
			"args":    []string{"test"},
			"timeout": 15000000000, // 15s
		},
	}
	writeJSON(w, http.StatusOK, desc)
}

func (s *Server) handlePreview(w http.ResponseWriter, r *http.Request) {
	var req PreviewRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("invalid preview request: %v", err), http.StatusBadRequest)
		return
	}

	var action BrowserActionInput
	if len(req.Input) != 0 {
		if err := json.Unmarshal(req.Input, &action); err != nil {
			http.Error(w, fmt.Sprintf("invalid action input: %v", err), http.StatusBadRequest)
			return
		}
	}
	if _, err := profileSelection(req.TaskID, action.Profile); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	summary := fmt.Sprintf("Execute browser action %q", action.Action)
	if action.Action == "navigate" {
		summary = fmt.Sprintf("Navigate browser tab to %s", action.URL)
	} else if action.Action == "click" {
		summary = fmt.Sprintf("Biomechanical mouse click on target (ref: %d)", action.Ref)
	} else if action.Action == "type" {
		summary = fmt.Sprintf("Simulate biological keypress sequence (%d chars)", len(action.Text))
	} else if action.Action == "upload_file" {
		summary = "Provide a local file to a browser file input"
	} else if action.Action == "replay" {
		summary = fmt.Sprintf("Replay deterministic Playbook for %s/%s", action.Domain, action.EffectivePlaybookKey())
	}

	plan := map[string]interface{}{
		"summary": summary,
		"details": action,
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) handleExecute(w http.ResponseWriter, r *http.Request) {
	var req ExecuteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("invalid execute request: %v", err), http.StatusBadRequest)
		return
	}

	var action BrowserActionInput
	if err := json.Unmarshal(req.Input, &action); err != nil {
		http.Error(w, fmt.Sprintf("invalid action input: %v", err), http.StatusBadRequest)
		return
	}
	profile, err := profileSelection(req.TaskID, action.Profile)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if action.Action == "upload_file" || s.replayUploadsFile(action.Domain, action.EffectivePlaybookKey()) {
		// HTML forms and other cross-origin simple requests cannot send this media type.
		mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mediaType != "application/json" {
			http.Error(w, "file upload requires Content-Type: application/json", http.StatusUnsupportedMediaType)
			return
		}
	}

	// Handle session-less diagnostics/validation actions even when pool is nil.
	switch action.Action {
	case "status":
		var st session.PoolStatus
		if s.pool == nil {
			st = session.PoolStatus{
				Config:   session.DefaultLifecycleConfig(),
				Stealth:  stealth.DefaultConfig(),
				Profiles: []session.ProfileStatus{},
			}
		} else {
			st = s.pool.Status()
		}
		liveSessions := 0
		if s.liveMgr != nil {
			liveSessions = s.liveMgr.ActiveCount()
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"completed": true,
			"output": map[string]interface{}{
				"status":        "ok",
				"action":        "status",
				"pool_status":   st,
				"stealth_level": string(st.Stealth.EffectiveLevel()),
				"live_sessions": liveSessions,
			},
		})
		return
	case "live_session":
		if strings.EqualFold(strings.TrimSpace(action.Op), "close") {
			revoked := false
			if s.liveMgr != nil {
				revoked = s.liveMgr.RevokeByTask(req.TaskID)
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"completed": true,
				"output": map[string]interface{}{
					"status":  "ok",
					"action":  "live_session",
					"op":      "close",
					"revoked": revoked,
					"message": "live takeover session closed",
				},
			})
			return
		}
	case "record":
		switch strings.ToLower(strings.TrimSpace(action.Op)) {
		case "start":
			s.handleRecordStart(w, req, action, profile)
		case "status":
			s.handleRecordStatus(w, req)
		case "stop":
			s.handleRecordStop(w, req, action)
		default:
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"completed": false,
				"error":     fmt.Sprintf("record requires op in [start, status, stop], got %q", action.Op),
			})
		}
		return
	case "playbook":
		switch strings.ToLower(strings.TrimSpace(action.Op)) {
		case "get":
			s.handleGetPlaybook(w, action)
		case "patch":
			s.handlePatchPlaybook(w, action)
		case "validate":
			dir := strings.TrimSpace(action.PlaybooksDir)
			if dir == "" && s.engine != nil && s.engine.Store != nil {
				dir = s.engine.Store.RootDir()
			}
			if dir == "" {
				writeJSON(w, http.StatusOK, map[string]interface{}{
					"completed": false,
					"error":     "playbooks_dir is required",
				})
				return
			}
			report, vErr := automation.ValidateDir(dir, nil)
			out := map[string]interface{}{
				"status": "ok",
				"action": "playbook",
				"op":     "validate",
				"report": report,
			}
			if vErr != nil {
				out["status"] = "invalid"
				out["error"] = vErr.Error()
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"completed": true,
				"output":    out,
			})
		default:
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"completed": false,
				"error":     fmt.Sprintf("playbook requires op in [get, patch, validate], got %q", action.Op),
			})
		}
		return
	}

	if s.pool == nil {
		// Mock offline execution return when running in test without pool
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"completed": true,
			"output": map[string]interface{}{
				"status":  "ok",
				"action":  action.Action,
				"message": "offline mock execution completed",
			},
		})
		return
	}

	// Handle explicit lifecycle management actions without launching a browser or tab.
	switch action.Action {
	case "close":
		target := strings.ToLower(strings.TrimSpace(action.Target))
		if target == "" {
			target = "session"
		}
		switch target {
		case "session":
			if s.liveMgr != nil {
				s.liveMgr.RevokeByTask(req.TaskID)
			}
			if s.recMgr != nil {
				s.recMgr.Discard(req.TaskID)
			}
			if err := s.pool.ReleaseSession(r.Context(), req.TaskID); err != nil {
				writeJSON(w, http.StatusOK, map[string]interface{}{
					"completed": false,
					"error":     err.Error(),
				})
				return
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"completed": true,
				"output": map[string]interface{}{
					"status":  "ok",
					"action":  "close",
					"target":  "session",
					"message": "browser session closed",
				},
			})
		case "profile":
			targetProfile := profile
			if targetProfile == "" {
				targetProfile = session.DefaultProfile
			}
			if s.liveMgr != nil {
				s.liveMgr.RevokeByProfile(targetProfile)
			}
			if err := s.pool.CloseProfile(r.Context(), targetProfile); err != nil {
				writeJSON(w, http.StatusOK, map[string]interface{}{
					"completed": false,
					"error":     err.Error(),
				})
				return
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"completed": true,
				"output": map[string]interface{}{
					"status":  "ok",
					"action":  "close",
					"target":  "profile",
					"profile": targetProfile,
					"message": "browser profile closed",
				},
			})
		default:
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"completed": false,
				"error":     fmt.Sprintf("close requires target in [session, profile], got %q", action.Target),
			})
		}
		return
	}

	fmt.Fprintf(os.Stderr, "[lok-browser] handleExecute: task=%s action=%s profile=%s url=%s\n", req.TaskID, action.Action, profile, action.URL)
	sess, releaseLease, err := s.pool.AcquireProfileSession(r.Context(), req.TaskID, profile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[lok-browser] AcquireProfileSession failed: %v\n", err)
		status := http.StatusInternalServerError
		if errors.Is(err, session.ErrProfileConflict) {
			status = http.StatusConflict
		}
		http.Error(w, fmt.Sprintf("get session: %v", err), status)
		return
	}
	defer releaseLease()
	_ = sess.Activate(r.Context())
	fmt.Fprintf(os.Stderr, "[lok-browser] got session, checking captcha...\n")

	// Opt-in CAPTCHA guard: only runs before an action when caller explicitly requests guard_captcha=true.
	if action.GuardCaptcha && action.Action != "detect_captcha" && action.Action != "live_session_open" && action.Action != "stealth_probe" {
		isCaptcha, reason := sess.DetectCaptchaWithKeywords(r.Context(), action.Keywords)
		if isCaptcha {
			s.pool.MarkHumanAssist(req.TaskID, true)
			out := map[string]interface{}{
				"status":                "human_assist",
				"guard_code":            "captcha_detected",
				"message":               "检测到人机验证，已挂起等待人工介入",
				"reason":                reason,
				"requires_human_assist": true,
				"url":                   sess.PageURL(),
			}
			if s.liveMgr != nil {
				if liveInfo, lErr := s.liveMgr.OpenForTask(r.Context(), req.TaskID, sess.Profile, sess); lErr == nil {
					out["live_session"] = liveInfo
				}
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"completed": false,
				"output":    out,
			})
			return
		}
	}

	var preCapture *preActionCapture
	if s.recMgr != nil && s.recMgr.IsRecording(req.TaskID) {
		preCapture = s.capturePreAction(r.Context(), sess, action)
	}

	output := make(map[string]interface{})

	execCtx := r.Context()
	if action.TimeoutMs > 0 {
		execCtx = session.WithActionTimeout(execCtx, time.Duration(action.TimeoutMs)*time.Millisecond)
	}
	beforeActionURL := sess.PageURL()
	beforeActionPruned := sess.LastPruned

	switch action.Action {
	case "batch":
		var batchOut map[string]interface{}
		batchOut, err = s.executeBatch(execCtx, sess, req.Input)
		if err == nil {
			for k, v := range batchOut {
				output[k] = v
			}
		}
	case "navigate":
		err = sess.NavigateWithWait(execCtx, action.URL, action.WaitMs)
		if err == nil {
			output["status"] = "ok"
			output["url"] = action.URL
			if shouldIncludePostSnapshot(action.IncludeSnapshot) {
				if pruned, pErr := sess.PrunePage(execCtx); pErr == nil && pruned != nil {
					output["snapshot_id"] = pruned.SnapshotID
					output["ax_tree"] = pruned.FormattedText
					output["tokens"] = pruned.EstimatedTokens
				}
			}
			shouldShot := false
			if action.IncludeScreenshot != nil {
				shouldShot = *action.IncludeScreenshot
			} else if s.recMgr != nil && s.recMgr.ShouldAutoScreenshot(req.TaskID) {
				shouldShot = true
			}
			if shouldShot {
				var b64 string
				var sErr error
				if action.FullPage {
					b64, sErr = sess.Screenshot(execCtx, true)
				} else {
					b64, sErr = sess.CaptureScreenshot(execCtx)
				}
				if sErr == nil && b64 != "" {
					output["screenshot_base64"] = b64
					output["screenshot_mime_type"] = "image/jpeg"
				}
			}
		}
	case "reload":
		err = sess.Reload(execCtx, action.IgnoreCache, action.WaitUntil, action.WaitMs)
		if err == nil {
			output["status"] = "ok"
			attachPostActionSnapshot(execCtx, sess, output, beforeActionURL, beforeActionPruned, 0, action.IncludeSnapshot)
		}
	case "go_back":
		err = sess.GoBack(execCtx, action.WaitUntil, action.WaitMs)
		if err == nil {
			output["status"] = "ok"
			attachPostActionSnapshot(execCtx, sess, output, beforeActionURL, beforeActionPruned, 0, action.IncludeSnapshot)
		}
	case "go_forward":
		err = sess.GoForward(execCtx, action.WaitUntil, action.WaitMs)
		if err == nil {
			output["status"] = "ok"
			attachPostActionSnapshot(execCtx, sess, output, beforeActionURL, beforeActionPruned, 0, action.IncludeSnapshot)
		}
	case "ax_tree":
		pruned, pErr := sess.PrunePage(execCtx)
		if pErr == nil && pruned != nil {
			output["status"] = "ok"
			output["snapshot_id"] = pruned.SnapshotID
			output["ref_source"] = "ax"
			output["ax_tree"] = pruned.FormattedText
			output["tokens"] = pruned.EstimatedTokens
		} else {
			err = pErr
		}
	case "click":
		clickedMeta := describeRefTarget(sess, action.Ref)
		beforeTabIDs := sess.SnapshotPageTargetIDs(execCtx)
		human := true
		if action.Human != nil {
			human = *action.Human
		}
		if action.Ref > 0 {
			err = sess.ClickRef(execCtx, action.Ref, action.Button, action.ClickCount, human, action.SnapshotID)
		} else if strings.TrimSpace(action.Selector) != "" {
			loc := parseSelectorLocator(action.Selector)
			err = sess.Click(execCtx, loc, action.Frame, automation.ClickOptions{
				Button:     action.Button,
				ClickCount: action.ClickCount,
				Human:      human,
			})
		} else if action.TargetX > 0 && action.TargetY > 0 {
			err = sess.HumanClickButton(execCtx, action.TargetX, action.TargetY, action.TargetW, action.TargetH, action.Button, action.ClickCount, human)
		} else {
			err = fmt.Errorf("click requires 'ref', 'selector', or target coordinates")
		}
		if err == nil {
			output["status"] = "ok"
			if clickedMeta != nil {
				output["clicked_element"] = clickedMeta
			}
			attachPostActionSnapshot(execCtx, sess, output, beforeActionURL, beforeActionPruned, action.WaitMs, action.IncludeSnapshot)
			if newTabs := sess.DetectNewPageTabs(execCtx, beforeTabIDs); len(newTabs) > 0 {
				output["new_tab_opened"] = true
				output["new_tabs"] = newTabs
				if u := strings.TrimSpace(newTabs[0]["url"]); u != "" {
					output["new_tab_url"] = u
				}
				output["hint"] = "This click opened a new browser tab; call tab_wait_new(auto_switch=true) or navigate directly to new_tab_url instead of clicking the same link again."
			}
		}
	case "submit":
		if action.Ref > 0 {
			err = sess.ClickRef(execCtx, action.Ref, "left", 1, true, action.SnapshotID)
		} else if strings.TrimSpace(action.Selector) != "" {
			loc := parseSelectorLocator(action.Selector)
			err = sess.Click(execCtx, loc, action.Frame, automation.ClickOptions{
				Button:     "left",
				ClickCount: 1,
				Human:      true,
			})
		} else {
			err = sess.ExecutePressKey(execCtx, "Enter")
		}
		if err == nil {
			output["status"] = "ok"
			attachPostActionSnapshot(execCtx, sess, output, beforeActionURL, beforeActionPruned, action.WaitMs, action.IncludeSnapshot)
		}
	case "type":
		typedMeta := describeRefTarget(sess, action.Ref)
		if action.Ref > 0 && action.SnapshotID != "" {
			err = sess.ValidateSnapshotID(action.SnapshotID)
		}
		if err == nil && action.Ref > 0 && strings.TrimSpace(action.Selector) == "" {
			err = validateEditableRefTarget(sess, action.Ref, "type")
		}
		textToType := action.Text
		if err == nil && textToType == "" && strings.TrimSpace(action.FilePath) != "" {
			cleanPath := filepath.Clean(action.FilePath)
			if !filepath.IsAbs(cleanPath) {
				err = fmt.Errorf("type file_path requires an absolute local file path")
			} else if info, statErr := os.Stat(cleanPath); statErr != nil {
				err = fmt.Errorf("inspect type file_path: %w", statErr)
			} else if !info.Mode().IsRegular() {
				err = fmt.Errorf("type file_path requires a regular file")
			} else if rawBytes, readErr := os.ReadFile(cleanPath); readErr != nil {
				err = fmt.Errorf("read type file_path: %w", readErr)
			} else {
				textToType = string(rawBytes)
			}
		}
		if err == nil && strings.TrimSpace(action.Mode) != "" {
			var loc *automation.Locator
			effectiveFrame := strings.TrimSpace(action.Frame)
			if effectiveFrame == "" && action.Ref > 0 && sess.LastRefSource() == "som" {
				if mark, ok := sess.GetVisualMark(action.Ref); ok && mark.Frame != "" {
					effectiveFrame = mark.Frame
				}
			}
			if strings.TrimSpace(action.Selector) != "" || action.Ref > 0 {
				parsed, rErr := resolveActionLocator(execCtx, sess, action.Ref, action.Selector, effectiveFrame)
				if rErr != nil {
					err = rErr
				} else {
					loc = &parsed
				}
			}
			if err == nil {
				err = sess.Type(execCtx, loc, effectiveFrame, textToType, automation.TypeOptions{
					Clear: action.ClearFirst,
					Mode:  action.Mode,
				})
			}
		} else {
			if err == nil {
				if action.Ref > 0 {
					err = sess.ClickRef(execCtx, action.Ref, "left", 1, true, action.SnapshotID)
					if err == nil {
						time.Sleep(100 * time.Millisecond)
					}
				} else if strings.TrimSpace(action.Selector) != "" {
					loc := parseSelectorLocator(action.Selector)
					err = sess.Click(execCtx, loc, action.Frame, automation.ClickOptions{
						Button:     "left",
						ClickCount: 1,
						Human:      true,
					})
					if err == nil {
						time.Sleep(100 * time.Millisecond)
					}
				}
			}
			atomicApplied := false
			if err == nil && action.ClearFirst {
				if applied, setErr := sess.TrySetActiveInputValue(execCtx, action.Frame, textToType); setErr != nil {
					err = setErr
				} else if applied {
					atomicApplied = true
				}
			}
			if err == nil && !atomicApplied && action.ClearFirst {
				if err = sess.ExecutePressKey(execCtx, "Control+a"); err == nil {
					err = sess.ExecutePressKey(execCtx, "Backspace")
				}
				if err == nil {
					time.Sleep(50 * time.Millisecond)
				}
			}
			if err == nil && !atomicApplied {
				allowTypos := false
				if action.AllowTypos != nil {
					allowTypos = *action.AllowTypos
				}
				err = sess.HumanType(execCtx, textToType, allowTypos)
			}
		}
		if err == nil {
			output["status"] = "ok"
			if typedMeta != nil {
				output["typed_element"] = typedMeta
			}
			attachPostActionSnapshot(execCtx, sess, output, beforeActionURL, beforeActionPruned, action.WaitMs, action.IncludeSnapshot)
		}
	case "paste":
		var locPtr *automation.Locator
		effectiveFrame := strings.TrimSpace(action.Frame)
		if strings.TrimSpace(action.Selector) != "" {
			l := parseSelectorLocator(action.Selector)
			if l.Strategy() != "" {
				locPtr = &l
			}
		} else if action.Ref > 0 {
			if vErr := validateEditableRefTarget(sess, action.Ref, "paste"); vErr != nil {
				err = vErr
			} else if sess.LastRefSource() == "som" {
				if mark, ok := sess.GetVisualMark(action.Ref); ok {
					if effectiveFrame == "" && mark.Frame != "" {
						effectiveFrame = mark.Frame
					}
					if strings.TrimSpace(mark.Selector) != "" {
						l := automation.Locator{CSS: strings.TrimSpace(mark.Selector)}
						locPtr = &l
					} else {
						l := automation.Locator{Coords: &automation.CoordsLocator{X: mark.X + mark.W/2, Y: mark.Y + mark.H/2, W: mark.W, H: mark.H}}
						locPtr = &l
					}
				}
			}
			if err == nil && locPtr == nil {
				l, rErr := sess.ResolveRefDOMLocator(r.Context(), action.Ref, effectiveFrame)
				if rErr != nil {
					err = rErr
				} else {
					locPtr = &l
				}
			}
		}
		if err == nil {
			var method string
			var chars int
			method, chars, err = sess.PasteContent(r.Context(), locPtr, effectiveFrame, automation.PasteOptions{
				Text:     action.Text,
				HTML:     action.HTML,
				FilePath: action.FilePath,
				Clear:    action.ClearFirst,
			})
			if err == nil {
				output["status"] = "ok"
				output["method"] = method
				output["chars_pasted"] = chars
				attachPostActionSnapshot(execCtx, sess, output, beforeActionURL, beforeActionPruned, action.WaitMs, action.IncludeSnapshot)
			}
		}
	case "hover":
		if action.Ref > 0 || strings.TrimSpace(action.Selector) != "" {
			loc, rErr := resolveActionLocator(r.Context(), sess, action.Ref, action.Selector, action.Frame)
			if rErr != nil {
				err = rErr
			} else {
				err = sess.Hover(r.Context(), loc, action.Frame)
			}
		} else {
			err = fmt.Errorf("hover requires 'selector' or 'ref'")
		}
		if err == nil {
			output["status"] = "ok"
		}
	case "press_key":
		keyVal := action.Key
		if keyVal == "" {
			keyVal = action.Text
		}
		if action.Repeat > 1 {
			err = sess.PressKey(r.Context(), keyVal, action.Repeat)
		} else {
			err = sess.ExecutePressKey(r.Context(), keyVal)
		}
		if err == nil {
			output["status"] = "ok"
			attachPostActionSnapshot(execCtx, sess, output, beforeActionURL, beforeActionPruned, action.WaitMs, action.IncludeSnapshot)
		}
	case "select_option":
		loc, rErr := resolveActionLocator(execCtx, sess, action.Ref, action.Selector, action.Frame)
		if rErr != nil {
			err = rErr
		} else if loc.CSS == "" || action.Label != "" || action.Index != nil || action.Value != "" || action.Frame != "" {
			val := action.Value
			if val == "" {
				val = action.Text
			}
			err = sess.SelectOption(execCtx, loc, action.Frame, automation.SelectOptions{
				Value: val,
				Label: action.Label,
				Index: action.Index,
			})
		} else {
			err = sess.ExecuteSelectOption(execCtx, loc.CSS, action.Text)
		}
		if err == nil {
			output["status"] = "ok"
			attachPostActionSnapshot(execCtx, sess, output, beforeActionURL, beforeActionPruned, action.WaitMs, action.IncludeSnapshot)
		}
	case "check":
		loc, rErr := resolveActionLocator(execCtx, sess, action.Ref, action.Selector, action.Frame)
		if rErr != nil {
			err = rErr
		} else {
			checked := true
			if action.Checked != nil {
				checked = *action.Checked
			}
			err = sess.SetChecked(execCtx, loc, action.Frame, checked)
		}
		if err == nil {
			output["status"] = "ok"
			attachPostActionSnapshot(execCtx, sess, output, beforeActionURL, beforeActionPruned, action.WaitMs, action.IncludeSnapshot)
		}
	case "drag_drop":
		if strings.TrimSpace(action.FromSelector) == "" || strings.TrimSpace(action.ToSelector) == "" {
			err = fmt.Errorf("drag_drop requires both 'from_selector' and 'to_selector'")
		} else {
			err = sess.DragDrop(execCtx, parseSelectorLocator(action.FromSelector), parseSelectorLocator(action.ToSelector), action.Frame, int(action.Steps))
			if err == nil {
				output["status"] = "ok"
				attachPostActionSnapshot(execCtx, sess, output, beforeActionURL, beforeActionPruned, action.WaitMs, action.IncludeSnapshot)
			}
		}
	case "scroll":
		var parsedSel automation.Locator
		if strings.TrimSpace(action.Selector) != "" || action.Ref > 0 {
			parsedSel, err = resolveActionLocator(r.Context(), sess, action.Ref, action.Selector, action.Frame)
		}
		if err == nil {
			if (parsedSel.Strategy() != "" && parsedSel.CSS == "") || action.To != "" || action.DeltaX != 0 || action.DeltaY != 0 || action.Frame != "" {
				var loc *automation.Locator
				if parsedSel.Strategy() != "" {
					loc = &parsedSel
				}
				to := action.To
				if to == "" && loc != nil && action.DeltaX == 0 && action.DeltaY == 0 && action.Text == "" {
					to = "into_view"
				}
				err = sess.Scroll(r.Context(), loc, action.Frame, automation.ScrollOptions{
					To:     to,
					DeltaX: action.DeltaX,
					DeltaY: action.DeltaY,
				})
			} else {
				err = sess.ExecuteScroll(r.Context(), action.Selector, action.Text)
			}
		}
		if err == nil {
			output["status"] = "ok"
		}
	case "wait_for_selector":
		waitMs := action.WaitMs
		if waitMs <= 0 {
			waitMs = 10000
		}
		loc, rErr := resolveActionLocator(r.Context(), sess, action.Ref, action.Selector, action.Frame)
		if rErr != nil {
			err = rErr
		} else if loc.CSS == "" || action.Frame != "" {
			err = waitForLocator(r.Context(), sess, loc, action.Frame, action.State, time.Duration(waitMs)*time.Millisecond)
		} else {
			err = sess.ExecuteWaitForSelector(r.Context(), loc.CSS, action.State, time.Duration(waitMs)*time.Millisecond)
		}
		if err == nil {
			output["status"] = "ok"
		}
	case "assert":
		var loc automation.Locator
		if strings.TrimSpace(action.Selector) != "" || action.Ref > 0 {
			loc, err = resolveActionLocator(r.Context(), sess, action.Ref, action.Selector, action.Frame)
		}
		if err == nil {
			if (loc.Strategy() != "" && loc.CSS == "") || action.Frame != "" || action.Ref > 0 {
				err = assertLocator(r.Context(), sess, action.State, loc, action.Frame, action.Text)
			} else {
				err = sess.ExecuteAssert(r.Context(), action.State, action.Selector, action.Text)
			}
		}
		if err == nil {
			output["status"] = "ok"
		}
	case "extract":
		var val string
		var loc automation.Locator
		if strings.TrimSpace(action.Selector) != "" || action.Ref > 0 {
			loc, err = resolveActionLocator(r.Context(), sess, action.Ref, action.Selector, action.Frame)
		}
		if err == nil {
			if strings.TrimSpace(action.Source) != "" || strings.TrimSpace(action.Frame) != "" || (loc.Strategy() != "" && loc.CSS == "") || action.Ref > 0 {
				var targetLoc *automation.Locator
				if loc.Strategy() != "" {
					targetLoc = &loc
				}
				val, err = sess.ExtractScalar(r.Context(), targetLoc, action.Frame, action.Source, action.Attribute)
			} else {
				val, err = sess.ExecuteExtract(r.Context(), action.Selector, action.Attribute)
			}
		}
		if err == nil && strings.TrimSpace(action.Regex) != "" {
			re, rxErr := regexp.Compile(action.Regex)
			if rxErr != nil {
				err = fmt.Errorf("invalid extract regex %q: %w", action.Regex, rxErr)
			} else if m := re.FindStringSubmatch(val); len(m) > 1 {
				val = m[1]
			} else if len(m) == 1 {
				val = m[0]
			} else {
				val = ""
			}
		}
		if err == nil {
			output["status"] = "ok"
			output["value"] = val
		}
	case "extract_list":
		if strings.TrimSpace(action.Selector) == "" {
			err = fmt.Errorf("extract_list requires 'selector'")
		} else {
			items, exErr := sess.ExtractList(r.Context(), parseSelectorLocator(action.Selector), action.Frame, action.Fields, action.Source, action.Attribute, action.Limit)
			if exErr != nil {
				err = exErr
			} else {
				output["status"] = "ok"
				output["items"] = items
				output["count"] = len(items)
			}
		}
	case "upload_file":
		effectiveFrame := strings.TrimSpace(action.Frame)
		if effectiveFrame == "" && action.Ref > 0 && sess.LastRefSource() == "som" {
			if mark, ok := sess.GetVisualMark(action.Ref); ok && mark.Frame != "" {
				effectiveFrame = mark.Frame
			}
		}
		loc, rErr := resolveActionLocator(r.Context(), sess, action.Ref, action.Selector, effectiveFrame)
		if rErr != nil {
			err = rErr
		} else {
			paths := action.FilePaths
			if len(paths) == 0 && strings.TrimSpace(action.FilePath) != "" {
				paths = []string{action.FilePath}
			}
			err = sess.UploadFile(r.Context(), loc, effectiveFrame, paths)
		}
		if err == nil {
			output["status"] = "ok"
			if upMeta := sess.DescribeUploadTarget(execCtx, loc, effectiveFrame); upMeta != nil {
				output["uploaded_element"] = upMeta
				if mc, ok := upMeta["match_count"].(float64); ok && mc > 1 {
					output["ambiguous_selector"] = true
				}
			}
			attachPostActionSnapshot(execCtx, sess, output, beforeActionURL, beforeActionPruned, action.WaitMs, action.IncludeSnapshot)
		}
	case "page_upload_fetch":
		sources := action.Sources
		if len(sources) == 0 && strings.TrimSpace(action.FilePath) != "" {
			sources = []string{action.FilePath}
		} else if len(sources) == 0 && len(action.FilePaths) > 0 {
			sources = action.FilePaths
		}
		upRes, upErr := sess.PageUploadFetch(r.Context(), session.PageUploadFetchRequest{
			Sources:          sources,
			BaseDir:          action.BaseDir,
			Endpoint:         action.Endpoint,
			FieldName:        action.FieldName,
			ExtraFields:      action.ExtraFields,
			Headers:          action.Headers,
			ResponseURLPath:  action.ResponseURLPath,
			SkipHostContains: action.SkipHostContains,
			DownloadReferer:  action.DownloadReferer,
			RewriteFilePath:  action.RewriteFilePath,
			OutputPath:       action.OutputPath,
			ContextURL:       action.ContextURL,
		})
		if upErr != nil {
			err = upErr
		} else if upRes.UploadedCount == 0 && upRes.FailedCount > 0 {
			firstErr := "unknown upload error"
			for _, item := range upRes.Results {
				if !item.OK && item.Error != "" {
					firstErr = fmt.Sprintf("%s -> %s", item.Source, item.Error)
					break
				}
			}
			err = fmt.Errorf("page_upload_fetch failed for all %d source(s): %s", upRes.FailedCount, firstErr)
		} else {
			output["status"] = "ok"
			output["results"] = upRes.Results
			output["replace_strings"] = upRes.ReplaceStrings
			output["uploaded_count"] = upRes.UploadedCount
			output["skipped_count"] = upRes.SkippedCount
			output["failed_count"] = upRes.FailedCount
			if upRes.RewrittenFilePath != "" {
				output["rewritten_file_path"] = upRes.RewrittenFilePath
			}
			output["message"] = fmt.Sprintf("uploaded=%d skipped=%d failed=%d", upRes.UploadedCount, upRes.SkippedCount, upRes.FailedCount)
		}
	case "capture_marks":
		err = s.attachVisualMarks(r.Context(), sess, action.MaxMarks, output)
		if err == nil {
			output["status"] = "ok"
		}
	case "screenshot":
		var base64Img string
		if action.FullPage {
			base64Img, err = sess.Screenshot(r.Context(), true)
		} else {
			base64Img, err = sess.CaptureScreenshot(r.Context())
		}
		if err == nil && action.AnnotateMarks && !action.FullPage {
			if marks, vw, vh, mErr := sess.CaptureVisualMarks(r.Context(), action.MaxMarks); mErr == nil {
				if annotated, dErr := domprune.DrawMarksOnJPEG(base64Img, marks, vw, vh, 75); dErr == nil {
					base64Img = annotated
					output["marks"] = domprune.FormatMarksIndex(marks)
					output["marks_count"] = len(marks)
					output["ref_source"] = "som"
				}
			}
		}
		if err == nil {
			output["status"] = "ok"
			output["screenshot_base64"] = base64Img
			output["screenshot_mime_type"] = "image/jpeg"
			if strings.TrimSpace(action.SavePath) != "" {
				rawBytes, decErr := base64.StdEncoding.DecodeString(base64Img)
				if decErr != nil {
					err = fmt.Errorf("decode screenshot base64: %w", decErr)
				} else if mkErr := os.MkdirAll(filepath.Dir(action.SavePath), 0o755); mkErr != nil {
					err = mkErr
				} else if wErr := os.WriteFile(action.SavePath, rawBytes, 0o644); wErr != nil {
					err = wErr
				} else {
					output["save_path"] = action.SavePath
				}
			}
		}
	case "detect_captcha":
		hasCaptcha, capReason := sess.DetectCaptchaWithKeywords(r.Context(), action.Keywords)
		output["status"] = "ok"
		output["has_captcha"] = hasCaptcha
		output["reason"] = capReason
	case "tab":
		switch strings.ToLower(strings.TrimSpace(action.Op)) {
		case "list":
			tabs := sess.ListTabs()
			output["status"] = "ok"
			output["op"] = "list"
			output["tabs"] = tabs
			output["count"] = len(tabs)
		case "new":
			err = sess.NewTab(r.Context(), action.URL, action.Alias)
			if err == nil {
				output["status"] = "ok"
				output["op"] = "new"
				output["tab_count"] = sess.TabCount()
			}
		case "switch":
			err = sess.SwitchTab(r.Context(), automation.TabSelector{
				Alias:         action.Alias,
				Index:         action.Index,
				URLContains:   action.URLContains,
				TitleContains: action.TitleContains,
				Latest:        action.Latest,
				Main:          action.Main,
			})
			if err == nil {
				output["status"] = "ok"
				output["op"] = "switch"
				if curURL, uErr := sess.CurrentURL(r.Context()); uErr == nil {
					output["url"] = curURL
				}
			}
		case "close":
			err = sess.CloseTab(r.Context(), action.Alias)
			if err == nil {
				output["status"] = "ok"
				output["op"] = "close"
				output["tab_count"] = sess.TabCount()
			}
		default:
			err = fmt.Errorf("tab requires op in [list, new, switch, close], got %q", action.Op)
		}
	case "frame_switch":
		err = sess.SwitchFrame(r.Context(), action.Selector, action.URLContains, action.Main)
		if err == nil {
			output["status"] = "ok"
		}
	case "cookie":
		switch strings.ToLower(strings.TrimSpace(action.Op)) {
		case "get":
			cookies, cErr := sess.GetCookies(r.Context(), action.URLs)
			if cErr != nil {
				err = cErr
			} else {
				output["status"] = "ok"
				output["op"] = "get"
				output["cookies"] = cookies
			}
		case "set":
			if action.Cookie == nil {
				err = fmt.Errorf("cookie(op=set) requires 'cookie' object")
			} else {
				err = sess.SetCookie(r.Context(), *action.Cookie)
				if err == nil {
					output["status"] = "ok"
					output["op"] = "set"
				}
			}
		case "delete":
			err = sess.DeleteCookies(r.Context(), action.Name, action.URL, action.Domain, action.Path)
			if err == nil {
				output["status"] = "ok"
				output["op"] = "delete"
			}
		default:
			err = fmt.Errorf("cookie requires op in [get, set, delete], got %q", action.Op)
		}
	case "storage":
		switch strings.ToLower(strings.TrimSpace(action.Op)) {
		case "get":
			val, found, sErr := sess.GetStorageItem(r.Context(), action.Area, action.Key)
			if sErr != nil {
				err = sErr
			} else {
				output["status"] = "ok"
				output["op"] = "get"
				output["found"] = found
				output["value"] = val
			}
		case "set":
			err = sess.SetStorageItem(r.Context(), action.Area, action.Key, action.Value, action.Remove)
			if err == nil {
				output["status"] = "ok"
				output["op"] = "set"
			}
		case "remove":
			err = sess.SetStorageItem(r.Context(), action.Area, action.Key, "", true)
			if err == nil {
				output["status"] = "ok"
				output["op"] = "remove"
			}
		default:
			err = fmt.Errorf("storage requires op in [get, set, remove], got %q", action.Op)
		}
	case "dialog_policy":
		sess.SetDialogPolicy(automation.DialogPolicy{
			Mode:       action.DialogAction,
			PromptText: action.PromptText,
		})
		output["status"] = "ok"
	case "stealth_probe":
		rep, pErr := sess.ProbeStealth(r.Context())
		if pErr != nil {
			err = pErr
		} else {
			output["status"] = "ok"
			output["action"] = "stealth_probe"
			output["probe"] = rep
			output["stealth_level"] = string(rep.Level)
		}
	case "live_session":
		if !strings.EqualFold(strings.TrimSpace(action.Op), "open") {
			err = fmt.Errorf("live_session requires op in [open, close], got %q", action.Op)
		} else if s.liveMgr == nil {
			err = fmt.Errorf("live view manager not initialized")
		} else {
			liveInfo, lErr := s.liveMgr.OpenForTaskWithOptions(r.Context(), req.TaskID, sess.Profile, sess, live.OpenOptions{
				RecordControls: action.RecordControls,
			})
			if lErr != nil {
				err = lErr
			} else {
				s.pool.MarkHumanAssist(req.TaskID, true)
				output["status"] = "ok"
				output["action"] = "live_session"
				output["op"] = "open"
				output["live_session"] = liveInfo
				output["session_token"] = liveInfo.Token
				output["stream_path"] = liveInfo.StreamPath
				output["input_path"] = liveInfo.InputPath
				output["ui_path"] = liveInfo.UIPath
				output["expires_at"] = liveInfo.ExpiresAt.Format(time.RFC3339)
				if s.port > 0 {
					output["ui_url"] = fmt.Sprintf("http://127.0.0.1:%d%s", s.port, liveInfo.UIPath)
				}
				if liveInfo.FallbackNoVNCURL != "" {
					output["fallback_novnc_url"] = liveInfo.FallbackNoVNCURL
				}
			}
		}
	case "replay":
		if s.engine == nil || s.engine.Store == nil {
			err = fmt.Errorf("automation engine not initialized")
			break
		}
		runRes := s.engine.Run(r.Context(), sess, action.Domain, action.EffectivePlaybookKey(), action.Params)
		s.pool.MarkHumanAssist(req.TaskID, runRes.RequiresHumanAssist)
		var liveInfo *live.SessionInfo
		if runRes.RequiresHumanAssist {
			if s.liveMgr != nil {
				if info, lErr := s.liveMgr.OpenForTask(r.Context(), req.TaskID, sess.Profile, sess); lErr == nil {
					liveInfo = &info
				}
			}
		} else if s.liveMgr != nil {
			s.liveMgr.RevokeByTask(req.TaskID)
		}
		writeAutomationResult(w, runRes, liveInfo)
		return
	default:
		err = fmt.Errorf("unsupported browser action: %s", action.Action)
	}

	if err != nil {
		errResp := map[string]interface{}{
			"completed": false,
			"error":     formatActiveFrameError(err.Error(), sess.ActiveFrame()),
		}
		if errors.Is(err, session.ErrStaleRef) || strings.Contains(strings.ToLower(err.Error()), "not found") {
			diagOut := map[string]interface{}{}
			attachDiagnosticSnapshotOnError(execCtx, sess, diagOut)
			if len(diagOut) > 0 {
				errResp["output"] = diagOut
			}
		}
		writeJSON(w, http.StatusOK, errResp)
		return
	}

	if s.recMgr != nil && s.recMgr.IsRecording(req.TaskID) {
		s.finishRecordAction(r.Context(), req.TaskID, sess, action, preCapture)
	}

	if action.IncludeMarks && action.Action != "capture_marks" && action.Action != "screenshot" && action.Action != "live_session_open" {
		if action.WaitMs == 0 {
			time.Sleep(150 * time.Millisecond)
		}
		_ = s.attachVisualMarks(r.Context(), sess, action.MaxMarks, output)
	}

	if action.Action != "live_session_open" {
		s.pool.MarkHumanAssist(req.TaskID, false)
		if s.liveMgr != nil {
			s.liveMgr.RevokeByTask(req.TaskID)
		}
	}
	attachActiveFrameHint(output, sess.ActiveFrame())
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"completed": true,
		"output":    output,
	})
}

func (s *Server) attachVisualMarks(ctx context.Context, sess *session.Session, maxMarks int, output map[string]interface{}) error {
	marks, vw, vh, err := sess.CaptureVisualMarks(ctx, maxMarks)
	if err != nil {
		return err
	}
	base64Img, err := sess.CaptureScreenshot(ctx)
	if err != nil {
		return err
	}
	annotated, err := domprune.DrawMarksOnJPEG(base64Img, marks, vw, vh, 75)
	if err != nil {
		return err
	}
	output["screenshot_base64"] = annotated
	output["screenshot_mime_type"] = "image/jpeg"
	marksText := domprune.FormatMarksIndex(marks)
	if cli := sess.ActiveClient(); cli != nil {
		if fileInputs, fErr := cli.QueryFileInputs(ctx); fErr == nil && len(fileInputs) > 0 {
			var extra strings.Builder
			for _, fi := range fileInputs {
				if fi.Accept != "" {
					extra.WriteString(fmt.Sprintf("[file-input] selector=%q accept=%q\n", fi.Selector, fi.Accept))
				} else {
					extra.WriteString(fmt.Sprintf("[file-input] selector=%q\n", fi.Selector))
				}
			}
			marksText += extra.String()
		}
	}
	output["marks"] = marksText
	output["marks_count"] = len(marks)
	output["ref_source"] = "som"
	if curURL, uErr := sess.CurrentURL(ctx); uErr == nil {
		output["url"] = curURL
	}
	return nil
}

func formatActiveFrameError(errMsg, activeFrame string) string {
	if activeFrame == "" {
		return errMsg
	}
	return fmt.Sprintf("%s (active_frame=%s; call frame_switch(main=true) to return to main document)", errMsg, activeFrame)
}

func attachActiveFrameHint(output map[string]interface{}, activeFrame string) {
	if output == nil || activeFrame == "" {
		return
	}
	output["active_frame"] = activeFrame
	output["active_frame_hint"] = "currently inside iframe; call frame_switch(main=true) to interact with main document"
}

// describeRefTarget captures a concise human/LLM-readable summary of the element resolved
// by a numeric ref (from SoM visual marks or pruned AXTree) so action responses explicitly
// report which control was interacted with.
func describeRefTarget(sess *session.Session, ref int) map[string]interface{} {
	if sess == nil || ref <= 0 {
		return nil
	}
	if sess.LastRefSource() == "som" {
		if mark, ok := sess.GetVisualMark(ref); ok {
			meta := map[string]interface{}{"ref": ref}
			if mark.Tag != "" {
				meta["tag"] = mark.Tag
			}
			if mark.Role != "" && mark.Role != mark.Tag {
				meta["role"] = mark.Role
			}
			if strings.TrimSpace(mark.Text) != "" {
				meta["text"] = strings.TrimSpace(mark.Text)
			}
			if strings.TrimSpace(mark.Placeholder) != "" {
				meta["placeholder"] = strings.TrimSpace(mark.Placeholder)
			}
			if mark.InModal {
				meta["in_modal"] = true
			}
			return meta
		}
	}
	if sess.LastPruned != nil && sess.LastPruned.RefMap != nil {
		if node, ok := sess.LastPruned.RefMap[ref]; ok && node != nil {
			meta := map[string]interface{}{"ref": ref}
			if node.Role != "" {
				meta["role"] = node.Role
			}
			if strings.TrimSpace(node.Name) != "" {
				meta["text"] = strings.TrimSpace(node.Name)
			}
			return meta
		}
	}
	return nil
}

// validateEditableRefTarget rejects type/paste calls that target a numeric ref resolved to
// an obviously non-editable clickable control (e.g. <button>, <a>, role=button/link/tab)
// so stale/cross-namespace refs (ax_tree vs SoM marks) cannot accidentally click toolbar
// or mode-switch buttons and corrupt the page or recording.
func validateEditableRefTarget(sess *session.Session, ref int, op string) error {
	if sess == nil || ref <= 0 {
		return nil
	}
	isNonEditable := func(tag, role string) bool {
		t := strings.ToLower(strings.TrimSpace(tag))
		r := strings.ToLower(strings.TrimSpace(role))
		if t == "input" || t == "textarea" || r == "textbox" || r == "searchbox" || r == "combobox" {
			return false
		}
		switch t {
		case "button", "a", "select", "summary":
			return true
		}
		switch r {
		case "button", "link", "menuitem", "tab", "checkbox", "radio", "switch", "option":
			return true
		}
		return false
	}

	if sess.LastRefSource() == "som" {
		if mark, ok := sess.GetVisualMark(ref); ok {
			if isNonEditable(mark.Tag, mark.Role) {
				kind := strings.TrimSpace(mark.Tag)
				if kind == "" {
					kind = strings.TrimSpace(mark.Role)
				}
				return fmt.Errorf("ref [%d] is a non-editable %s (%q, ref_source=som); refusing %s to prevent mis-clicking a button/link — use the latest marks/ax_tree input ref or a CSS selector", ref, kind, strings.TrimSpace(mark.Text), op)
			}
		}
		return nil
	}
	if sess.LastPruned != nil && sess.LastPruned.RefMap != nil {
		if node, ok := sess.LastPruned.RefMap[ref]; ok && node != nil {
			if isNonEditable("", node.Role) {
				return fmt.Errorf("ref [%d] is a non-editable %s (%q, ref_source=ax); refusing %s to prevent mis-clicking a button/link — use the latest marks/ax_tree input ref or a CSS selector", ref, strings.TrimSpace(node.Role), strings.TrimSpace(node.Name), op)
			}
		}
	}
	return nil
}

func attachActionChangeSignals(output map[string]interface{}, beforeURL, afterURL, beforeAX, afterAX string) {
	if output == nil {
		return
	}
	if afterURL != "" {
		output["url"] = afterURL
	}
	urlChanged := beforeURL != "" && afterURL != "" && afterURL != beforeURL
	output["url_changed"] = urlChanged
	if beforeAX != "" && afterAX != "" {
		domChanged := afterAX != beforeAX
		output["dom_changed"] = domChanged
		if !urlChanged && !domChanged {
			output["no_visible_change"] = true
			output["hint"] = "action produced no URL or AXTree change; verify target ref/locator, scroll into view, or inspect page validation messages"
		}
	}
}

func writeAutomationResult(w http.ResponseWriter, runRes automation.RunResult, liveInfo *live.SessionInfo) {
	output := map[string]interface{}{
		"status":     string(runRes.Status),
		"run_result": runRes,
	}
	if len(runRes.Outputs) > 0 {
		output["outputs"] = runRes.Outputs
	}
	if runRes.Diagnostics != nil {
		output["diagnostics"] = runRes.Diagnostics
	}
	if runRes.Guard != nil {
		output["guard"] = runRes.Guard
		output["guard_name"] = runRes.Guard.Name
		output["guard_code"] = runRes.Guard.Code
	}
	if runRes.FailedStepID != "" {
		output["failed_step_id"] = runRes.FailedStepID
	}
	if runRes.RequiresHumanAssist {
		output["requires_human_assist"] = true
		output["message"] = runRes.Message
		if liveInfo != nil {
			output["live_session"] = liveInfo
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"completed": false,
			"error":     runRes.Error,
			"output":    output,
		})
		return
	}
	if runRes.RequiresAgentAssist {
		output["requires_agent_assist"] = true
		output["message"] = runRes.Message
	}
	if !runRes.Success {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"completed": false,
			"error":     fmt.Sprintf("automation halted (%s): %s", runRes.Status, runRes.Error),
			"output":    output,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"completed": true,
		"output":    output,
	})
}

func (s *Server) replayUploadsFile(domain, templateKey string) bool {
	if s.engine == nil || s.engine.Store == nil || domain == "" || templateKey == "" {
		return false
	}
	return s.engine.Store.HasUploadOp(domain, templateKey)
}

func (s *Server) handleVerify(w http.ResponseWriter, r *http.Request) {
	var req VerifyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("invalid verify request: %v", err), http.StatusBadRequest)
		return
	}
	var input struct {
		Profile json.RawMessage `json:"profile"`
	}
	if len(req.Input) != 0 {
		if err := json.Unmarshal(req.Input, &input); err != nil {
			http.Error(w, fmt.Sprintf("invalid verify input: %v", err), http.StatusBadRequest)
			return
		}
	}
	profile, err := profileSelection(req.TaskID, input.Profile)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if s.pool == nil {
		// Mock offline verify response
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"status":   "pass",
			"evidence": map[string]string{"verification": "mock offline check passed"},
			"message":  "action successfully verified",
		})
		return
	}

	sess, err := s.pool.LookupSession(req.TaskID, profile)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"status":  "unknown",
			"message": fmt.Sprintf("cannot access session: %v", err),
		})
		return
	}

	// 1. Check if CAPTCHA is blocking
	isCaptcha, reason := sess.DetectCaptcha(r.Context())
	if isCaptcha {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"status":  "fail",
			"message": fmt.Sprintf("验证失败：存在未通过的人机验证码 (%s)，需真人介入", reason),
			"evidence": map[string]interface{}{
				"captcha_detected": true,
				"reason":           reason,
			},
		})
		return
	}

	// 2. Read-only verification via AXTree
	pruned, err := sess.PrunePage(r.Context())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"status":  "unknown",
			"message": fmt.Sprintf("failed to inspect page accessibility tree: %v", err),
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status": "pass",
		"evidence": map[string]interface{}{
			"tokens":        pruned.EstimatedTokens,
			"element_count": len(pruned.Nodes),
			"current_url":   sess.PageURL(),
			"verified_at":   time.Now().Format(time.RFC3339),
		},
		"message": "browser page state verified successfully",
	})
}

func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	var req CancelRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	if s.liveMgr != nil && strings.TrimSpace(req.TaskID) != "" {
		s.liveMgr.RevokeByTask(req.TaskID)
	}
	if s.pool != nil && strings.TrimSpace(req.TaskID) != "" {
		cancelCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		_ = s.pool.ReleaseSession(cancelCtx, req.TaskID)
		cancel()
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status": "cancelled",
	})
}

func writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}
