// Package mcp provides a zero-dependency Go implementation of the Model Context Protocol
// (JSON-RPC 2.0) supporting both Stdio NDJSON and Streamable HTTP transports.
package mcp

import (
	"bytes"
	"encoding/json"
)

const (
	JSONRPCVersion         = "2.0"
	ProtocolVersion        = "2025-03-26"
	LegacyProtocolVersion  = "2024-11-05"
	SessionHeader          = "Mcp-Session-Id"
	maxFrameBytes          = 4 * 1024 * 1024

	ErrCodeParse          = -32700
	ErrCodeInvalidRequest = -32600
	ErrCodeMethodNotFound = -32601
	ErrCodeInvalidParams  = -32602
	ErrCodeInternal       = -32603

	MethodInitialize          = "initialize"
	MethodInitialized         = "notifications/initialized"
	MethodCancelled           = "notifications/cancelled"
	MethodPing                = "ping"
	MethodToolsList           = "tools/list"
	MethodToolsCall           = "tools/call"
	MethodNotifyProgress      = "notifications/progress"
)

// Request represents a JSON-RPC 2.0 request or notification.
// ID uses json.RawMessage so both string and numeric client IDs round-trip faithfully.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// IsNotification reports whether the JSON-RPC message omits an id field.
func (r Request) IsNotification() bool {
	return len(bytes.TrimSpace(r.ID)) == 0
}

// Response represents a JSON-RPC 2.0 response frame.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// Notification represents a server-to-client JSON-RPC 2.0 notification.
type Notification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// RPCError represents a JSON-RPC 2.0 error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// ServerInfo identifies this MCP server during initialize.
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ToolsCapability advertises tool listing/calling support.
type ToolsCapability struct {
	ListChanged bool `json:"listChanged,omitempty"`
}

// ServerCapabilities declares MCP capabilities supported by the server.
type ServerCapabilities struct {
	Tools *ToolsCapability `json:"tools,omitempty"`
}

// InitializeParams carries client initialization metadata.
type InitializeParams struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Capabilities    map[string]any `json:"capabilities,omitempty"`
	ClientInfo      *ServerInfo    `json:"clientInfo,omitempty"`
}

// InitializeResult is returned in response to initialize.
type InitializeResult struct {
	ProtocolVersion string             `json:"protocolVersion"`
	Capabilities    ServerCapabilities `json:"capabilities"`
	ServerInfo      ServerInfo         `json:"serverInfo"`
	Instructions    string             `json:"instructions,omitempty"`
}

// ToolAnnotations conveys safety/behavioral hints to MCP clients.
type ToolAnnotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    *bool  `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool  `json:"destructiveHint,omitempty"`
	IdempotentHint  *bool  `json:"idempotentHint,omitempty"`
	OpenWorldHint   *bool  `json:"openWorldHint,omitempty"`
}

// BoolPtr returns a pointer to b for convenient ToolAnnotations initialization.
func BoolPtr(b bool) *bool { return &b }

// Tool describes a single MCP tool exposed via tools/list.
type Tool struct {
	Name        string           `json:"name"`
	Description string           `json:"description,omitempty"`
	InputSchema json.RawMessage  `json:"inputSchema"`
	Annotations *ToolAnnotations `json:"annotations,omitempty"`
}

// ListToolsResult is returned in response to tools/list.
type ListToolsResult struct {
	Tools []Tool `json:"tools"`
}

// CallToolMeta holds optional request metadata such as progressToken.
type CallToolMeta struct {
	ProgressToken json.RawMessage `json:"progressToken,omitempty"`
}

// CallToolParams holds parameters for tools/call.
type CallToolParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	Meta      *CallToolMeta   `json:"_meta,omitempty"`
}

// ContentBlock represents an MCP text or image content item.
type ContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

// TextContent constructs a text ContentBlock.
func TextContent(text string) ContentBlock {
	return ContentBlock{Type: "text", Text: text}
}

// ImageContent constructs a base64-encoded image ContentBlock.
func ImageContent(base64Data, mimeType string) ContentBlock {
	if mimeType == "" {
		mimeType = "image/png"
	}
	return ContentBlock{Type: "image", Data: base64Data, MimeType: mimeType}
}

// CallToolResult is returned in response to tools/call.
type CallToolResult struct {
	Content []ContentBlock `json:"content"`
	IsError bool           `json:"isError,omitempty"`
}

// NegotiateProtocolVersion returns the highest mutually supported MCP protocol version.
func NegotiateProtocolVersion(requested string) string {
	switch requested {
	case LegacyProtocolVersion:
		return LegacyProtocolVersion
	case ProtocolVersion:
		return ProtocolVersion
	default:
		return ProtocolVersion
	}
}
