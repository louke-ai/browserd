package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestProtocolRoutesAndHealthMatchBuildTags(t *testing.T) {
	srv := NewServer(0, nil, nil)
	defer srv.Close()
	h := srv.Handler()

	// /health reports compiled protocols accurately.
	hw := httptest.NewRecorder()
	h.ServeHTTP(hw, httptest.NewRequest(http.MethodGet, "/health", nil))
	if hw.Code != http.StatusOK {
		t.Fatalf("expected 200 on /health, got %d", hw.Code)
	}
	var health struct {
		Status    string   `json:"status"`
		Protocols []string `json:"protocols"`
	}
	if err := json.Unmarshal(hw.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode /health: %v", err)
	}
	if health.Status != "ok" || !reflect.DeepEqual(health.Protocols, EnabledProtocols()) {
		t.Fatalf("unexpected /health payload: %+v (want protocols %v)", health, EnabledProtocols())
	}

	// /rpc route availability matches RPCSupported.
	rpcReq := httptest.NewRequest(http.MethodPost, "/rpc", bytes.NewBufferString(`{"jsonrpc":"2.0","id":"1","method":"tool.describe"}`))
	rpcReq.Header.Set("Content-Type", "application/json")
	rpcW := httptest.NewRecorder()
	h.ServeHTTP(rpcW, rpcReq)
	if RPCSupported && rpcW.Code != http.StatusOK {
		t.Fatalf("expected /rpc 200 when RPCSupported=true, got %d: %s", rpcW.Code, rpcW.Body.String())
	}
	if !RPCSupported && rpcW.Code != http.StatusNotFound {
		t.Fatalf("expected /rpc 404 when RPCSupported=false, got %d", rpcW.Code)
	}

	// /mcp route availability matches MCPSupported.
	mcpReq := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	mcpReq.Header.Set("Content-Type", "application/json")
	mcpW := httptest.NewRecorder()
	h.ServeHTTP(mcpW, mcpReq)
	if MCPSupported && mcpW.Code != http.StatusOK {
		t.Fatalf("expected /mcp 200 when MCPSupported=true, got %d: %s", mcpW.Code, mcpW.Body.String())
	}
	if !MCPSupported && mcpW.Code != http.StatusNotFound {
		t.Fatalf("expected /mcp 404 when MCPSupported=false, got %d", mcpW.Code)
	}
}
