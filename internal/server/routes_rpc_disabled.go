//go:build no_rpc

package server

import "net/http"

// RPCSupported reports whether the ToolRPC protocol stack is compiled in.
const RPCSupported = false

func (s *Server) mountRPCRoutes(_ *http.ServeMux) {}
