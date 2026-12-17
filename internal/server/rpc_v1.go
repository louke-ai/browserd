//go:build !no_rpc

package server

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"browserd/internal/session"
	"browserd/internal/toolrpc"
)

// BuildRPCServer constructs the unified JSON-RPC 2.0 server (protocol_version: 1) for lok-browser.
func (s *Server) BuildRPCServer() *toolrpc.Server {
	srv := toolrpc.NewServer(toolrpc.ToolDescriptor{
		Name:             ToolName,
		Version:          ToolVersion,
		MinKernelVersion: "1.0.0",
		Description:      "自建拟真浏览器操作工具 (Zero-Runtime CDP & 物理动力学拟真)。推荐工作流：优先通过 AXTree + ref 定位交互（交互动作默认返回最新精简 ax_tree、snapshot_id 与 ax_diff，截图仅用于视觉/验证码兜底）；连续多步填表/点击优先使用 batch(speed='fast') 一次原子执行；高风险提交使用独立 submit 走审批；支持声明式剧本录制与回放（record_start -> record_stop -> replay）。",
		Category:         "browser-automation",
		Author:           "Louke Core Team",
		Tags:             []string{"browser", "cdp", "human-like", "kinematics", "anti-bot"},
		Transports:       []string{"http-rpc"},
		Timeout:          3 * time.Minute,
		Needs: []toolrpc.ResourceNeed{
			{Kind: "browser", Group: "default", Slots: 1, Capacity: session.DefaultBrowserCapacity()},
		},
		ConfigRequirements: []toolrpc.ConfigRequirement{
			{
				Key:         "LOUKE_BROWSER_STEALTH",
				Title:       "Stealth 指纹修补档位",
				Description: "控制 CDP 隐身与反指纹修补强度：off（关闭）、light（默认，修补无头 UA/Client Hints 与基础自动化特征）、full（深度确定性 Profile 指纹修补）",
				Default:     "light",
				ReloadMode:  "restart",
				Group:       "stealth",
				ValueSchema: json.RawMessage(`{"type":"string","enum":["off","light","full"]}`),
				I18n: map[string]toolrpc.LocalizedText{
					"zh-CN": {Title: "Stealth 指纹修补档位", Description: "控制 CDP 隐身与反指纹修补强度（off / light / full）"},
					"en":    {Title: "CDP Stealth Level", Description: "Controls CDP stealth and anti-fingerprint tier (off / light / full)"},
				},
			},
			{
				Key:         "LOUKE_BROWSER_STEALTH_LOCALE",
				Title:       "浏览器语言区域覆盖",
				Description: "可选语言区域标签（如 zh-CN、en-US），同步覆盖 Accept-Language 与 navigator.languages",
				Placeholder: "zh-CN",
				ReloadMode:  "restart",
				Group:       "stealth",
				Advanced:    true,
				I18n: map[string]toolrpc.LocalizedText{
					"zh-CN": {Title: "浏览器语言区域覆盖", Description: "可选语言区域标签（如 zh-CN、en-US）"},
					"en":    {Title: "Stealth Locale Override", Description: "Optional locale tag (e.g. zh-CN, en-US) aligned across HTTP and JS"},
				},
			},
			{
				Key:         "LOUKE_BROWSER_STEALTH_TIMEZONE",
				Title:       "浏览器时区覆盖",
				Description: "可选 IANA 时区标识（如 Asia/Shanghai、America/New_York）",
				Placeholder: "Asia/Shanghai",
				ReloadMode:  "restart",
				Group:       "stealth",
				Advanced:    true,
				I18n: map[string]toolrpc.LocalizedText{
					"zh-CN": {Title: "浏览器时区覆盖", Description: "可选 IANA 时区标识（如 Asia/Shanghai）"},
					"en":    {Title: "Stealth Timezone Override", Description: "Optional IANA timezone identifier (e.g. Asia/Shanghai)"},
				},
			},
			{
				Key:         "LOUKE_BROWSER_STEALTH_WEBRTC_GUARD",
				Title:       "WebRTC IP 泄露防护",
				Description: "在 full 档位下限制非代理 UDP 路由，减少本地 IP 泄露（true / false）",
				Default:     "false",
				ReloadMode:  "restart",
				Group:       "stealth",
				Advanced:    true,
				ValueSchema: json.RawMessage(`{"type":"boolean"}`),
				I18n: map[string]toolrpc.LocalizedText{
					"zh-CN": {Title: "WebRTC IP 泄露防护", Description: "在 full 档位下限制非代理 UDP 路由"},
					"en":    {Title: "WebRTC IP Leak Guard", Description: "Disable non-proxied UDP in full stealth mode"},
				},
			},
			{
				Key:         "LOUKE_BROWSER_LIVE_FPS",
				Title:       "远程实时画面最大帧率",
				Description: "human_assist 远程实时画面推流最大帧率（1–15 FPS，默认 8）",
				Default:     "8",
				ReloadMode:  "restart",
				Group:       "live_view",
				Advanced:    true,
				ValueSchema: json.RawMessage(`{"type":"integer","minimum":1,"maximum":15}`),
				I18n: map[string]toolrpc.LocalizedText{
					"zh-CN": {Title: "远程实时画面最大帧率", Description: "远程接管画面最大推流帧率（1–15 FPS）"},
					"en":    {Title: "Remote Live View Max FPS", Description: "Maximum screencast frame rate for remote takeover (1-15 FPS)"},
				},
			},
			{
				Key:         "LOUKE_BROWSER_LIVE_QUALITY",
				Title:       "远程实时画面画质",
				Description: "远程实时画面 JPEG 压缩质量（20–90，默认 65）",
				Default:     "65",
				ReloadMode:  "restart",
				Group:       "live_view",
				Advanced:    true,
				ValueSchema: json.RawMessage(`{"type":"integer","minimum":20,"maximum":90}`),
				I18n: map[string]toolrpc.LocalizedText{
					"zh-CN": {Title: "远程实时画面画质", Description: "远程实时画面 JPEG 质量（20–90）"},
					"en":    {Title: "Remote Live View JPEG Quality", Description: "JPEG compression quality for screencast frames (20-90)"},
				},
			},
			{
				Key:         "LOUKE_BROWSER_NOVNC_URL",
				Title:       "外置 noVNC 回退地址",
				Description: "可选：容器化部署外置 noVNC 时的外部查看链接，作为远程接管的补充入口",
				Placeholder: "https://novnc.internal/vnc.html",
				ReloadMode:  "restart",
				Group:       "live_view",
				Advanced:    true,
				I18n: map[string]toolrpc.LocalizedText{
					"zh-CN": {Title: "外置 noVNC 回退地址", Description: "可选的外置 noVNC 查看入口 URL"},
					"en":    {Title: "External noVNC Fallback URL", Description: "Optional external noVNC URL for container desktop fallback"},
				},
			},
		},
	})

	for _, ad := range ActionCatalog() {
		actName := ad.Name
		srv.HandleAction(actName, toolrpc.ActionSpec{
			Title:          ad.Title,
			Description:    ad.Description,
			Risk:           ad.Risk,
			Group:          ad.Group,
			DeferLoad:      ad.DeferLoad,
			SupportsStream: true,
			DynamicSchema:  ad.DynamicSchema,
			InputSchema:    ad.InputSchema,
			OutputSchema:   ad.OutputSchema,
		}, func(ctx context.Context, input json.RawMessage, execCtx toolrpc.ExecContext, notify *toolrpc.Notifier) (toolrpc.ExecuteResult, error) {
			return s.executeViaLegacyHandler(ctx, actName, input, execCtx, notify)
		})
	}

	// Tool-side Dynamic Schema Resolution for "replay" (decoupling kernel from browser playbooks!)
	srv.HandleSchemaResolve(func(_ context.Context, action string, partialInput json.RawMessage, _ toolrpc.ExecContext) (toolrpc.DynamicSchemaResponse, error) {
		inSchema, outSchema, activeBranch, err := s.ResolveDynamicInputSchema(action, partialInput)
		if err != nil {
			return toolrpc.DynamicSchemaResponse{}, err
		}
		return toolrpc.DynamicSchemaResponse{
			InputSchema:  inSchema,
			OutputSchema: outSchema,
			ActiveBranch: activeBranch,
		}, nil
	})

	srv.HandleCancel(func(ctx context.Context, _ string, execCtx toolrpc.ExecContext) error {
		if s.pool == nil || strings.TrimSpace(execCtx.TaskID) == "" {
			return nil
		}
		cancelCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return s.pool.ReleaseSession(cancelCtx, execCtx.TaskID)
	})

	srv.HandleSelfTest(func(_ context.Context) (toolrpc.ToolSelfTestResult, error) {
		st := RunOfflineSelfTest()
		return toolrpc.ToolSelfTestResult{
			Ref:        st.Ref,
			Success:    st.Success,
			Message:    st.Message,
			DurationNS: time.Duration(st.DurationNS),
			ExecutedAt: time.Now(),
		}, nil
	})

	return srv
}

func (s *Server) executeViaLegacyHandler(ctx context.Context, action string, input json.RawMessage, execCtx toolrpc.ExecContext, notify *toolrpc.Notifier) (toolrpc.ExecuteResult, error) {
	var onProgress ProgressFunc
	if notify != nil {
		onProgress = func(pct int, msg string) {
			notify.Progress(pct, msg)
		}
	}
	res := s.ExecuteAction(ctx, action, input, ActionExecContext{
		TaskID:         execCtx.TaskID,
		StepID:         execCtx.StepID,
		IdempotencyKey: execCtx.IdempotencyKey,
	}, onProgress)

	switch res.Outcome {
	case ActionOutcomeHumanAssist:
		evidence := buildHumanAssistEvidence(res.OutputMap)
		reason, guardCode, msg := "human assistance required", "", ""
		var diag any
		if res.HumanAssist != nil {
			if res.HumanAssist.Reason != "" {
				reason = res.HumanAssist.Reason
			}
			guardCode = res.HumanAssist.GuardCode
			msg = res.HumanAssist.Message
			diag = res.HumanAssist.Diagnostics
		}
		return toolrpc.HumanAssistWithEvidence(reason, guardCode, msg, evidence, diag, res.OutputMap), nil
	case ActionOutcomeFailed:
		return toolrpc.Failed(res.ErrorCode, res.ErrorMessage, false), nil
	default:
		return toolrpc.ExecuteResult{
			Outcome: toolrpc.OutcomeCompleted,
			Output:  res.RawOutput,
		}, nil
	}
}

func buildHumanAssistEvidence(outMap map[string]any) []toolrpc.EvidenceBlock {
	var blocks []toolrpc.EvidenceBlock

	if ls, ok := outMap["live_session"].(map[string]any); ok && len(ls) > 0 {
		items := map[string]any{
			"protocol":    ls["protocol"],
			"stream_path": ls["stream_path"],
			"input_path":  ls["input_path"],
			"ui_path":     ls["ui_path"],
			"expires_at":  ls["expires_at"],
		}
		if vw, ok := ls["viewport_width"]; ok {
			items["viewport_width"] = vw
		}
		if vh, ok := ls["viewport_height"]; ok {
			items["viewport_height"] = vh
		}
		if curURL, ok := ls["current_url"].(string); ok && strings.TrimSpace(curURL) != "" {
			items["current_url"] = curURL
		}
		if novnc, ok := ls["fallback_novnc_url"].(string); ok && strings.TrimSpace(novnc) != "" {
			items["fallback_novnc_url"] = novnc
		}
		blocks = append(blocks, toolrpc.EvidenceBlock{
			Type:  "live_view",
			Title: "远程实时交互视图",
			Items: items,
		})
	}

	kvItems := map[string]any{}
	if gc, ok := outMap["guard_code"].(string); ok && gc != "" {
		kvItems["guard_code"] = gc
	}
	if gn, ok := outMap["guard_name"].(string); ok && gn != "" {
		kvItems["guard_name"] = gn
	}
	if reason, ok := outMap["reason"].(string); ok && reason != "" {
		kvItems["reason"] = reason
	}
	if u, ok := outMap["url"].(string); ok && u != "" {
		kvItems["url"] = u
	}
	if diag, ok := outMap["diagnostics"].(map[string]any); ok {
		if u, ok := diag["url"].(string); ok && u != "" && kvItems["url"] == nil {
			kvItems["url"] = u
		}
		if title, ok := diag["title"].(string); ok && title != "" {
			kvItems["title"] = title
		}
	}
	if len(kvItems) > 0 {
		blocks = append(blocks, toolrpc.EvidenceBlock{
			Type:  "kv",
			Title: "现场诊断信息",
			Items: kvItems,
		})
	}

	return blocks
}
