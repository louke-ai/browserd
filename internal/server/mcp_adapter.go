//go:build !no_mcp

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"browserd/internal/mcp"
)

const (
	// DefaultMCPToolset exposes the 15 eager core tools plus browser_more by default
	// to keep LLM context token consumption low.
	DefaultMCPToolset = "core"
	// DefaultMCPToolPrefix prefixes every MCP tool name.
	DefaultMCPToolPrefix = "browser_"
)

// MCPOptions configures how browser actions are exposed over MCP.
type MCPOptions struct {
	// Toolset selects exposed standalone tools: "core" (default), "all", or a
	// comma-separated list of action groups (e.g. "core,tabs_frames,recording_playbook").
	Toolset string
	// Prefix is prepended to each exposed tool name (default "browser_").
	Prefix string
	// DisableMoreTool omits the lazy-load fallback router tool (e.g. browser_more)
	// when some actions are not exposed as standalone tools.
	DisableMoreTool bool
}

// ParseMCPToolset expands a toolset expression into the set of standalone action names.
func ParseMCPToolset(raw string) (map[string]bool, error) {
	spec := strings.TrimSpace(strings.ToLower(raw))
	if spec == "" {
		spec = DefaultMCPToolset
	}

	catalog := ActionCatalog()
	validGroups := make(map[string]bool)
	for _, g := range ActionGroups() {
		validGroups[g] = true
	}

	selected := make(map[string]bool)
	parts := strings.Split(spec, ",")
	tokenCount := 0
	for _, part := range parts {
		tok := strings.TrimSpace(part)
		if tok == "" {
			continue
		}
		tokenCount++
		if tok == "all" {
			for _, def := range catalog {
				selected[def.Name] = true
			}
			continue
		}
		if tok == "core" {
			for _, def := range catalog {
				if !def.DeferLoad || def.Group == "core" {
					selected[def.Name] = true
				}
			}
			continue
		}
		if !validGroups[tok] {
			allowed := append([]string{"all"}, ActionGroups()...)
			return nil, fmt.Errorf("invalid MCP toolset %q (allowed: %s)", tok, strings.Join(allowed, ", "))
		}
		for _, def := range catalog {
			if def.Group == tok {
				selected[def.Name] = true
			}
		}
	}
	if tokenCount == 0 {
		return nil, fmt.Errorf("MCP toolset cannot be empty")
	}
	return selected, nil
}

// BuildMCPServer constructs a zero-dependency MCP server exposing browserd actions.
func (s *Server) BuildMCPServer(opts MCPOptions) (*mcp.Server, error) {
	selected, err := ParseMCPToolset(opts.Toolset)
	if err != nil {
		return nil, err
	}
	prefix := opts.Prefix
	if prefix == "" {
		prefix = DefaultMCPToolPrefix
	}

	catalog := ActionCatalog()
	var hidden []ActionDef
	for _, def := range catalog {
		if !selected[def.Name] {
			hidden = append(hidden, def)
		}
	}

	instructions := "Native low-fingerprint browser runtime (Zero-Runtime CDP & biomechanical kinematics). " +
		"Prefer AXTree + ref/snapshot_id for low-token interaction and use " + prefix + "batch for multi-step forms/clicks. " +
		"Screenshots are returned automatically as image content blocks."
	if len(hidden) > 0 && !opts.DisableMoreTool {
		instructions += fmt.Sprintf(" %d deferred actions are available through %smore (set describe=true to inspect an action's full inputSchema before executing).", len(hidden), prefix)
	}

	mcpSrv := mcp.NewServer(mcp.ServerInfoConfig{
		Name:         ToolName,
		Version:      ToolVersion,
		Instructions: instructions,
	})

	mcpSrv.SetSessionCloseHandler(func(sessionID string) {
		if s == nil || s.pool == nil || strings.TrimSpace(sessionID) == "" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.pool.ReleaseSession(ctx, "mcp-"+sessionID)
	})

	for _, def := range catalog {
		if !selected[def.Name] {
			continue
		}
		d := def
		mcpSrv.RegisterTool(mcp.Tool{
			Name:        prefix + d.Name,
			Description: formatMCPToolDescription(d),
			InputSchema: d.InputSchema,
			Annotations: &mcp.ToolAnnotations{
				Title:           d.Title,
				ReadOnlyHint:    mcp.BoolPtr(d.Risk == "L0"),
				DestructiveHint: mcp.BoolPtr(d.Name == "submit" || d.Name == "close"),
				OpenWorldHint:   mcp.BoolPtr(true),
			},
		}, func(ctx context.Context, callCtx mcp.CallContext, args json.RawMessage) mcp.CallToolResult {
			return s.invokeMCPAction(ctx, callCtx, d.Name, args)
		})
	}

	if len(hidden) > 0 && !opts.DisableMoreTool {
		s.registerMoreTool(mcpSrv, prefix, hidden, selected)
	}

	return mcpSrv, nil
}

func formatMCPToolDescription(def ActionDef) string {
	return fmt.Sprintf("[%s] %s", def.Risk, def.Description)
}

func (s *Server) registerMoreTool(mcpSrv *mcp.Server, prefix string, hidden []ActionDef, exposed map[string]bool) {
	hiddenMap := make(map[string]ActionDef, len(hidden))
	enumNames := make([]string, 0, len(hidden))
	groupOrder := ActionGroups()
	byGroup := make(map[string][]string)

	for _, def := range hidden {
		hiddenMap[def.Name] = def
		enumNames = append(enumNames, def.Name)
		byGroup[def.Group] = append(byGroup[def.Group], def.Name)
	}

	var groupSummaries []string
	for _, g := range groupOrder {
		if names := byGroup[g]; len(names) > 0 {
			groupSummaries = append(groupSummaries, g+": "+strings.Join(names, ", "))
		}
	}

	desc := "Execute or inspect deferred browser actions not exposed as standalone tools. " +
		"Set describe=true to fetch an action's full inputSchema before calling. " +
		"Available actions — " + strings.Join(groupSummaries, "; ") + "."

	schemaObj := map[string]any{
		"type":     "object",
		"required": []string{"action"},
		"properties": map[string]any{
			"action": map[string]any{
				"type":        "string",
				"enum":        enumNames,
				"description": "Deferred action name to inspect or execute.",
			},
			"params": map[string]any{
				"type":        "object",
				"description": "Input parameters for the action (optional when describe=true).",
			},
			"describe": map[string]any{
				"type":        "boolean",
				"description": "When true, return the action's full JSON inputSchema and metadata without executing it.",
			},
		},
	}
	schemaRaw, _ := json.Marshal(schemaObj)

	mcpSrv.RegisterTool(mcp.Tool{
		Name:        prefix + "more",
		Description: desc,
		InputSchema: schemaRaw,
		Annotations: &mcp.ToolAnnotations{
			Title:         "更多低频浏览器动作",
			OpenWorldHint: mcp.BoolPtr(true),
		},
	}, func(ctx context.Context, callCtx mcp.CallContext, args json.RawMessage) mcp.CallToolResult {
		var req struct {
			Action   string          `json:"action"`
			Params   json.RawMessage `json:"params"`
			Describe bool            `json:"describe"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return mcp.CallToolResult{
				IsError: true,
				Content: []mcp.ContentBlock{mcp.TextContent("invalid arguments: " + err.Error())},
			}
		}
		action := strings.TrimSpace(req.Action)
		def, ok := hiddenMap[action]
		if !ok {
			if exposed[action] {
				return mcp.CallToolResult{
					IsError: true,
					Content: []mcp.ContentBlock{mcp.TextContent(fmt.Sprintf("action %q is already exposed as standalone tool %s%s", action, prefix, action))},
				}
			}
			sortedNames := append([]string(nil), enumNames...)
			sort.Strings(sortedNames)
			return mcp.CallToolResult{
				IsError: true,
				Content: []mcp.ContentBlock{mcp.TextContent(fmt.Sprintf("unknown deferred action %q (available: %s)", action, strings.Join(sortedNames, ", ")))},
			}
		}

		paramsRaw := req.Params
		if len(bytes.TrimSpace(paramsRaw)) == 0 || bytes.Equal(bytes.TrimSpace(paramsRaw), []byte("null")) {
			paramsRaw = json.RawMessage(`{}`)
		}

		if req.Describe {
			inSchema, _, activeBranch, err := s.ResolveDynamicInputSchema(action, paramsRaw)
			if err != nil {
				return mcp.CallToolResult{
					IsError: true,
					Content: []mcp.ContentBlock{mcp.TextContent(err.Error())},
				}
			}
			payload := map[string]any{
				"action":       def.Name,
				"title":        def.Title,
				"description":  def.Description,
				"risk":         def.Risk,
				"group":        def.Group,
				"input_schema": json.RawMessage(inSchema),
			}
			if activeBranch != "" {
				payload["active_branch"] = activeBranch
			}
			b, _ := json.Marshal(payload)
			return mcp.CallToolResult{
				Content: []mcp.ContentBlock{mcp.TextContent(string(b))},
			}
		}

		return s.invokeMCPAction(ctx, callCtx, action, paramsRaw)
	})
}

func (s *Server) invokeMCPAction(ctx context.Context, callCtx mcp.CallContext, action string, args json.RawMessage) mcp.CallToolResult {
	execCtx := ActionExecContext{}
	if strings.TrimSpace(callCtx.SessionID) != "" {
		execCtx.TaskID = "mcp-" + callCtx.SessionID
	}
	var onProgress ProgressFunc
	if callCtx.Progress != nil {
		onProgress = func(pct int, message string) {
			callCtx.Progress.Notify(float64(pct), 100, message)
		}
	}
	res := s.ExecuteAction(ctx, action, args, execCtx, onProgress)
	return formatMCPActionResult(res)
}

func formatMCPActionResult(res ActionResult) mcp.CallToolResult {
	switch res.Outcome {
	case ActionOutcomeFailed:
		payload, _ := json.Marshal(map[string]any{
			"status":  "failed",
			"code":    res.ErrorCode,
			"message": res.ErrorMessage,
		})
		return mcp.CallToolResult{
			IsError: true,
			Content: []mcp.ContentBlock{mcp.TextContent(string(payload))},
		}

	case ActionOutcomeHumanAssist:
		outMap := make(map[string]any, len(res.OutputMap)+4)
		for k, v := range res.OutputMap {
			outMap[k] = v
		}
		outMap["status"] = "human_assist"
		if res.HumanAssist != nil {
			if res.HumanAssist.Reason != "" {
				outMap["reason"] = res.HumanAssist.Reason
			}
			if res.HumanAssist.GuardCode != "" {
				outMap["guard_code"] = res.HumanAssist.GuardCode
			}
			if res.HumanAssist.Message != "" {
				outMap["message"] = res.HumanAssist.Message
			}
			if res.HumanAssist.LiveSession != nil {
				outMap["live_session"] = res.HumanAssist.LiveSession
			}
			if res.HumanAssist.Diagnostics != nil {
				outMap["diagnostics"] = res.HumanAssist.Diagnostics
			}
		}
		cleaned, imgBlock := extractScreenshotBlock(outMap)
		textBytes, _ := json.Marshal(cleaned)
		content := []mcp.ContentBlock{mcp.TextContent(string(textBytes))}
		if imgBlock != nil {
			content = append(content, *imgBlock)
		}
		return mcp.CallToolResult{
			IsError: false,
			Content: content,
		}

	default:
		if len(res.OutputMap) > 0 {
			cleaned, imgBlock := extractScreenshotBlock(res.OutputMap)
			textBytes, _ := json.Marshal(cleaned)
			content := []mcp.ContentBlock{mcp.TextContent(string(textBytes))}
			if imgBlock != nil {
				content = append(content, *imgBlock)
			}
			return mcp.CallToolResult{Content: content}
		}
		text := string(res.RawOutput)
		if strings.TrimSpace(text) == "" {
			text = `{"status":"ok"}`
		}
		return mcp.CallToolResult{Content: []mcp.ContentBlock{mcp.TextContent(text)}}
	}
}

func extractScreenshotBlock(outMap map[string]any) (map[string]any, *mcp.ContentBlock) {
	if b64, ok := outMap["screenshot_base64"].(string); ok && strings.TrimSpace(b64) != "" {
		mimeType, _ := outMap["screenshot_mime_type"].(string)
		cleaned := cloneMap(outMap)
		cleaned["screenshot_base64"] = "[attached as image content]"
		img := mcp.ImageContent(b64, mimeType)
		return cleaned, &img
	}
	if diag, ok := outMap["diagnostics"].(map[string]any); ok {
		if b64, ok := diag["screenshot_base64"].(string); ok && strings.TrimSpace(b64) != "" {
			mimeType, _ := diag["screenshot_mime_type"].(string)
			cleaned := cloneMap(outMap)
			diagCopy := cloneMap(diag)
			diagCopy["screenshot_base64"] = "[attached as image content]"
			cleaned["diagnostics"] = diagCopy
			img := mcp.ImageContent(b64, mimeType)
			return cleaned, &img
		}
	}
	return outMap, nil
}

func cloneMap(src map[string]any) map[string]any {
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}
