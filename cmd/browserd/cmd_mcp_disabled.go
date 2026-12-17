//go:build no_mcp

package main

import (
	"github.com/spf13/cobra"

	"browserd/internal/server"
)

func bindServeMCPFlags(_ *cobra.Command) {}

func applyServeMCPConfig(_ *server.Server) error { return nil }

func registerMCPCommand(_ *cobra.Command) {}
