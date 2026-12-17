//go:build !no_mcp

package main

import (
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"browserd/internal/server"
)

var serveMCPToolset = server.DefaultMCPToolset

func bindServeMCPFlags(serveCmd *cobra.Command) {
	serveCmd.Flags().StringVar(&serveMCPToolset, "mcp-toolset", server.DefaultMCPToolset, "MCP toolset exposed on /mcp: core | all | comma-separated groups")
}

func applyServeMCPConfig(srv *server.Server) error {
	return srv.SetMCPToolset(serveMCPToolset)
}

func registerMCPCommand(rootCmd *cobra.Command) {
	flags := newBrowserRuntimeFlags()
	var (
		toolset     string
		disableMore bool
	)

	mcpCmd := &cobra.Command{
		Use:   "mcp",
		Short: "Run MCP server over Stdio for Claude Desktop, Cursor, and Codex",
		RunE: func(cmd *cobra.Command, _ []string) (result error) {
			if _, err := server.ParseMCPToolset(toolset); err != nil {
				return err
			}
			cfg, err := flags.resolve(cmd, false)
			if err != nil {
				return err
			}
			// Reserve original stdout strictly for MCP JSON-RPC frames; redirect any stray
			// fmt.Printf/log output from browser/session internals to stderr.
			protocolOut := os.Stdout
			os.Stdout = os.Stderr
			prevLogOut := log.Writer()
			log.SetOutput(os.Stderr)
			defer func() {
				os.Stdout = protocolOut
				log.SetOutput(prevLogOut)
			}()

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			srv, _, cleanup, err := initBrowserServer(0, cfg.headless, cfg.runtimeRoot, cfg.playbooksDir, cfg.sandboxMode, cfg.stealthCfg, cfg.customArgs)
			if err != nil {
				return err
			}
			defer func() {
				result = joinCleanupErr(result, cleanup)
			}()

			mcpSrv, err := srv.BuildMCPServer(server.MCPOptions{
				Toolset:         toolset,
				DisableMoreTool: disableMore,
			})
			if err != nil {
				return err
			}
			return mcpSrv.ServeStdio(ctx, os.Stdin, protocolOut)
		},
	}

	flags.bind(mcpCmd, "Optional runtime root (defaults to $LOUKE_RUNTIME_ROOT, $BROWSERD_RUNTIME_ROOT, or user cache dir)")
	mcpCmd.Flags().StringVar(&toolset, "toolset", server.DefaultMCPToolset, "Exposed standalone MCP tools: core (default, 15 + browser_more) | all (37) | comma-separated groups")
	mcpCmd.Flags().BoolVar(&disableMore, "disable-more", false, "Do not register the browser_more lazy-load fallback router tool")
	rootCmd.AddCommand(mcpCmd)
}
