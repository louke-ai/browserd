# browserd 实现

| 包 | 职责 |
| --- | --- |
| [cdp](../internal/cdp/) | 原生 Chrome DevTools Protocol 会话，客户端没有全局启用 `Runtime.enable` |
| [domprune](../internal/domprune/) | AXTree 清理、格式化、引用与 token 估计 |
| [kinematics](../internal/kinematics/) | Fitts 模型、贝塞尔轨迹与击键节律 |
| [session](../internal/session/) | Chrome 启动、Profile 绑定、租约、标签页与 Reaper |
| [server](../internal/server/) | 协议无关动作目录、HTTP 路由、RPC 与 MCP 适配 |
| [mcp](../internal/mcp/) | 纯 Go 零依赖 MCP JSON-RPC 2.0 协议栈（Stdio / Streamable HTTP） |
| [toolrpc](../internal/toolrpc/) | ToolRPC JSON-RPC 2.0 协议栈（Stdio / HTTP+SSE） |
| [automation](../internal/automation/) | 业务无关的模板载入、校验、注册、执行和诊断 |

浏览器层只处理通用导航、定位、交互与诊断。平台专用流程应在上层通过参数、外部模板与 Flow 组合。页面要求人参与时，将状态和诊断交回调用方。

## Profile 四层

持久 Profile 目录是身份和会话数据存储。`ProfileRuntime` 按实际目录共享 Chrome 实例，状态为 `stopped`、`starting`、`running`、`draining`。`taskLease` 记录固定任务绑定、正在执行数、最后使用时间与人工协助状态，状态为 `starting`、`active`、`idle`、`human_assist`、`pending_close`、`closed`。每个任务的标签页生命周期在进程和 Profile 之内。

Reaper 根据普通空闲、人工协助及 Chrome 进程空闲阈值清理，并受 Profile 的空闲标签 LRU 上限约束。显式关闭会话和 Profile 时，由引用和在途调用状态决定何时释放。见 [profile_runtime.go](../internal/session/profile_runtime.go) 和 [lifecycle_config.go](../internal/session/lifecycle_config.go)。

## 声明式模板

`SchemaVersion = "1.0"`，校验同时接受兼容字符串 `"1"`。模板形态是 `<domain>_<action>.json`，共享域配置为 `_domains/<domain>.json`。`Template` 顶层包含 `id`、`domain`、`action`、`inherit_domain`、`defaults`、`inputs`、`outputs`、`locators`、`guards` 与 `steps`。`DomainProfile` 定义默认值、定位和守卫。`Step` 描述 `op` 与参数，注册表负责用算子校验及执行。条件用统一的 AST 表达，嵌套步骤使用同一运行上下文。

默认注册 **38 个**算子，分四类：

| 类别 | 算子 |
| --- | --- |
| 交互（13） | `navigate`、`reload`、`go_back`、`go_forward`、`click`、`hover`、`type`、`press_key`、`select`、`check`、`upload_file`、`scroll`、`drag_drop` |
| 数据（6） | `wait`、`assert`、`extract`、`extract_list`、`set_var`、`screenshot` |
| 控制（10） | `if`、`switch`、`while`、`for_each`、`try`、`call`、`break`、`continue`、`return`、`human_assist` |
| 上下文（9） | `tab.new`、`tab.switch`、`tab.close`、`tab.wait_new`、`frame.switch`、`dialog.set_policy`、`cookie.set`、`cookie.delete`、`storage.set` |

守卫钩子为 `before_run`、`after_navigate`、`before_action`、`after_action`、`on_error`、`after_run`。守卫可中断、转人工或运行恢复逻辑。失败结果记录步骤路径、匹配定位、耗时和错误。诊断可含当前 URL、页面标题、AX 摘要和按大小压缩或省略的截图。调整 Schema、钩子或算子后运行 `go test ./internal/automation` 和 CLI `validate`。

## 现状与已知边界

`submit` 已在 `internal/server/handler.go` 实现动作处理。协议转换将 `human_assist` 及模板显式的人工协助结果转成 `OutcomeHumanAssist`，`captcha_detected` 当前没有该映射。双协议（RPC + MCP）通过 Go Build Tags 支持全量或单协议构建（`-tags no_mcp`、`-tags no_rpc`）。
