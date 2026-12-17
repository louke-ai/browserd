//go:build !no_mcp

package server

import "net/http"

// MCPSupported reports whether the MCP protocol stack is compiled in.
const MCPSupported = true

// SetMCPToolset validates and configures the toolset exposed on /mcp.
func (s *Server) SetMCPToolset(toolset string) error {
	if _, err := ParseMCPToolset(toolset); err != nil {
		return err
	}
	s.mcpToolset = toolset
	return nil
}

func (s *Server) mountMCPRoutes(mux *http.ServeMux) {
	mcpSrv, err := s.BuildMCPServer(MCPOptions{Toolset: s.mcpToolset})
	if err != nil {
		mcpSrv, _ = s.BuildMCPServer(MCPOptions{Toolset: DefaultMCPToolset})
	}
	if mcpSrv != nil {
		mux.Handle("/mcp", mcpSrv.HTTPHandler())
	}
}
