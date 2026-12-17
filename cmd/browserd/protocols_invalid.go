//go:build no_rpc && no_mcp

package main

// Compile-time guard: building browserd with both no_rpc and no_mcp produces an empty binary.
var _ = cannot_build_with_both_no_rpc_and_no_mcp
