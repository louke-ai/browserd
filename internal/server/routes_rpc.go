//go:build !no_rpc

package server

import "net/http"

// RPCSupported reports whether the ToolRPC protocol stack is compiled in.
const RPCSupported = true

func (s *Server) mountRPCRoutes(mux *http.ServeMux) {
	rpcSrv := s.BuildRPCServer()
	mux.Handle("/rpc", rpcSrv.HTTPHandler())
}
