# lok-browser 使用指南

浏览器工具运行 Chrome，通过回环 TCP HTTP 或 Unix socket 提供动作服务。先安装 Chrome，选择可写运行目录，构建后启动：

```powershell
.\bin\lok-browser.exe test
.\bin\lok-browser.exe serve --port 19223 --runtime-root <运行时根目录>
```

| `serve` 参数 | 含义 |
| --- | --- |
| `--port` / `-p` | TCP 端口，默认 19223，绑定失败返回错误 |
| `--unix-socket` | 改用绝对路径且后缀为 `.sock` 的 Unix socket |
| `--headless` | 无界面运行，默认有界面 |
| `--runtime-root` | 运行时根目录，保存状态、日志、缓存、临时文件和产物 |
| `--playbooks-dir` | 回放配置目录，默认 `./playbooks/browser` |
| `--sandbox`、`--no-sandbox` | 显式调整 Chrome 沙箱启动配置 |
| `--args` | 传递 Chrome 启动参数，可重复 |

`LOUKE_BROWSER_BIN`、`CHROME_BIN` 可指定 Chrome 路径。`LOUKE_BROWSER_IDLE_TTL` 默认 15m，`LOUKE_BROWSER_ASSIST_TTL` 60m，`LOUKE_BROWSER_PROCESS_IDLE_TTL` 30m，`LOUKE_BROWSER_MAX_TABS` 8，`LOUKE_BROWSER_REAP_INTERVAL` 30s。`LOUKE_BROWSER_CAPACITY` 默认 1，限制为 1–4。

## 传输和生命周期

优先使用 `POST /rpc` 上的 Protocol v1。`/health` 检查服务，`/status` 查看 Profile 和任务租约，另保留 `/describe`、`/preview`、`/execute`、`/verify`、`/cancel` 和 `POST /test`。Unix socket 承载同一组 HTTP 路由，客户端须使用支持 socket 的传输。

持久 Profile 数据目录、绑定该目录的 Chrome 进程、按 task ID 记录的租约、浏览器标签页各自有生命周期。为同一任务持续传 `context.task_id` 和 `input.profile`。`close(target="session")` 释放任务租约及其标签，`close(target="profile")` 管理指定 Profile 的进程。Profile 数据目录供后续会话复用。

## v2.0.0 动作分组（共 37 个：15 核心常驻 + 22 延迟加载）

为保护大模型上下文质量，`lok-browser@2.0.0` 将低频 CRUD 动作按资源合并（`tab`、`cookie`、`storage`、`record`、`playbook`、`live_session`、`close`），并按 `Group` 与 `DeferLoad` 划分：

| 分组（`group`） | 默认加载 | Action 列表 |
| --- | :---: | --- |
| `core`（15） | 常驻（Eager） | `navigate`、`batch`、`ax_tree`、`capture_marks`、`screenshot`、`click`、`type`、`paste`、`press_key`、`scroll`、`upload_file`、`wait_for_selector`、`extract`、`replay`、`submit` |
| `navigation_aux`（11） | 延迟（Deferred） | `reload`、`go_back`、`go_forward`、`hover`、`select_option`、`check`、`drag_drop`、`assert`、`extract_list`、`detect_captcha`、`page_upload_fetch` |
| `tabs_frames`（2） | 延迟（Deferred） | `tab`（`op: list\|new\|switch\|close`）、`frame_switch` |
| `browser_state`（3） | 延迟（Deferred） | `cookie`（`op: get\|set\|delete`）、`storage`（`op: get\|set\|remove`）、`dialog_policy` |
| `recording_playbook`（2） | 延迟（Deferred） | `record`（`op: start\|status\|stop`）、`playbook`（`op: get\|patch\|validate`） |
| `session_admin`（4） | 延迟（Deferred） | `status`、`stealth_probe`、`live_session`（`op: open\|close`）、`close`（`target: session\|profile`） |

延迟分组动作在员工微循环中默认仅以 L1 摘要形式呈现，由模型按需通过 `system.tool_catalog.activate` 激活；Flow 确定性 `tool` 节点可直接调用全部 37 个动作。

`click` 和 `type` 的正向等待最多 15000ms。给依赖 AX 引用的调用使用当前页面快照。

## MCP 与 ToolRPC Stdio

- **MCP（默认省 Token `core` 模式：15 核心工具 + `browser_more`）**：`./bin/browserd mcp [--toolset core|all|<groups>] [--headless]`
- **ToolRPC**：`./bin/browserd rpc [--oneshot]`

## 声明式回放

把 `<domain>_<action>.json` 模板放在配置的回放配置目录。可用 `_domains/<domain>.json` 存共享定位、默认值和守卫。两者的规范版本均为 `schema_version: "1.0"`。执行 `browserd validate --playbooks-dir <目录>` 预校验（可先试 `examples/playbooks`），调用 `replay` 时传入域名、剧本标识与参数。守卫发现待人工检查状态时，看运行结果和诊断，再决定是否继续。设计细节见[架构实现](architecture.md)。
