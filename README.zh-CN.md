<div align="center">

# browserd

**面向 AI Agent 的单二进制 Go 浏览器运行时。**  
纯 Go 原生 CDP（默认不全局启用 `Runtime.enable`）· 省 Token 的 MCP（`core` + `browser_more`）· 录制 → 0-Token 剧本回放 · 内置实时画面人工接管

[English](README.md) · [简体中文](README.zh-CN.md)

[![CI](https://github.com/louke-ai/browserd/actions/workflows/ci.yml/badge.svg)](https://github.com/louke-ai/browserd/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](LICENSE)

</div>

---

## 为什么选择 `browserd`？

现有 AI 浏览器工具大多基于 Playwright 封装（依赖重型 Node.js/Python 环境、默认协议特征较明显、工具 Schema 一股脑塞满上下文），遇到登录或验证码还需要外挂 VNC/noVNC 容器。

`browserd` 编译为**单个静态 Go 二进制文件**（`CGO_ENABLED=0`），通过手写纯 Go `internal/cdp` 直连 Chrome/Chromium，同时原生支持 **MCP**（Stdio 与 Streamable HTTP）和 **ToolRPC**（JSON-RPC 2.0 Stdio 与 HTTP/UDS+SSE），并支持通过 Go Build Tags 按需裁剪打包。

| 能力维度 | `browserd` | `playwright-mcp` | `browser-use` |
| --- | :---: | :---: | :---: |
| 运行时与分发 | **单一静态 Go 二进制**（裁符号后约 8–9 MB） | Node.js + Playwright | Python + Playwright |
| CDP 低特征控制 | 原生 CDP，**默认不全局启用 `Runtime.enable`**，`stealth`（`off`/`light`/`full`） | Playwright 默认行为 | Playwright 默认行为 |
| 物理动力学拟真 | Fitts 定律 + 贝塞尔轨迹 + 拟人击键节律 | 合成/瞬时事件 | 合成事件 |
| 感知与省 Token | AXTree 裁剪 + SoM + **`core`（15）+ `browser_more`（Schema 缩小 48.9%）** | 启动即全量注入 Schema | Python/LLM 循环 |
| 录制 → 0-Token 回放 | **内置录制器 + Playbook v1.0**（38 算子、AST 条件、6 类守卫钩子） | — | — |
| 人机协作（HITL） | **内置 Screencast SSE + 远程接管页面**（`/live/{token}/ui`）+ `human_assist` | 需外置工具 | 需外置/手动 |
| 生命周期治理 | 四层资源池（Profile / 进程 / Task Lease / Tab LRU Reaper） | 会话级 | 脚本级 |
| 协议支持 | **MCP**（Stdio & Streamable HTTP）+ **ToolRPC**（可单独裁剪打包） | MCP | Python API |

> 对比表基于本仓库已实现能力与同类项目默认架构特征。

---

## 30 秒快速上手

### 1. 下载或源码构建

可直接前往 [Releases](https://github.com/louke-ai/browserd/releases) 下载对应平台单文件（`darwin`/`linux`/`windows`，`amd64`/`arm64`，含 `full` / `mcp` / `rpc` 三种变体），或使用 Go 1.26+ 源码构建：

```bash
git clone https://github.com/louke-ai/browserd.git
cd browserd

make build-all   # bin/browserd     （默认：RPC + MCP）
make build-mcp   # bin/browserd-mcp （-tags no_rpc，仅 MCP）
make build-rpc   # bin/browserd-rpc （-tags no_mcp，仅 RPC）

# 离线自检（无需启动 Chrome）
./bin/browserd test
```

> 运行真实浏览器前请确保本机已安装 Chrome 或 Chromium（可通过 `LOUKE_BROWSER_BIN` 或 `CHROME_BIN` 指定路径）。

### 2. 一行接入 Claude Desktop / Cursor / Codex（MCP Stdio）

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

默认启用 `--toolset=core`，专为大模型上下文控制设计：
- 直接暴露 **15 个强类型高频核心工具**（`browser_navigate`、`browser_batch`、`browser_ax_tree`、`browser_capture_marks`、`browser_screenshot`、`browser_click`、`browser_type`、`browser_paste`、`browser_press_key`、`browser_scroll`、`browser_upload_file`、`browser_wait_for_selector`、`browser_extract`、`browser_replay`、`browser_submit`）。
- 额外提供 **1 个懒加载路由工具 `browser_more`**，覆盖其余 22 个低频动作（`tab`、`cookie`、`storage`、`record`、`playbook`、`live_session`、`status`、`stealth_probe`、`close` 等）；传入 `describe: true` 可按需拉取目标动作完整 Schema。
- 实测 `tools/list` 体积相比 `--toolset=all`（37 个全量工具）从 **25,804 → 13,191 chars（缩减 48.9%）**。
- 自动将 `screenshot_base64` 拆为 MCP 原生 `image` 内容块，避免 Base64 字符串污染文本上下文。

按需组合分组：
```bash
./bin/browserd mcp --toolset=core,tabs_frames,recording_playbook
./bin/browserd mcp --toolset=all
```

### 3. 守护进程模式（Streamable HTTP `/mcp` + ToolRPC `/rpc` + 实时接管 `/live/*`）

```bash
./bin/browserd serve \
  --port 19223 \
  --runtime-root ./runtime \
  --playbooks-dir ./examples/playbooks \
  --stealth light
```

- `GET  /health` — 健康检查与当前二进制启用的 `protocols`（如 `["rpc","mcp"]`）
- `POST/DELETE /mcp` — MCP Streamable HTTP（兼容 `2025-03-26` / `2024-11-05`）
- `POST /rpc` — ToolRPC v1 JSON-RPC 2.0（支持 JSON 与 SSE 进度流）
- `GET  /live/{token}/ui` — 内置实时画面推流与远程人工接管界面

### 4. ToolRPC Stdio 模式

```bash
./bin/browserd rpc --oneshot <<< '{"jsonrpc":"2.0","id":"1","method":"tool.describe"}'
```

---

## 核心亮点

### 录制 → 编译 → 0-Token 确定性回放（Playbook v1.0）

把高频浏览器流程录制一次（`record` `op=start` → Agent 或人工接管操作 → `record` `op=stop`），自动编译为声明式 Playbook v1.0 JSON 剧本，后续只需调用 `replay` 即可 **0-Token 稳定执行**。

静态校验仓库自带示例剧本：

```bash
./bin/browserd validate --playbooks-dir examples/playbooks
```

示例文件：
- 域名配置（共享默认策略、多级兜底定位、`human_assist` 守卫）：[examples/playbooks/_domains/example.com.json](examples/playbooks/_domains/example.com.json)
- 剧本模板（`navigate` → `wait` → `extract` → 条件 `click`）：[examples/playbooks/example.com_inspect.json](examples/playbooks/example.com_inspect.json)

引擎默认注册 **38 个算子**（交互 13 / 数据 6 / 控制 10 / 上下文 9）与 **6 类守卫钩子**（`before_run`、`after_navigate`、`before_action`、`after_action`、`on_error`、`after_run`）。

### 双协议 Build Tags 按需打包

| 命令 | Build Tag | 产物 | 包含协议 |
| --- | --- | --- | --- |
| `make build-all` | *(无)* | `bin/browserd` | `rpc`, `mcp` |
| `make build-mcp` | `-tags no_rpc` | `bin/browserd-mcp` | `mcp`（剔除 `internal/toolrpc`） |
| `make build-rpc` | `-tags no_mcp` | `bin/browserd-rpc` | `rpc`（剔除 `internal/mcp`） |

同时传入 `-tags "no_rpc no_mcp"` 会在编译期直接报错，避免误打无协议空包。

---

## 目录结构

- `cmd/browserd/` — CLI 入口（`serve`、`mcp`、`rpc`、`describe`、`test`、`validate`、`version`）
- `internal/cdp/` — 纯 Go 原生 CDP 客户端（默认不全局启用 `Runtime.enable`）
- `internal/stealth/` — 反检测启动参数、CDP 补丁与指纹探针
- `internal/kinematics/` — Fitts 定律、贝塞尔轨迹与拟人击键节律
- `internal/domprune/` — AXTree 裁剪、ref 映射、差异摘要与 Set-of-Mark 绘制
- `internal/session/` — 四层生命周期（Profile / Chrome 进程 / Task 租约 / Tab LRU Reaper）
- `internal/automation/` — 声明式剧本引擎（38 算子、AST 条件、6 类守卫钩子）
- `internal/recorder/` — 动作录制与 Playbook v1.0 编译器
- `internal/live/` — Screencast SSE 推流与远程人工接管界面
- `internal/server/` — 协议无关动作目录、HTTP 路由、ToolRPC 与 MCP 适配层
- `internal/mcp/` — 零依赖 MCP JSON-RPC 2.0 协议栈（Stdio & Streamable HTTP）
- `internal/toolrpc/` — 零依赖 ToolRPC JSON-RPC 2.0 协议栈（Stdio & HTTP/SSE）
- `internal/runtimepaths/` — 跨平台运行时目录管理
- `examples/playbooks/` — 已通过静态校验的 Playbook v1.0 示例
- `docs/` — [使用指南](docs/usage.md) 与 [架构实现](docs/architecture.md)

## 开发与验证

```bash
go test ./...       # 全量测试（未安装 Chrome 时自动跳过真机 e2e）
make test-matrix    # 验证默认 / no_mcp / no_rpc 三种构建矩阵
```

跨平台 CI 与 Tag 自动发布流程见 `.github/workflows/ci.yml` 与 `.github/workflows/release.yml`。

## 许可证

本项目基于 [Apache License 2.0](LICENSE) 开源。
