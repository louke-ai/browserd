package toolrpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const maxFrameBytes = 4 * 1024 * 1024

// Notifier lets an action handler emit real-time JSON-RPC notifications (progress, log, artifact).
type Notifier struct {
	emit func(method string, params any)
}

func (n *Notifier) Progress(pct int, message string, stage ...string) {
	if n == nil || n.emit == nil {
		return
	}
	st := ""
	if len(stage) > 0 {
		st = stage[0]
	}
	n.emit(NotifyProgress, map[string]any{"pct": pct, "message": message, "stage": st})
}

func (n *Notifier) Log(level, message string, fields map[string]any) {
	if n == nil || n.emit == nil {
		return
	}
	p := map[string]any{"level": level, "message": message}
	if len(fields) > 0 {
		p["fields"] = fields
	}
	n.emit(NotifyLog, p)
}

func (n *Notifier) EmitArtifactPath(name, mime, workspaceRelPath string) {
	if n == nil || n.emit == nil {
		return
	}
	n.emit(NotifyArtifact, map[string]any{
		"name":               name,
		"mime":               mime,
		"workspace_rel_path": workspaceRelPath,
	})
}

func (n *Notifier) EmitArtifactBase64(name, mime string, data []byte) {
	if n == nil || n.emit == nil {
		return
	}
	n.emit(NotifyArtifact, map[string]any{
		"name":   name,
		"mime":   mime,
		"base64": base64.StdEncoding.EncodeToString(data),
	})
}

func (n *Notifier) Heartbeat() {
	if n == nil || n.emit == nil {
		return
	}
	n.emit(NotifyHeartbeat, map[string]any{
		"ts": time.Now().UTC().Format(time.RFC3339),
	})
}

type ActionHandler func(ctx context.Context, input json.RawMessage, execCtx ExecContext, notify *Notifier) (ExecuteResult, error)
type PreviewHandler func(ctx context.Context, action string, input json.RawMessage, execCtx ExecContext) (PreviewPlan, error)
type VerifyHandler func(ctx context.Context, action string, input, prevOutput json.RawMessage, execCtx ExecContext) (VerifyResult, error)
type SchemaResolveHandler func(ctx context.Context, action string, partialInput json.RawMessage, execCtx ExecContext) (DynamicSchemaResponse, error)
type JobPollHandler func(ctx context.Context, jobID string, execCtx ExecContext) (AsyncJobStatus, error)
type CancelHandler func(ctx context.Context, jobID string, execCtx ExecContext) error
type SelfTestHandler func(ctx context.Context) (ToolSelfTestResult, error)
type ConfigUpdateHandler func(ctx context.Context, params ConfigUpdateParams) (ConfigUpdateResult, error)

// Server hosts a standalone Louke JSON-RPC 2.0 tool across Stdio NDJSON and HTTP/UDS+SSE.
type Server struct {
	desc           ToolDescriptor
	handlers       map[string]ActionHandler
	previewFn      PreviewHandler
	verifyFn       VerifyHandler
	schemaFn       SchemaResolveHandler
	pollFn         JobPollHandler
	cancelFn       CancelHandler
	selfTestFn     SelfTestHandler
	configUpdateFn ConfigUpdateHandler
	inFlightMu     sync.Mutex
	inFlight       map[string]context.CancelFunc
}

func NewServer(desc ToolDescriptor) *Server {
	desc.ProtocolVersion = ProtocolVersion
	if desc.Actions == nil {
		desc.Actions = make(map[string]ActionSpec)
	}
	return &Server{
		desc:     desc,
		handlers: make(map[string]ActionHandler),
		inFlight: make(map[string]context.CancelFunc),
	}
}

func (s *Server) registerInFlight(keys []string, cancel context.CancelFunc) func() {
	var registered []string
	s.inFlightMu.Lock()
	if s.inFlight == nil {
		s.inFlight = make(map[string]context.CancelFunc)
	}
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		s.inFlight[k] = cancel
		registered = append(registered, k)
	}
	s.inFlightMu.Unlock()
	return func() {
		if len(registered) == 0 {
			return
		}
		s.inFlightMu.Lock()
		for _, k := range registered {
			delete(s.inFlight, k)
		}
		s.inFlightMu.Unlock()
	}
}

func (s *Server) cancelInFlight(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	s.inFlightMu.Lock()
	cancel, ok := s.inFlight[id]
	s.inFlightMu.Unlock()
	if ok && cancel != nil {
		cancel()
		return true
	}
	return false
}

func (s *Server) HandleAction(name string, spec ActionSpec, fn ActionHandler) {
	s.desc.Actions[name] = spec
	s.handlers[name] = fn
}

func (s *Server) HandlePreview(fn PreviewHandler)             { s.previewFn = fn }
func (s *Server) HandleVerify(fn VerifyHandler)               { s.verifyFn = fn }
func (s *Server) HandleSchemaResolve(fn SchemaResolveHandler) { s.schemaFn = fn }
func (s *Server) HandleJobPoll(fn JobPollHandler)             { s.pollFn = fn }
func (s *Server) HandleCancel(fn CancelHandler)               { s.cancelFn = fn }
func (s *Server) HandleSelfTest(fn SelfTestHandler)           { s.selfTestFn = fn }
func (s *Server) HandleConfigUpdate(fn ConfigUpdateHandler)   { s.configUpdateFn = fn }

func (s *Server) Descriptor() ToolDescriptor { return s.desc }

// RunCLI handles standard standalone tool CLI invocations:
//   - describe / --describe
//   - test / --test
//   - rpc [--oneshot]
func (s *Server) RunCLI(args []string) (handled bool, err error) {
	if len(args) == 0 {
		return false, nil
	}
	switch args[0] {
	case "describe", "--describe":
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return true, enc.Encode(s.desc)
	case "test", "--test":
		res := s.runSelfTest(context.Background())
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		if !res.Success {
			return true, errors.New(res.Message)
		}
		return true, nil
	case "rpc":
		oneshot := false
		for _, a := range args[1:] {
			if a == "--oneshot" {
				oneshot = true
			}
		}
		return true, s.ServeStdio(context.Background(), os.Stdin, os.Stdout, oneshot)
	default:
		return false, nil
	}
}

// ServeStdio serves JSON-RPC 2.0 NDJSON over r/w.
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer, oneshot bool) error {
	var writeMu sync.Mutex
	writeFrame := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		b = append(b, '\n')
		writeMu.Lock()
		defer writeMu.Unlock()
		_, err = w.Write(b)
		return err
	}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), maxFrameBytes)
	var wg sync.WaitGroup
	var writeErrMu sync.Mutex
	var firstWriteErr error
	recordWriteErr := func(err error) {
		if err == nil {
			return
		}
		writeErrMu.Lock()
		if firstWriteErr == nil {
			firstWriteErr = err
		}
		writeErrMu.Unlock()
	}

	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var req RPCRequest
		if err := json.Unmarshal(line, &req); err != nil {
			_ = writeFrame(RPCResponse{
				JSONRPC: JSONRPCVersion,
				Error:   &RPCError{Code: -32700, Message: "parse error: " + err.Error()},
			})
			if oneshot {
				return nil
			}
			continue
		}
		notify := &Notifier{
			emit: func(method string, params any) {
				_ = writeFrame(RPCNotification{JSONRPC: JSONRPCVersion, Method: method, Params: params})
			},
		}
		if oneshot {
			resp := s.dispatch(ctx, req, notify)
			if err := writeFrame(resp); err != nil {
				return err
			}
			return nil
		}
		wg.Add(1)
		go func(r RPCRequest, n *Notifier) {
			defer wg.Done()
			resp := s.dispatch(ctx, r, n)
			if err := writeFrame(resp); err != nil {
				recordWriteErr(err)
			}
		}(req, notify)
	}
	wg.Wait()
	if err := scanner.Err(); err != nil {
		return err
	}
	return firstWriteErr
}

// HTTPHandler returns an http.Handler exposing POST /rpc (JSON or SSE) and GET /health.
func (s *Server) HTTPHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":           "ok",
			"ref":              s.desc.Ref(),
			"protocol_version": ProtocolVersion,
		})
	})
	mux.HandleFunc("/rpc", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxFrameBytes+1))
		if err != nil || len(body) > maxFrameBytes {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var req RPCRequest
		if err := json.Unmarshal(body, &req); err != nil {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(RPCResponse{
				JSONRPC: JSONRPCVersion,
				Error:   &RPCError{Code: -32700, Message: "parse error: " + err.Error()},
			})
			return
		}

		wantsSSE := strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream")
		flusher, canFlush := w.(http.Flusher)

		if wantsSSE && req.Method == MethodExecute {
			var sseStarted bool
			var sseMu sync.Mutex
			notify := &Notifier{
				emit: func(method string, params any) {
					sseMu.Lock()
					defer sseMu.Unlock()
					if !sseStarted {
						w.Header().Set("Content-Type", "text/event-stream")
						w.Header().Set("Cache-Control", "no-cache")
						w.WriteHeader(http.StatusOK)
						sseStarted = true
					}
					frame, _ := json.Marshal(RPCNotification{JSONRPC: JSONRPCVersion, Method: method, Params: params})
					fmt.Fprintf(w, "event: notification\ndata: %s\n\n", frame)
					if canFlush {
						flusher.Flush()
					}
				},
			}
			resp := s.dispatch(r.Context(), req, notify)
			sseMu.Lock()
			defer sseMu.Unlock()
			if sseStarted {
				frame, _ := json.Marshal(resp)
				fmt.Fprintf(w, "event: response\ndata: %s\n\n", frame)
				if canFlush {
					flusher.Flush()
				}
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
			return
		}

		resp := s.dispatch(r.Context(), req, nil)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
	return mux
}

// ListenAndServeHTTP starts the HTTP-RPC server on either a Unix socket or a TCP port.
func (s *Server) ListenAndServeHTTP(unixSocket string, port int) error {
	return s.ListenAndServeHTTPContext(context.Background(), unixSocket, port)
}

// ListenAndServeHTTPContext starts the HTTP-RPC server with graceful shutdown bound to ctx.
func (s *Server) ListenAndServeHTTPContext(ctx context.Context, unixSocket string, port int) error {
	if unixSocket != "" && port > 0 {
		return errors.New("cannot specify both unix_socket and port")
	}
	var ln net.Listener
	var err error
	if unixSocket != "" {
		_ = os.Remove(unixSocket)
		ln, err = net.Listen("unix", unixSocket)
		if err != nil {
			return err
		}
		defer os.Remove(unixSocket)
	} else {
		if port <= 0 {
			port = 9223
		}
		ln, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			return err
		}
	}
	defer ln.Close()
	srv := &http.Server{
		Handler:           s.HTTPHandler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ln)
	}()
	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		err := <-errCh
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func (s *Server) dispatch(ctx context.Context, req RPCRequest, notify *Notifier) (resp RPCResponse) {
	defer func() {
		if r := recover(); r != nil {
			resp = RPCResponse{
				JSONRPC: JSONRPCVersion,
				ID:      req.ID,
				Error:   &RPCError{Code: -32603, Message: fmt.Sprintf("internal panic: %v", r)},
			}
		}
	}()
	okResp := func(res any) RPCResponse {
		return RPCResponse{JSONRPC: JSONRPCVersion, ID: req.ID, Result: res}
	}
	errResp := func(code int, msg string) RPCResponse {
		return RPCResponse{JSONRPC: JSONRPCVersion, ID: req.ID, Error: &RPCError{Code: code, Message: msg}}
	}

	switch req.Method {
	case MethodDescribe:
		return okResp(s.desc)

	case MethodTest:
		return okResp(s.runSelfTest(ctx))

	case MethodSchemaResolve:
		var p SchemaResolveParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp(-32602, "invalid params: "+err.Error())
		}
		if s.schemaFn != nil {
			execCtx := ExecContext{}
			if p.Context != nil {
				execCtx = *p.Context
			}
			res, err := s.schemaFn(ctx, p.Action, p.PartialInput, execCtx)
			if err != nil {
				return errResp(-32000, err.Error())
			}
			return okResp(res)
		}
		if spec, ok := s.desc.Actions[p.Action]; ok {
			return okResp(DynamicSchemaResponse{InputSchema: spec.InputSchema, OutputSchema: spec.OutputSchema})
		}
		return errResp(-32602, fmt.Sprintf("unknown action %q", p.Action))

	case MethodPreview:
		var p ActionCallParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp(-32602, "invalid params: "+err.Error())
		}
		execCtx := ExecContext{}
		if p.Context != nil {
			execCtx = *p.Context
		}
		if s.previewFn != nil {
			plan, err := s.previewFn(ctx, p.Action, p.Input, execCtx)
			if err != nil {
				return errResp(-32000, err.Error())
			}
			return okResp(plan)
		}
		return okResp(PreviewPlan{
			Summary: fmt.Sprintf("Execute %s.%s", s.desc.Name, p.Action),
			Details: p.Input,
		})

	case MethodExecute:
		var p ActionCallParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp(-32602, "invalid params: "+err.Error())
		}
		handler, ok := s.handlers[p.Action]
		if !ok {
			return errResp(-32602, fmt.Sprintf("unknown action %q", p.Action))
		}
		execCtx := ExecContext{}
		if p.Context != nil {
			execCtx = *p.Context
		}
		callCtx, cancel := context.WithCancel(ctx)
		if execCtx.DeadlineMS > 0 {
			var deadlineCancel context.CancelFunc
			// Support both relative remaining duration in ms (sent by Louke kernel: time.Until(dl).Milliseconds())
			// and absolute Unix epoch timestamps in ms (>= 2001-09-09).
			if execCtx.DeadlineMS < 1_000_000_000_000 {
				callCtx, deadlineCancel = context.WithTimeout(callCtx, time.Duration(execCtx.DeadlineMS)*time.Millisecond)
			} else {
				callCtx, deadlineCancel = context.WithDeadline(callCtx, time.UnixMilli(execCtx.DeadlineMS))
			}
			defer deadlineCancel()
		}
		var keys []string
		if req.ID != "" {
			keys = append(keys, req.ID)
		}
		if execCtx.IdempotencyKey != "" {
			keys = append(keys, execCtx.IdempotencyKey)
		}
		if execCtx.StepID != "" {
			keys = append(keys, execCtx.StepID)
		}
		unregister := s.registerInFlight(keys, cancel)
		defer func() {
			unregister()
			cancel()
		}()
		res, err := handler(callCtx, p.Input, execCtx, notify)
		if err != nil {
			return okResp(Failed("E_TOOL_ERROR", err.Error(), false))
		}
		if res.Outcome == "" {
			res.Outcome = OutcomeCompleted
		}
		return okResp(res)

	case MethodJobPoll:
		var p JobParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp(-32602, "invalid params: "+err.Error())
		}
		if s.pollFn == nil {
			return errResp(-32601, "async job polling not supported by this tool")
		}
		execCtx := ExecContext{}
		if p.Context != nil {
			execCtx = *p.Context
		}
		st, err := s.pollFn(ctx, p.JobID, execCtx)
		if err != nil {
			return errResp(-32000, err.Error())
		}
		return okResp(st)

	case MethodVerify:
		var p ActionCallParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp(-32602, "invalid params: "+err.Error())
		}
		execCtx := ExecContext{}
		if p.Context != nil {
			execCtx = *p.Context
		}
		if s.verifyFn != nil {
			v, err := s.verifyFn(ctx, p.Action, p.Input, p.PrevOutput, execCtx)
			if err != nil {
				return errResp(-32000, err.Error())
			}
			return okResp(v)
		}
		return okResp(VerifyResult{Status: "unknown", Message: "verify not implemented"})

	case MethodCancel:
		var p JobParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp(-32602, "invalid params: "+err.Error())
		}
		cancelled := s.cancelInFlight(p.JobID)
		if s.cancelFn != nil {
			execCtx := ExecContext{}
			if p.Context != nil {
				execCtx = *p.Context
			}
			if err := s.cancelFn(ctx, p.JobID, execCtx); err != nil {
				return errResp(-32000, err.Error())
			}
			cancelled = true
		}
		return okResp(map[string]bool{"cancelled": cancelled})

	case MethodConfigUpdate:
		var p ConfigUpdateParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp(-32602, "invalid params: "+err.Error())
		}
		if s.configUpdateFn == nil {
			return okResp(ConfigUpdateResult{Applied: false, RestartRequired: true, Message: "hot config reload not supported"})
		}
		res, err := s.configUpdateFn(ctx, p)
		if err != nil {
			return errResp(-32000, err.Error())
		}
		return okResp(res)

	default:
		return errResp(-32601, "method not found: "+req.Method)
	}
}

func (s *Server) runSelfTest(ctx context.Context) ToolSelfTestResult {
	start := time.Now()
	if s.selfTestFn != nil {
		res, err := s.selfTestFn(ctx)
		if res.Ref == "" {
			res.Ref = s.desc.Ref()
		}
		if res.ExecutedAt.IsZero() {
			res.ExecutedAt = start
		}
		if res.DurationNS <= 0 {
			res.DurationNS = time.Since(start)
		}
		if err != nil {
			res.Success = false
			if res.Message == "" {
				res.Message = err.Error()
			}
		}
		return res
	}

	res := ToolSelfTestResult{
		Ref:        s.desc.Ref(),
		Success:    true,
		ExecutedAt: start,
	}
	for _, tc := range s.desc.TestCases {
		tcStart := time.Now()
		handler, ok := s.handlers[tc.Action]
		if !ok {
			res.Success = false
			res.Message = fmt.Sprintf("test case %q references unknown action %q", tc.Name, tc.Action)
			res.TestResults = append(res.TestResults, ToolTestCaseResult{
				Name: tc.Name, Action: tc.Action, Passed: false, Error: res.Message, DurationNS: time.Since(tcStart),
			})
			break
		}
		out, err := handler(ctx, tc.Input, ExecContext{}, nil)
		outStr := string(out.Output)
		failed := err != nil || out.Outcome == OutcomeFailed
		tcRes := ToolTestCaseResult{
			Name: tc.Name, Action: tc.Action, Output: outStr, DurationNS: time.Since(tcStart),
		}
		if tc.ExpectError {
			tcRes.Passed = failed
			if !failed {
				tcRes.Error = "expected error but succeeded"
			}
		} else if failed {
			tcRes.Passed = false
			if err != nil {
				tcRes.Error = err.Error()
			} else if out.Error != nil {
				tcRes.Error = out.Error.Message
			}
		} else if tc.ExpectedSub != "" && !strings.Contains(outStr, tc.ExpectedSub) {
			tcRes.Passed = false
			tcRes.Error = fmt.Sprintf("output missing expected substring %q", tc.ExpectedSub)
		} else {
			tcRes.Passed = true
		}
		res.TestResults = append(res.TestResults, tcRes)
		if !tcRes.Passed {
			res.Success = false
			res.Message = fmt.Sprintf("test case %q failed: %s", tc.Name, tcRes.Error)
			break
		}
	}
	res.DurationNS = time.Since(start)
	if res.Success && res.Message == "" {
		res.Message = fmt.Sprintf("all %d self-test case(s) passed", len(res.TestResults))
	}
	return res
}
