package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func newTestMCPServer() *Server {
	srv := NewServer(ServerInfoConfig{
		Name:         "browserd-test",
		Version:      "2.0.0",
		Instructions: "test instructions",
	})
	srv.RegisterTool(Tool{
		Name:        "browser_echo",
		Description: "Echo input text",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`),
		Annotations: &ToolAnnotations{
			Title:        "Echo",
			ReadOnlyHint: BoolPtr(true),
		},
	}, func(_ context.Context, callCtx CallContext, args json.RawMessage) CallToolResult {
		var in struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(args, &in)
		if callCtx.Progress != nil {
			callCtx.Progress.Notify(50, 100, "halfway")
			callCtx.Progress.Notify(100, 100, "done")
		}
		return CallToolResult{
			Content: []ContentBlock{TextContent(in.Text + ":" + callCtx.SessionID)},
		}
	})
	srv.RegisterTool(Tool{
		Name:        "browser_image",
		Description: "Return image block",
		InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
	}, func(_ context.Context, _ CallContext, _ json.RawMessage) CallToolResult {
		return CallToolResult{
			Content: []ContentBlock{
				TextContent("ok"),
				ImageContent("aGVsbG8=", "image/png"),
			},
		}
	})
	srv.RegisterTool(Tool{
		Name:        "browser_fail",
		Description: "Return tool error",
		InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
	}, func(_ context.Context, _ CallContext, _ json.RawMessage) CallToolResult {
		return CallToolResult{
			IsError: true,
			Content: []ContentBlock{TextContent("boom")},
		}
	})
	srv.RegisterTool(Tool{
		Name:        "browser_panic",
		Description: "Panic inside handler",
		InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
	}, func(_ context.Context, _ CallContext, _ json.RawMessage) CallToolResult {
		panic("unexpected crash")
	})
	return srv
}

func TestServeStdioLifecycle(t *testing.T) {
	srv := newTestMCPServer()
	lines := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"cli","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":"ping-2","method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"browser_echo","arguments":{"text":"hi"},"_meta":{"progressToken":"tok-9"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"browser_image","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"browser_fail","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"browser_panic","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"missing","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"unknown/method"}`,
		`{not-json`,
	}

	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), strings.NewReader(strings.Join(lines, "\n")+"\n"), &out); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}

	// Collect frames (responses by id + notifications).
	responses := make(map[string]Response)
	var notifications []Notification
	scanner := bufio.NewScanner(&out)
	for scanner.Scan() {
		raw := scanner.Bytes()
		var probe struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal(raw, &probe); err != nil {
			t.Fatalf("invalid json output frame %q: %v", string(raw), err)
		}
		if len(probe.ID) == 0 && probe.Method != "" {
			var n Notification
			if err := json.Unmarshal(raw, &n); err != nil {
				t.Fatalf("unmarshal notification: %v", err)
			}
			notifications = append(notifications, n)
			continue
		}
		var r Response
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		responses[string(r.ID)] = r
	}

	// Notification must not produce a response; 10 requests produce 10 responses.
	if len(responses) != 10 {
		t.Fatalf("expected 10 responses, got %d (%+v)", len(responses), responses)
	}
	if len(notifications) != 2 {
		t.Fatalf("expected 2 progress notifications, got %d (%+v)", len(notifications), notifications)
	}
	if notifications[0].Method != MethodNotifyProgress {
		t.Fatalf("expected %s, got %s", MethodNotifyProgress, notifications[0].Method)
	}

	// Verify initialize negotiated requested legacy version.
	initRaw, _ := json.Marshal(responses["1"].Result)
	var initRes InitializeResult
	if err := json.Unmarshal(initRaw, &initRes); err != nil {
		t.Fatalf("unmarshal init result: %v", err)
	}
	if initRes.ProtocolVersion != LegacyProtocolVersion {
		t.Fatalf("expected negotiated version %q, got %q", LegacyProtocolVersion, initRes.ProtocolVersion)
	}
	if initRes.Capabilities.Tools == nil || initRes.ServerInfo.Name != "browserd-test" {
		t.Fatalf("unexpected init result: %+v", initRes)
	}

	// Verify string ID round-trip.
	if _, ok := responses[`"ping-2"`]; !ok {
		t.Fatalf("expected string id ping-2 response, got keys: %v", responses)
	}

	// Verify tools/list preserves registration order.
	listRaw, _ := json.Marshal(responses["3"].Result)
	var listRes ListToolsResult
	_ = json.Unmarshal(listRaw, &listRes)
	if len(listRes.Tools) != 4 || listRes.Tools[0].Name != "browser_echo" {
		t.Fatalf("unexpected tools/list: %+v", listRes)
	}

	// Verify echo carries stdio session id.
	callRaw, _ := json.Marshal(responses["4"].Result)
	var callRes CallToolResult
	_ = json.Unmarshal(callRaw, &callRes)
	if len(callRes.Content) != 1 || !strings.HasPrefix(callRes.Content[0].Text, "hi:stdio-") {
		t.Fatalf("unexpected echo result: %+v", callRes)
	}

	// Verify image content block.
	imgRaw, _ := json.Marshal(responses["5"].Result)
	var imgRes CallToolResult
	_ = json.Unmarshal(imgRaw, &imgRes)
	if len(imgRes.Content) != 2 || imgRes.Content[1].Type != "image" || imgRes.Content[1].MimeType != "image/png" {
		t.Fatalf("unexpected image result: %+v", imgRes)
	}

	// Verify tool error.
	failRaw, _ := json.Marshal(responses["6"].Result)
	var failRes CallToolResult
	_ = json.Unmarshal(failRaw, &failRes)
	if !failRes.IsError || failRes.Content[0].Text != "boom" {
		t.Fatalf("unexpected fail result: %+v", failRes)
	}

	// Verify error codes.
	if responses["7"].Error == nil || responses["7"].Error.Code != ErrCodeInternal {
		t.Fatalf("expected internal error for panic, got %+v", responses["7"])
	}
	if responses["8"].Error == nil || responses["8"].Error.Code != ErrCodeInvalidParams {
		t.Fatalf("expected invalid params for unknown tool, got %+v", responses["8"])
	}
	if responses["9"].Error == nil || responses["9"].Error.Code != ErrCodeMethodNotFound {
		t.Fatalf("expected method not found, got %+v", responses["9"])
	}
	if responses["null"].Error == nil || responses["null"].Error.Code != ErrCodeParse {
		t.Fatalf("expected parse error with null id, got %+v", responses["null"])
	}
}

func TestStreamableHTTPLifecycle(t *testing.T) {
	srv := newTestMCPServer()
	var closed atomic.Value
	srv.SetSessionCloseHandler(func(sessionID string) {
		closed.Store(sessionID)
	})

	h := srv.HTTPHandler()
	do := func(req *http.Request) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	// GET should return 405 Method Not Allowed.
	getResp := do(httptest.NewRequest(http.MethodGet, "/mcp", nil))
	if getResp.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on GET, got %d", getResp.Code)
	}

	// Invalid JSON returns -32700.
	badReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader("{bad"))
	badReq.Header.Set("Content-Type", "application/json")
	badResp := do(badReq)
	var badRPC Response
	_ = json.NewDecoder(badResp.Body).Decode(&badRPC)
	if badRPC.Error == nil || badRPC.Error.Code != ErrCodeParse {
		t.Fatalf("expected parse error, got %+v", badRPC)
	}

	// initialize creates session and returns Mcp-Session-Id header.
	initReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`))
	initReq.Header.Set("Content-Type", "application/json")
	initResp := do(initReq)
	sessionID := initResp.Header().Get(SessionHeader)
	var initRPC Response
	_ = json.NewDecoder(initResp.Body).Decode(&initRPC)
	if initResp.Code != http.StatusOK || sessionID == "" || initRPC.Error != nil {
		t.Fatalf("initialize failed: status=%d session=%q resp=%+v", initResp.Code, sessionID, initRPC)
	}

	// Notification returns 202 Accepted.
	notifReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	notifReq.Header.Set(SessionHeader, sessionID)
	notifResp := do(notifReq)
	if notifResp.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for notification, got %d", notifResp.Code)
	}

	// Stateless call (without Mcp-Session-Id) succeeds.
	statelessReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"browser_echo","arguments":{"text":"solo"}}}`))
	statelessReq.Header.Set("Content-Type", "application/json")
	statelessResp := do(statelessReq)
	var statelessRPC Response
	_ = json.NewDecoder(statelessResp.Body).Decode(&statelessRPC)
	if statelessResp.Code != http.StatusOK || statelessRPC.Error != nil {
		t.Fatalf("stateless call failed: status=%d resp=%+v", statelessResp.Code, statelessRPC)
	}

	// SSE streaming call emits progress notifications followed by final response.
	sseReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"browser_echo","arguments":{"text":"stream"},"_meta":{"progressToken":42}}}`))
	sseReq.Header.Set("Content-Type", "application/json")
	sseReq.Header.Set("Accept", "text/event-stream")
	sseReq.Header.Set(SessionHeader, sessionID)
	sseResp := do(sseReq)
	body := sseResp.Body.String()
	if !strings.Contains(sseResp.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected text/event-stream content-type, got %q", sseResp.Header().Get("Content-Type"))
	}
	if strings.Count(body, "event: message") != 3 || !strings.Contains(body, `"stream:`+sessionID+`"`) {
		t.Fatalf("unexpected SSE payload: %s", body)
	}

	// DELETE /mcp terminates session and invokes close handler.
	delReq := httptest.NewRequest(http.MethodDelete, "/mcp", nil)
	delReq.Header.Set(SessionHeader, sessionID)
	delResp := do(delReq)
	if delResp.Code != http.StatusNoContent {
		t.Fatalf("expected 204 on DELETE, got %d", delResp.Code)
	}
	if got, _ := closed.Load().(string); got != sessionID {
		t.Fatalf("expected close handler for %q, got %q", sessionID, got)
	}

	// Reusing deleted session returns 404 Not Found.
	reuseReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":4,"method":"ping"}`))
	reuseReq.Header.Set(SessionHeader, sessionID)
	reuseResp := do(reuseReq)
	if reuseResp.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for deleted session, got %d", reuseResp.Code)
	}
}
