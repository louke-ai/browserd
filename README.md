# browserd

Single-binary Go browser daemon for AI agents — built on raw Chrome DevTools Protocol (CDP) without global `Runtime.enable`, featuring human-like kinematics, AXTree pruning, declarative record-and-replay playbooks, and live human-in-the-loop takeover.

## Quick Start

```bash
# Build binary (RPC + MCP, default)
make build

# Or build single-protocol binaries
make build-rpc   # -tags no_mcp -> bin/browserd-rpc
make build-mcp   # -tags no_rpc -> bin/browserd-mcp

# Run offline self-test
./bin/browserd test

# Start MCP stdio server (default: 15 core tools + browser_more)
./bin/browserd mcp

# Start ToolRPC stdio server
./bin/browserd rpc

# Start HTTP/UDS daemon (/rpc + /mcp + /live/*)
./bin/browserd serve --port 19223 --runtime-root ./runtime
```

## Project Layout

- `cmd/browserd/`: CLI entrypoint (`serve`, `mcp`, `rpc`, `describe`, `test`, `validate`, `version`)
- `internal/cdp/`: Raw CDP client without global `Runtime.enable`
- `internal/stealth/`: Anti-detection launch flags, CDP patches, and probe
- `internal/kinematics/`: Fitts's law & Bezier mouse movement and typing rhythm
- `internal/domprune/`: AXTree pruning, ref mapping, and token budgeting
- `internal/session/`: 4-layer lifecycle (Profile, Chrome process, Task lease, Tab LRU reaper)
- `internal/automation/`: Declarative playbook engine (38 operators & guard hooks)
- `internal/recorder/`: Interaction recorder and playbook compiler
- `internal/live/`: Real-time screencast & remote human takeover viewer
- `internal/server/`: Protocol-agnostic action catalog, HTTP router, ToolRPC & MCP adapters
- `internal/mcp/`: Zero-dependency MCP JSON-RPC 2.0 server (Stdio & Streamable HTTP)
- `internal/toolrpc/` & `internal/runtimepaths/`: Standalone internalized RPC and runtime path utilities
- `docs/`: [Usage](docs/usage.md) and [Architecture](docs/architecture.md)

## Development

```bash
go test ./...
```
