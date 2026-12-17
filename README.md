<div align="center">

# browserd

**Single-binary Go browser runtime for AI agents.**  
Raw CDP without global `Runtime.enable` · Token-saving MCP (`core` + `browser_more`) · Record → 0-Token Playbook Replay · Built-in Human Takeover

[English](README.md) · [简体中文](README.zh-CN.md)

[![CI](https://github.com/louke-ai/browserd/actions/workflows/ci.yml/badge.svg)](https://github.com/louke-ai/browserd/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](LICENSE)

</div>

---

## Why `browserd`?

Most browser automation stacks for AI agents wrap Playwright (heavy Node/Python runtime, noisy CDP signatures, huge tool schemas) or require wiring external VNC/noVNC containers for logins and CAPTCHAs.

`browserd` compiles into **one static Go binary** (`CGO_ENABLED=0`) that talks directly to Chrome/Chromium over raw CDP and ships both **MCP** (Stdio & Streamable HTTP) and **ToolRPC** (JSON-RPC 2.0 over Stdio & HTTP/UDS+SSE) out of the box.

| Capability | `browserd` | `playwright-mcp` | `browser-use` |
| --- | :---: | :---: | :---: |
| Runtime & Packaging | **Single static Go binary** (~8–9 MB stripped) | Node.js + Playwright | Python + Playwright |
| CDP Stealth | Raw CDP, **no global `Runtime.enable`**, `stealth` (`off`/`light`/`full`) | Playwright defaults | Playwright defaults |
| Human Kinematics | Fitts's law + Bezier mouse + typing cadence | Instant/synthetic events | Synthetic events |
| Context & Token Efficiency | AXTree pruning + SoM + **`core` (15) + `browser_more` (48.9% smaller schema)** | Full tool schema upfront | Python/LLM agent loop |
| Record → 0-Token Replay | **Built-in recorder + Playbook v1.0** (38 ops, AST conditions, 6 guard hooks) | — | — |
| Human-in-the-Loop (HITL) | **Built-in Screencast SSE + takeover web UI** (`/live/{token}/ui`) + `human_assist` | External tooling | External / manual |
| Lifecycle Governance | 4-layer pool (Profile / Process / Task Lease / Tab LRU Reaper) | Session-scoped | Script-scoped |
| Protocols | **MCP** (Stdio & Streamable HTTP) + **ToolRPC** (opt-out via build tags) | MCP | Python API |

> Comparison reflects default architectural design and features implemented in this repository.

---

## 30-Second Quick Start

### 1. Install or Build

Download a prebuilt archive from [Releases](https://github.com/louke-ai/browserd/releases) (`darwin`/`linux`/`windows`, `amd64`/`arm64`, full / `mcp` / `rpc` variants), or build from source (Go 1.26+):

```bash
git clone https://github.com/louke-ai/browserd.git
cd browserd

make build-all   # bin/browserd     (RPC + MCP, default)
make build-mcp   # bin/browserd-mcp (-tags no_rpc, MCP only)
make build-rpc   # bin/browserd-rpc (-tags no_mcp, RPC only)

# Offline self-test (no Chrome needed)
./bin/browserd test
```

> Make sure Chrome or Chromium is installed (override path with `LOUKE_BROWSER_BIN` or `CHROME_BIN`).

### 2. Connect to Claude Desktop, Cursor, or Codex (MCP Stdio)

```json
{
  "mcpServers": {
    "browserd": {
      "command": "/path/to/browserd",
      "args": ["mcp", "--headless"]
    }
  }
}
```

By default, `browserd mcp` runs with `--toolset=core`:
- Exposes **15 typed core tools** (`browser_navigate`, `browser_batch`, `browser_ax_tree`, `browser_capture_marks`, `browser_screenshot`, `browser_click`, `browser_type`, `browser_paste`, `browser_press_key`, `browser_scroll`, `browser_upload_file`, `browser_wait_for_selector`, `browser_extract`, `browser_replay`, `browser_submit`).
- Adds **1 lazy-load router tool** `browser_more` covering the remaining 22 deferred actions (`tab`, `cookie`, `storage`, `record`, `playbook`, `live_session`, `status`, `stealth_probe`, `close`, etc.) — call with `describe: true` to fetch an action's full JSON Schema on demand.
- Cuts `tools/list` payload size from **25,804 → 13,191 chars (48.9% smaller)** compared to `--toolset=all`.
- Splits `screenshot_base64` out into native MCP `image` content blocks so base64 never bloats text tokens.

Need custom exposure?
```bash
./bin/browserd mcp --toolset=core,tabs_frames,recording_playbook
./bin/browserd mcp --toolset=all
```

### 3. Daemon Mode (Streamable HTTP `/mcp` + ToolRPC `/rpc` + Live UI `/live/*`)

```bash
./bin/browserd serve \
  --port 19223 \
  --runtime-root ./runtime \
  --playbooks-dir ./examples/playbooks \
  --stealth light
```

- `GET  /health` — status and compiled `protocols` (e.g. `["rpc","mcp"]`)
- `POST/DELETE /mcp` — MCP Streamable HTTP (`2025-03-26` / `2024-11-05`)
- `POST /rpc` — ToolRPC v1 JSON-RPC 2.0 (JSON or SSE progress streaming)
- `GET  /live/{token}/ui` — zero-dependency browser takeover & recording viewer

### 4. ToolRPC Stdio Mode

```bash
./bin/browserd rpc --oneshot <<< '{"jsonrpc":"2.0","id":"1","method":"tool.describe"}'
```

---

## Core Architecture

### Record → Compile → 0-Token Replay Playbooks

Instead of paying LLM tokens for the same workflow every time, record once (`record` `op=start` → interact via Agent or live takeover UI → `record` `op=stop`), compile into a declarative Playbook v1.0 JSON template, and replay deterministically with `replay`.

Validate the bundled demo playbook:

```bash
./bin/browserd validate --playbooks-dir examples/playbooks
```

See:
- Domain profile (shared defaults, fallback locators, `human_assist` guard): [examples/playbooks/_domains/example.com.json](examples/playbooks/_domains/example.com.json)
- Playbook template (`navigate` → `wait` → `extract` → conditional `click`): [examples/playbooks/example.com_inspect.json](examples/playbooks/example.com_inspect.json)

The playbook engine registers **38 operators** across 4 categories (13 interaction, 6 data, 10 control, 9 context) and **6 guard hooks** (`before_run`, `after_navigate`, `before_action`, `after_action`, `on_error`, `after_run`).

### Protocol Build Matrix

| Command | Build Tag | Binary | Enabled Protocols |
| --- | --- | --- | --- |
| `make build-all` | *(none)* | `bin/browserd` | `rpc`, `mcp` |
| `make build-mcp` | `-tags no_rpc` | `bin/browserd-mcp` | `mcp` (drops `internal/toolrpc`) |
| `make build-rpc` | `-tags no_mcp` | `bin/browserd-rpc` | `rpc` (drops `internal/mcp`) |

Passing both `-tags "no_rpc no_mcp"` intentionally fails at compile time to prevent building an empty binary.

---

## Project Layout

- `cmd/browserd/` — CLI entrypoints (`serve`, `mcp`, `rpc`, `describe`, `test`, `validate`, `version`)
- `internal/cdp/` — Raw CDP client without global `Runtime.enable`
- `internal/stealth/` — Anti-detection launch flags, CDP patches, and fingerprint probe
- `internal/kinematics/` — Fitts's law & Bezier mouse movement and typing rhythm
- `internal/domprune/` — AXTree pruning, ref mapping, diffing, and Set-of-Mark drawing
- `internal/session/` — 4-layer lifecycle (Profile, Chrome process, Task lease, Tab LRU reaper)
- `internal/automation/` — Declarative playbook engine (38 operators, AST conditions, 6 guard hooks)
- `internal/recorder/` — Event capture and Playbook v1.0 compiler
- `internal/live/` — Screencast SSE streaming & remote human takeover UI
- `internal/server/` — Protocol-agnostic action catalog, HTTP router, ToolRPC & MCP adapters
- `internal/mcp/` — Zero-dependency MCP JSON-RPC 2.0 server (Stdio & Streamable HTTP)
- `internal/toolrpc/` — Zero-dependency ToolRPC JSON-RPC 2.0 server (Stdio & HTTP/SSE)
- `internal/runtimepaths/` — Cross-platform runtime directory tree
- `examples/playbooks/` — Validated Playbook v1.0 demo
- `docs/` — [Usage](docs/usage.md) and [Architecture](docs/architecture.md)

## Development & Verification

```bash
go test ./...       # Full suite (real Chrome e2e skips if Chrome is unavailable)
make test-matrix    # Verify default, no_mcp, and no_rpc build tag modes
```

See `.github/workflows/ci.yml` and `.github/workflows/release.yml` for cross-platform CI and release automation.

## License

Licensed under the [Apache License, Version 2.0](LICENSE).
