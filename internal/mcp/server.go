package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

// ProgressNotifier emits MCP notifications/progress frames when the client
// supplied _meta.progressToken on tools/call.
type ProgressNotifier struct {
	token json.RawMessage
	emit  func(method string, params any)
}

// Notify sends a progress update when a progressToken is active.
func (p *ProgressNotifier) Notify(progress, total float64, message string) {
	if p == nil || p.emit == nil || len(bytes.TrimSpace(p.token)) == 0 {
		return
	}
	params := map[string]any{
		"progressToken": p.token,
		"progress":      progress,
		"total":         total,
	}
	if message != "" {
		params["message"] = message
	}
	p.emit(MethodNotifyProgress, params)
}

// CallContext provides per-invocation session and progress hooks to a ToolHandler.
type CallContext struct {
	SessionID string
	Progress  *ProgressNotifier
}

// ToolHandler executes a registered MCP tool.
type ToolHandler func(ctx context.Context, callCtx CallContext, args json.RawMessage) CallToolResult

// SessionCloseHandler is invoked when a Streamable HTTP session is terminated via DELETE /mcp.
type SessionCloseHandler func(sessionID string)

type registeredTool struct {
	tool    Tool
	handler ToolHandler
}

// ServerInfoConfig configures identity and instructions advertised during initialize.
type ServerInfoConfig struct {
	Name         string
	Version      string
	Instructions string
}

// Server hosts an MCP JSON-RPC 2.0 server across Stdio NDJSON and Streamable HTTP.
type Server struct {
	info ServerInfoConfig

	mu             sync.RWMutex
	order          []string
	tools          map[string]registeredTool
	sessions       map[string]bool
	onSessionClose SessionCloseHandler
}

// NewServer constructs an MCP server with the given metadata.
func NewServer(info ServerInfoConfig) *Server {
	return &Server{
		info:     info,
		tools:    make(map[string]registeredTool),
		sessions: make(map[string]bool),
	}
}

// SetSessionCloseHandler registers a callback fired when a Streamable HTTP session is deleted.
func (s *Server) SetSessionCloseHandler(fn SessionCloseHandler) {
	s.mu.Lock()
	s.onSessionClose = fn
	s.mu.Unlock()
}

// RegisterTool adds or replaces a tool definition and handler while preserving registration order.
func (s *Server) RegisterTool(tool Tool, handler ToolHandler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(bytes.TrimSpace(tool.InputSchema)) == 0 {
		tool.InputSchema = json.RawMessage(`{"type":"object","properties":{}}`)
	}
	if _, exists := s.tools[tool.Name]; !exists {
		s.order = append(s.order, tool.Name)
	}
	s.tools[tool.Name] = registeredTool{tool: tool, handler: handler}
}

// Tools returns a snapshot of registered tools in deterministic registration order.
func (s *Server) Tools() []Tool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Tool, 0, len(s.order))
	for _, name := range s.order {
		if rt, ok := s.tools[name]; ok {
			out = append(out, rt.tool)
		}
	}
	return out
}

func (s *Server) lookupTool(name string) (registeredTool, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rt, ok := s.tools[name]
	return rt, ok
}

func newSessionID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "session-fallback"
	}
	return hex.EncodeToString(b[:])
}

func (s *Server) registerSession(id string) {
	s.mu.Lock()
	s.sessions[id] = true
	s.mu.Unlock()
}

func (s *Server) hasSession(id string) bool {
	s.mu.RLock()
	ok := s.sessions[id]
	s.mu.RUnlock()
	return ok
}

func (s *Server) deleteSession(id string) (existed bool, cb SessionCloseHandler) {
	s.mu.Lock()
	existed = s.sessions[id]
	delete(s.sessions, id)
	cb = s.onSessionClose
	s.mu.Unlock()
	return existed, cb
}

// ServeStdio serves MCP JSON-RPC 2.0 NDJSON over r/w until EOF or context cancellation.
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	sessionID := "stdio-" + newSessionID()
	s.registerSession(sessionID)
	defer func() {
		if _, cb := s.deleteSession(sessionID); cb != nil {
			cb(sessionID)
		}
	}()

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

	var (
		wg            sync.WaitGroup
		writeErrMu    sync.Mutex
		firstWriteErr error
	)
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

	lineCh := make(chan []byte)
	scanErrCh := make(chan error, 1)
	go func() {
		defer close(lineCh)
		for scanner.Scan() {
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 {
				continue
			}
			cp := make([]byte, len(line))
			copy(cp, line)
			select {
			case lineCh <- cp:
			case <-ctx.Done():
				scanErrCh <- nil
				return
			}
		}
		scanErrCh <- scanner.Err()
	}()

loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case line, ok := <-lineCh:
			if !ok {
				break loop
			}
			var req Request
			if err := json.Unmarshal(line, &req); err != nil {
				if wErr := writeFrame(Response{
					JSONRPC: JSONRPCVersion,
					ID:      json.RawMessage("null"),
					Error:   &RPCError{Code: ErrCodeParse, Message: "parse error: " + err.Error()},
				}); wErr != nil {
					recordWriteErr(wErr)
				}
				continue
			}
			if req.IsNotification() {
				continue
			}
			emit := func(method string, params any) {
				if wErr := writeFrame(Notification{JSONRPC: JSONRPCVersion, Method: method, Params: params}); wErr != nil {
					recordWriteErr(wErr)
				}
			}
			wg.Add(1)
			go func(r Request) {
				defer wg.Done()
				resp, _ := s.dispatch(ctx, r, sessionID, emit)
				if wErr := writeFrame(resp); wErr != nil {
					recordWriteErr(wErr)
				}
			}(req)
		}
	}

	wg.Wait()
	if ctx.Err() == nil {
		if err := <-scanErrCh; err != nil {
			return err
		}
	}
	return firstWriteErr
}

// HTTPHandler returns an http.Handler implementing the MCP Streamable HTTP transport
// (POST /mcp with JSON or SSE responses, DELETE /mcp for session cleanup).
func (s *Server) HTTPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			s.handleHTTPPost(w, r)
		case http.MethodDelete:
			s.handleHTTPDelete(w, r)
		default:
			w.Header().Set("Allow", "POST, DELETE")
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
}

func (s *Server) handleHTTPPost(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxFrameBytes+1))
	if err != nil || len(body) > maxFrameBytes {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var req Request
	if err := json.Unmarshal(body, &req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Response{
			JSONRPC: JSONRPCVersion,
			ID:      json.RawMessage("null"),
			Error:   &RPCError{Code: ErrCodeParse, Message: "parse error: " + err.Error()},
		})
		return
	}

	headerSessionID := strings.TrimSpace(r.Header.Get(SessionHeader))
	sessionID := headerSessionID
	if req.Method == MethodInitialize {
		sessionID = newSessionID()
		s.registerSession(sessionID)
		w.Header().Set(SessionHeader, sessionID)
	} else if sessionID != "" {
		if !s.hasSession(sessionID) {
			http.Error(w, "unknown or expired MCP session", http.StatusNotFound)
			return
		}
	} else {
		sessionID = "stateless-" + newSessionID()
	}

	if req.IsNotification() {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	wantsSSE := strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream")
	flusher, canFlush := w.(http.Flusher)

	if wantsSSE && req.Method == MethodToolsCall {
		var (
			sseMu      sync.Mutex
			sseStarted bool
		)
		emit := func(method string, params any) {
			sseMu.Lock()
			defer sseMu.Unlock()
			if !sseStarted {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Cache-Control", "no-cache")
				w.WriteHeader(http.StatusOK)
				sseStarted = true
			}
			frame, _ := json.Marshal(Notification{JSONRPC: JSONRPCVersion, Method: method, Params: params})
			_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", frame)
			if canFlush {
				flusher.Flush()
			}
		}
		resp, _ := s.dispatch(r.Context(), req, sessionID, emit)
		sseMu.Lock()
		defer sseMu.Unlock()
		if sseStarted {
			frame, _ := json.Marshal(resp)
			_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", frame)
			if canFlush {
				flusher.Flush()
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
		return
	}

	resp, _ := s.dispatch(r.Context(), req, sessionID, nil)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *Server) handleHTTPDelete(w http.ResponseWriter, r *http.Request) {
	sessionID := strings.TrimSpace(r.Header.Get(SessionHeader))
	if sessionID == "" {
		http.Error(w, "missing "+SessionHeader+" header", http.StatusBadRequest)
		return
	}
	existed, cb := s.deleteSession(sessionID)
	if !existed {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	if cb != nil {
		cb(sessionID)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) dispatch(ctx context.Context, req Request, sessionID string, emit func(method string, params any)) (resp Response, handled bool) {
	id := req.ID
	if len(bytes.TrimSpace(id)) == 0 {
		id = json.RawMessage("null")
	}
	defer func() {
		if r := recover(); r != nil {
			resp = Response{
				JSONRPC: JSONRPCVersion,
				ID:      id,
				Error:   &RPCError{Code: ErrCodeInternal, Message: fmt.Sprintf("internal panic: %v", r)},
			}
			handled = true
		}
	}()

	okResp := func(res any) (Response, bool) {
		return Response{JSONRPC: JSONRPCVersion, ID: id, Result: res}, true
	}
	errResp := func(code int, msg string) (Response, bool) {
		return Response{JSONRPC: JSONRPCVersion, ID: id, Error: &RPCError{Code: code, Message: msg}}, true
	}

	switch req.Method {
	case MethodInitialize:
		var p InitializeParams
		if len(bytes.TrimSpace(req.Params)) > 0 {
			if err := json.Unmarshal(req.Params, &p); err != nil {
				return errResp(ErrCodeInvalidParams, "invalid initialize params: "+err.Error())
			}
		}
		return okResp(InitializeResult{
			ProtocolVersion: NegotiateProtocolVersion(p.ProtocolVersion),
			Capabilities: ServerCapabilities{
				Tools: &ToolsCapability{},
			},
			ServerInfo: ServerInfo{
				Name:    s.info.Name,
				Version: s.info.Version,
			},
			Instructions: s.info.Instructions,
		})

	case MethodPing:
		return okResp(map[string]any{})

	case MethodToolsList:
		return okResp(ListToolsResult{Tools: s.Tools()})

	case MethodToolsCall:
		var p CallToolParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errResp(ErrCodeInvalidParams, "invalid tools/call params: "+err.Error())
		}
		if strings.TrimSpace(p.Name) == "" {
			return errResp(ErrCodeInvalidParams, "tool name is required")
		}
		rt, ok := s.lookupTool(p.Name)
		if !ok {
			return errResp(ErrCodeInvalidParams, fmt.Sprintf("unknown tool %q", p.Name))
		}
		var notifier *ProgressNotifier
		if p.Meta != nil && len(bytes.TrimSpace(p.Meta.ProgressToken)) > 0 && emit != nil {
			notifier = &ProgressNotifier{token: p.Meta.ProgressToken, emit: emit}
		}
		args := p.Arguments
		if len(bytes.TrimSpace(args)) == 0 {
			args = json.RawMessage(`{}`)
		}
		res := rt.handler(ctx, CallContext{SessionID: sessionID, Progress: notifier}, args)
		if res.Content == nil {
			res.Content = []ContentBlock{}
		}
		return okResp(res)

	default:
		return errResp(ErrCodeMethodNotFound, "method not found: "+req.Method)
	}
}
