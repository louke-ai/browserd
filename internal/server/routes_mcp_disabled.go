//go:build no_mcp

package server

import "net/http"

// MCPSupported reports whether the MCP protocol stack is compiled in.
const MCPSupported = false

func (s *Server) mountMCPRoutes(_ *http.ServeMux) {}
