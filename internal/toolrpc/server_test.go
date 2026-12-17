package toolrpc

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStdioAndHTTPRPC(t *testing.T) {
	srv := NewServer(ToolDescriptor{
		Name:        "demo-echo",
		Version:     "1.0.0",
		Description: "Echo test tool",
		TestCases: []ToolTestCase{
			{Name: "echo", Action: "echo", Input: json.RawMessage(`{"msg":"hi"}`), ExpectedSub: "hi"},
		},
	})
	srv.HandleAction("echo", ActionSpec{
		Title:          "回显",
		Description:    "Echoes input message",
		Risk:           "L0",
		SupportsStream: true,
		InputSchema:    json.RawMessage(`{"type":"object","required":["msg"],"properties":{"msg":{"type":"string","title":"消息","description":"要回显的消息"}}}`),
		OutputSchema:   json.RawMessage(`{"type":"object","properties":{"echo":{"type":"string","title":"结果","description":"回显结果"}}}`),
	}, func(_ context.Context, input json.RawMessage, _ ExecContext, notify *Notifier) (ExecuteResult, error) {
		var in struct {
			Msg string `json:"msg"`
		}
		_ = json.Unmarshal(input, &in)
		notify.Progress(50, "echoing")
		return Completed(map[string]string{"echo": in.Msg})
	})

	// 1. Test Stdio NDJSON streaming
	inBuf := bytes.NewBufferString(`{"jsonrpc":"2.0","id":"1","method":"tool.execute","params":{"action":"echo","input":{"msg":"hello"}}}` + "\n")
	var outBuf bytes.Buffer
	if err := srv.ServeStdio(context.Background(), inBuf, &outBuf, true); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(outBuf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 NDJSON lines (1 notify + 1 response), got %d:\n%s", len(lines), outBuf.String())
	}
	if !strings.Contains(lines[0], "notify.progress") || !strings.Contains(lines[1], `"echo":"hello"`) {
		t.Fatalf("unexpected stdio output:\n%s", outBuf.String())
	}

	// 2. Test HTTP-RPC SSE streaming
	req := httptest.NewRequest(http.MethodPost, "/rpc", strings.NewReader(`{"jsonrpc":"2.0","id":"2","method":"tool.execute","params":{"action":"echo","input":{"msg":"sse"}}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	rec := httptest.NewRecorder()
	srv.HTTPHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected 200 SSE, got code=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Body.String(), "event: notification") || !strings.Contains(rec.Body.String(), `"echo":"sse"`) {
		t.Fatalf("unexpected SSE body:\n%s", rec.Body.String())
	}

	// 3. Test tool.test self-test
	testRes := srv.runSelfTest(context.Background())
	if !testRes.Success || len(testRes.TestResults) != 1 {
		t.Fatalf("expected self-test pass, got %+v", testRes)
	}
}

func TestStdioConcurrentCancelDeadlinePanicAndVerify(t *testing.T) {
	srv := NewServer(ToolDescriptor{Name: "lok-test", Version: "1.0.0"})
	started := make(chan struct{})
	srv.HandleAction("slow", ActionSpec{Risk: "L0"}, func(ctx context.Context, _ json.RawMessage, _ ExecContext, notify *Notifier) (ExecuteResult, error) {
		notify.Heartbeat()
		close(started)
		<-ctx.Done()
		return Failed("E_CANCELLED", ctx.Err().Error(), true), nil
	})
	srv.HandleAction("deadline", ActionSpec{Risk: "L0"}, func(ctx context.Context, _ json.RawMessage, _ ExecContext, _ *Notifier) (ExecuteResult, error) {
		<-ctx.Done()
		return Failed("E_TIMEOUT", ctx.Err().Error(), true), nil
	})
	srv.HandleAction("boom", ActionSpec{Risk: "L0"}, func(_ context.Context, _ json.RawMessage, _ ExecContext, _ *Notifier) (ExecuteResult, error) {
		panic("unexpected crash")
	})

	// 1. Concurrent stdio daemon cancel
	pr, pw := io.Pipe()
	var outBuf bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- srv.ServeStdio(context.Background(), pr, &outBuf, false)
	}()

	_, _ = io.WriteString(pw, `{"jsonrpc":"2.0","id":"req-slow","method":"tool.execute","params":{"action":"slow","input":{}}}`+"\n")
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("slow action did not start")
	}
	_, _ = io.WriteString(pw, `{"jsonrpc":"2.0","id":"req-cancel","method":"tool.cancel","params":{"job_id":"req-slow"}}`+"\n")
	_, _ = io.WriteString(pw, `{"jsonrpc":"2.0","id":"req-cancel-miss","method":"tool.cancel","params":{"job_id":"non-existent"}}`+"\n")
	_, _ = io.WriteString(pw, `{"jsonrpc":"2.0","id":"req-boom","method":"tool.execute","params":{"action":"boom","input":{}}}`+"\n")
	_, _ = io.WriteString(pw, `{"jsonrpc":"2.0","id":"req-verify","method":"tool.verify","params":{"action":"slow","input":{}}}`+"\n")
	_ = pw.Close()

	if err := <-done; err != nil {
		t.Fatalf("ServeStdio returned error: %v", err)
	}
	out := outBuf.String()
	if !strings.Contains(out, `"notify.heartbeat"`) {
		t.Fatalf("expected heartbeat notification in output:\n%s", out)
	}
	if !strings.Contains(out, `"E_CANCELLED"`) || !strings.Contains(out, `"cancelled":true`) || !strings.Contains(out, `"cancelled":false`) {
		t.Fatalf("expected cancel hit & miss in output:\n%s", out)
	}
	if !strings.Contains(out, `"code":-32603`) || !strings.Contains(out, `unexpected crash`) {
		t.Fatalf("expected panic recovery -32603 in output:\n%s", out)
	}
	if !strings.Contains(out, `"status":"unknown"`) {
		t.Fatalf("expected default verify status unknown in output:\n%s", out)
	}

	// 2. DeadlineMS propagation
	deadlineMS := time.Now().Add(80 * time.Millisecond).UnixMilli()
	paramsJSON, _ := json.Marshal(ActionCallParams{
		Action:  "deadline",
		Input:   json.RawMessage(`{}`),
		Context: &ExecContext{DeadlineMS: deadlineMS},
	})
	resp := srv.dispatch(context.Background(), RPCRequest{
		JSONRPC: JSONRPCVersion,
		ID:      "req-deadline",
		Method:  MethodExecute,
		Params:  paramsJSON,
	}, nil)
	resJSON, _ := json.Marshal(resp)
	if !strings.Contains(string(resJSON), "context deadline exceeded") {
		t.Fatalf("expected deadline exceeded, got: %s", string(resJSON))
	}
}
