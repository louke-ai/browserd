//go:build !no_rpc

package main

import (
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
)

func registerRPCCommand(rootCmd *cobra.Command) {
	flags := newBrowserRuntimeFlags()
	var oneshot bool

	rpcCmd := &cobra.Command{
		Use:   "rpc",
		Short: "Run ToolRPC JSON-RPC 2.0 server over Stdio NDJSON",
		RunE: func(cmd *cobra.Command, _ []string) (result error) {
			cfg, err := flags.resolve(cmd, false)
			if err != nil {
				return err
			}
			// Reserve original stdout strictly for JSON-RPC frames; redirect any stray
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

			return srv.BuildRPCServer().ServeStdio(ctx, os.Stdin, protocolOut, oneshot)
		},
	}

	flags.bind(rpcCmd, "Optional runtime root (defaults to $LOUKE_RUNTIME_ROOT, $BROWSERD_RUNTIME_ROOT, or user cache dir)")
	rpcCmd.Flags().BoolVar(&oneshot, "oneshot", false, "Handle a single JSON-RPC request and exit")
	rootCmd.AddCommand(rpcCmd)
}
