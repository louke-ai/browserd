//go:build !no_mcp

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"browserd/internal/mcp"
)

func TestBuildMCPServerToolsets(t *testing.T) {
	srv := NewServer(0, nil, nil)

	// Default ("core"): 15 eager core tools + 1 browser_more = 16 tools.
	coreSrv, err := srv.BuildMCPServer(MCPOptions{})
	if err != nil {
		t.Fatalf("BuildMCPServer(core) failed: %v", err)
	}
	coreTools := coreSrv.Tools()
	if len(coreTools) != 16 {
		t.Fatalf("expected 16 tools in default core mode (15 core + browser_more), got %d", len(coreTools))
	}
	hasMore := false
	hasNavigate := false
	hasStatus := false
	for _, tool := range coreTools {
		switch tool.Name {
		case "browser_more":
			hasMore = true
		case "browser_navigate":
			hasNavigate = true
		case "browser_status":
			hasStatus = true
		}
	}
	if !hasMore || !hasNavigate || hasStatus {
		t.Fatalf("unexpected core toolset composition: hasMore=%v hasNavigate=%v hasStatus=%v", hasMore, hasNavigate, hasStatus)
	}

	// "all": 37 standalone tools, no browser_more.
	allSrv, err := srv.BuildMCPServer(MCPOptions{Toolset: "all"})
	if err != nil {
		t.Fatalf("BuildMCPServer(all) failed: %v", err)
	}
	allTools := allSrv.Tools()
	if len(allTools) != 37 {
		t.Fatalf("expected 37 tools in all mode, got %d", len(allTools))
	}
	for _, tool := range allTools {
		if tool.Name == "browser_more" {
			t.Fatalf("browser_more should be omitted in all mode")
		}
	}

	// Combined group selection: core (15) + session_admin (4) + browser_more (1) = 20.
	comboSrv, err := srv.BuildMCPServer(MCPOptions{Toolset: "core,session_admin"})
	if err != nil {
		t.Fatalf("BuildMCPServer(core,session_admin) failed: %v", err)
	}
	comboTools := comboSrv.Tools()
	if len(comboTools) != 20 {
		t.Fatalf("expected 20 tools in core,session_admin mode, got %d", len(comboTools))
	}

	// DisableMoreTool omits browser_more even in core mode.
	strictCoreSrv, err := srv.BuildMCPServer(MCPOptions{Toolset: "core", DisableMoreTool: true})
	if err != nil {
		t.Fatalf("BuildMCPServer(core, DisableMoreTool) failed: %v", err)
	}
	if len(strictCoreSrv.Tools()) != 15 {
		t.Fatalf("expected 15 tools when DisableMoreTool=true, got %d", len(strictCoreSrv.Tools()))
	}

	// Invalid toolset returns clear error.
	if _, err := srv.BuildMCPServer(MCPOptions{Toolset: "core,nonexistent"}); err == nil {
		t.Fatalf("expected error for invalid toolset")
	}
}

func TestMCPMoreDescribeAndExecuteViaStdio(t *testing.T) {
	srv := NewServer(0, nil, nil)
	mcpSrv, err := srv.BuildMCPServer(MCPOptions{Toolset: "core"})
	if err != nil {
		t.Fatal(err)
	}

	reqs := []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"browser_more","arguments":{"action":"status","describe":true}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"browser_more","arguments":{"action":"status","params":{}}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"browser_more","arguments":{"action":"navigate","params":{}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"browser_more","arguments":{"action":"bogus","params":{}}}}`,
	}

	var out bytes.Buffer
	if err := mcpSrv.ServeStdio(context.Background(), strings.NewReader(strings.Join(reqs, "\n")+"\n"), &out); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}

	responses := make(map[string]mcp.Response)
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var r mcp.Response
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("invalid response frame %q: %v", line, err)
		}
		responses[string(r.ID)] = r
	}

	decodeResult := func(id string) mcp.CallToolResult {
		t.Helper()
		raw, _ := json.Marshal(responses[id].Result)
		var res mcp.CallToolResult
		if err := json.Unmarshal(raw, &res); err != nil {
			t.Fatalf("decode call result %s: %v", id, err)
		}
		return res
	}

	// 1. describe=true returns full schema without executing.
	descRes := decodeResult("1")
	if descRes.IsError || len(descRes.Content) != 1 || !strings.Contains(descRes.Content[0].Text, `"input_schema"`) {
		t.Fatalf("unexpected describe result: %+v", descRes)
	}

	// 2. execute status succeeds.
	execRes := decodeResult("2")
	if execRes.IsError || len(execRes.Content) != 1 || !strings.Contains(execRes.Content[0].Text, `"profiles"`) {
		t.Fatalf("unexpected status exec result: %+v", execRes)
	}

	// 3. calling an already exposed core action via browser_more returns helpful error.
	exposedRes := decodeResult("3")
	if !exposedRes.IsError || !strings.Contains(exposedRes.Content[0].Text, "browser_navigate") {
		t.Fatalf("expected helpful error for exposed action, got: %+v", exposedRes)
	}

	// 4. unknown deferred action returns error.
	bogusRes := decodeResult("4")
	if !bogusRes.IsError || !strings.Contains(bogusRes.Content[0].Text, "unknown deferred action") {
		t.Fatalf("expected unknown deferred action error, got: %+v", bogusRes)
	}
}

func TestMCPAllModeStatusViaHTTP(t *testing.T) {
	srv := NewServer(0, nil, nil)
	if err := srv.SetMCPToolset("all"); err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	// Initialize session.
	initReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`))
	initW := httptest.NewRecorder()
	h.ServeHTTP(initW, initReq)
	sessionID := initW.Header().Get(mcp.SessionHeader)
	if initW.Code != http.StatusOK || sessionID == "" {
		t.Fatalf("initialize failed: code=%d session=%q body=%s", initW.Code, sessionID, initW.Body.String())
	}

	// Execute standalone browser_status tool.
	callReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"browser_status","arguments":{}}}`))
	callReq.Header.Set(mcp.SessionHeader, sessionID)
	callW := httptest.NewRecorder()
	h.ServeHTTP(callW, callReq)
	if callW.Code != http.StatusOK {
		t.Fatalf("tools/call failed: code=%d body=%s", callW.Code, callW.Body.String())
	}
	var rpcResp struct {
		Result mcp.CallToolResult `json:"result"`
		Error  *mcp.RPCError      `json:"error"`
	}
	if err := json.Unmarshal(callW.Body.Bytes(), &rpcResp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if rpcResp.Error != nil || rpcResp.Result.IsError || len(rpcResp.Result.Content) != 1 {
		t.Fatalf("unexpected browser_status response: %+v", rpcResp)
	}
}

func TestFormatMCPActionResultExtractsScreenshots(t *testing.T) {
	// Top-level screenshot_base64 becomes an image block and is stripped from text JSON.
	topRes := formatMCPActionResult(ActionResult{
		Outcome: ActionOutcomeCompleted,
		OutputMap: map[string]any{
			"status":               "ok",
			"screenshot_base64":    "iVBORw0KGgo=",
			"screenshot_mime_type": "image/png",
		},
	})
	if topRes.IsError || len(topRes.Content) != 2 {
		t.Fatalf("expected text + image blocks, got %+v", topRes)
	}
	if strings.Contains(topRes.Content[0].Text, "iVBORw0KGgo=") || !strings.Contains(topRes.Content[0].Text, "[attached as image content]") {
		t.Fatalf("expected base64 stripped from text block, got %s", topRes.Content[0].Text)
	}
	if topRes.Content[1].Type != "image" || topRes.Content[1].Data != "iVBORw0KGgo=" || topRes.Content[1].MimeType != "image/png" {
		t.Fatalf("unexpected image block: %+v", topRes.Content[1])
	}

	// Human-assist with nested diagnostics screenshot also splits out the image and keeps IsError=false.
	haRes := formatMCPActionResult(ActionResult{
		Outcome: ActionOutcomeHumanAssist,
		HumanAssist: &HumanAssistDetails{
			Reason:    "human assistance required",
			GuardCode: "captcha_detected",
			Message:   "please solve captcha",
			Diagnostics: map[string]any{
				"url":                  "https://example.test",
				"screenshot_base64":    "/9j/4AAQ",
				"screenshot_mime_type": "image/jpeg",
			},
			LiveSession: map[string]any{"ui_path": "/live/tok/ui"},
		},
	})
	if haRes.IsError || len(haRes.Content) != 2 {
		t.Fatalf("expected human_assist with text + image blocks and IsError=false, got %+v", haRes)
	}
	if strings.Contains(haRes.Content[0].Text, "/9j/4AAQ") || !strings.Contains(haRes.Content[0].Text, `"status":"human_assist"`) {
		t.Fatalf("unexpected human_assist text block: %s", haRes.Content[0].Text)
	}
	if haRes.Content[1].Type != "image" || haRes.Content[1].MimeType != "image/jpeg" {
		t.Fatalf("unexpected human_assist image block: %+v", haRes.Content[1])
	}

	// Failed action sets IsError=true.
	failRes := formatMCPActionResult(ActionResult{
		Outcome:      ActionOutcomeFailed,
		ErrorCode:    "E_BROWSER_EXEC",
		ErrorMessage: "element not found",
	})
	if !failRes.IsError || !strings.Contains(failRes.Content[0].Text, "element not found") {
		t.Fatalf("unexpected failed result: %+v", failRes)
	}
}
