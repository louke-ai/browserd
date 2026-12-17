package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"browserd/internal/automation"
)

// ActionDef describes a browser action in a protocol-agnostic format shared by
// ToolRPC and MCP adapters.
type ActionDef struct {
	Name          string
	Title         string
	Description   string
	Risk          string // L0 | L1 | L2 | L3
	Group         string
	DeferLoad     bool
	DynamicSchema bool
	InputSchema   json.RawMessage
	OutputSchema  json.RawMessage
}

// ActionExecContext carries optional invocation metadata independent of transport protocol.
type ActionExecContext struct {
	TaskID         string
	StepID         string
	IdempotencyKey string
}

// ProgressFunc receives intermediate progress updates during action execution.
type ProgressFunc func(pct int, message string)

// ActionOutcome classifies the high-level result of executing an action.
type ActionOutcome string

const (
	ActionOutcomeCompleted   ActionOutcome = "completed"
	ActionOutcomeHumanAssist ActionOutcome = "human_assist"
	ActionOutcomeFailed      ActionOutcome = "failed"
)

// HumanAssistDetails captures structured guidance when human takeover is required.
type HumanAssistDetails struct {
	Reason      string
	GuardCode   string
	Message     string
	Diagnostics any
	LiveSession map[string]any
}

// ActionResult is the protocol-agnostic result returned by Server.ExecuteAction.
type ActionResult struct {
	Outcome      ActionOutcome
	RawOutput    json.RawMessage
	OutputMap    map[string]any
	ErrorCode    string
	ErrorMessage string
	HumanAssist  *HumanAssistDetails
}

const commonOutputSchemaJSON = `{"type":"object","properties":{"status":{"type":"string","title":"执行状态","description":"动作执行返回状态码"},"action":{"type":"string","title":"已执行动作","description":"已执行完成的浏览器动作"},"url":{"type":"string","title":"当前网页网址","description":"当前页面 URL"},"snapshot_id":{"type":"string","title":"无障碍快照代次","description":"递增快照 ID（如 s1、s2），可回传给 click/type 做防陈旧校验"},"ax_tree":{"type":"string","title":"精简无障碍树快照","description":"最新精简后的页面可交互元素树"},"ax_diff":{"type":"string","title":"页面变化摘要","description":"本次操作前后新增/变更/消失的关键节点紧凑差异"},"changed":{"type":"boolean","title":"页面是否发生变化"},"message":{"type":"string","title":"执行摘要信息","description":"执行结果说明"},"outputs":{"type":"object","title":"模板输出字典","description":"自动化模板提取的结构化输出键值对"},"extracted":{"type":"object","title":"批量提取结果","description":"batch 中各 extract 步骤按 as 键汇总的结果"},"run_result":{"type":"object","title":"模板执行报告","description":"模板完整执行轨迹与诊断"}}}`

type rawActionDef struct {
	name, title, desc, risk, group string
	deferLoad, dynamic             bool
	inSchema                       string
}

var rawActionCatalog = []rawActionDef{
	// --- Core eager actions (15) ---
	{"navigate", "网页导航", "导航到目标网址（默认返回精简 ax_tree 与 snapshot_id）", "L0", "core", false, false, `{"type":"object","required":["url"],"properties":{"profile":{"type":"string","title":"浏览器配置"},"url":{"type":"string","title":"目标网址"},"wait_ms":{"type":"integer","title":"等待毫秒数"},"timeout_ms":{"type":"integer","title":"Auto-Wait 超时毫秒数"},"include_snapshot":{"type":"boolean","default":true,"title":"附带精简 ax_tree 快照"},"guard_captcha":{"type":"boolean","title":"执行前检测验证码"},"include_screenshot":{"type":"boolean","title":"附带截图"},"include_marks":{"type":"boolean","title":"附带 SoM 编号标注图"},"full_page":{"type":"boolean","title":"截取整页"},"param_name":{"type":"string","title":"录制参数名"}}}`},
	{"batch", "原子批量执行", "单次锁周期内按序执行 1-20 个 L0/L1 原子操作（填表/点击/选择/等待/提取），末尾返回最新 ax_tree 与 ax_diff", "L1", "core", false, false, `{"type":"object","required":["steps"],"properties":{"profile":{"type":"string","title":"浏览器配置"},"speed":{"type":"string","enum":["fast","human"],"default":"fast","title":"速度档位"},"stop_on_error":{"type":"boolean","default":true,"title":"遇错中止"},"include_snapshot":{"type":"boolean","default":true,"title":"末尾附带 ax_tree"},"timeout_ms":{"type":"integer","default":5000,"title":"单步超时毫秒数"},"steps":{"type":"array","minItems":1,"maxItems":20,"title":"有序原子步骤列表","items":{"type":"object","required":["action"],"properties":{"action":{"type":"string","enum":["navigate","click","hover","type","paste","press_key","select_option","check","scroll","upload_file","wait_for_selector","assert","extract","frame_switch"]},"url":{"type":"string"},"selector":{"type":"string"},"ref":{"type":"integer"},"snapshot_id":{"type":"string"},"frame":{"type":"string"},"text":{"type":"string"},"html":{"type":"string"},"file_path":{"type":"string"},"file_paths":{"type":"array","items":{"type":"string"}},"clear_first":{"type":"boolean"},"button":{"type":"string","enum":["left","right","middle"]},"click_count":{"type":"integer"},"key":{"type":"string"},"repeat":{"type":"integer"},"value":{"type":"string"},"label":{"type":"string"},"index":{"type":"integer"},"checked":{"type":"boolean"},"to":{"type":"string","enum":["into_view","top","bottom"]},"delta_x":{"type":"integer"},"delta_y":{"type":"integer"},"state":{"type":"string"},"source":{"type":"string"},"attribute":{"type":"string"},"regex":{"type":"string"},"url_contains":{"type":"string"},"main":{"type":"boolean"},"as":{"type":"string","description":"extract 结果存入 extracted[as]"},"wait_ms":{"type":"integer"}}}}}}`},
	{"ax_tree", "提取无障碍树", "提取剪枝压缩后的当前页面无障碍元素树", "L0", "core", false, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"}}}`},
	{"capture_marks", "编号视觉标注截图 (SoM)", "扫描视口可见可交互元素并绘制编号框，返回编号索引供 click/type(ref=N) 操作", "L0", "core", false, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"},"max_marks":{"type":"integer","default":80,"title":"最大标注元素数（上限 150）"}}}`},
	{"screenshot", "页面截屏", "捕获当前页面可视区域或整页截图", "L0", "core", false, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"},"full_page":{"type":"boolean","title":"截取整页"},"annotate_marks":{"type":"boolean","title":"绘制 SoM 编号标注框"},"max_marks":{"type":"integer","default":80,"title":"最大标注元素数"},"save_path":{"type":"string","title":"本地保存绝对路径"}}}`},
	{"click", "拟真点击", "点击页面元素或坐标（支持 CSS/xpath/text 选择器或 ref，默认返回最新 ax_tree）", "L1", "core", false, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"},"selector":{"type":"string","title":"元素选择器"},"ref":{"type":"integer","title":"无障碍索引"},"snapshot_id":{"type":"string","title":"快照代次校验"},"frame":{"type":"string","title":"目标 iframe 选择器"},"button":{"type":"string","enum":["left","right","middle"],"default":"left","title":"鼠标按键"},"click_count":{"type":"integer","default":1,"title":"点击次数"},"human":{"type":"boolean","default":true,"title":"启用拟真轨迹"},"target_x":{"type":"number","title":"目标 X"},"target_y":{"type":"number","title":"目标 Y"},"target_w":{"type":"number","title":"目标区域宽"},"target_h":{"type":"number","title":"目标区域高"},"timeout_ms":{"type":"integer","default":5000,"title":"超时毫秒数"},"wait_ms":{"type":"integer","title":"点击后等待毫秒数"},"include_snapshot":{"type":"boolean","default":true,"title":"附带最新 ax_tree"},"guard_captcha":{"type":"boolean"},"include_marks":{"type":"boolean","title":"附带 SoM 编号图"},"param_name":{"type":"string","title":"录制定位别名"}}}`},
	{"type", "拟真输入", "向目标输入文本或本地文件内容（默认返回最新 ax_tree）", "L1", "core", false, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"},"selector":{"type":"string","title":"元素选择器"},"ref":{"type":"integer","title":"无障碍索引"},"snapshot_id":{"type":"string","title":"快照代次校验"},"frame":{"type":"string","title":"目标 iframe 选择器"},"text":{"type":"string","title":"输入文本"},"file_path":{"type":"string","title":"文本文件绝对路径"},"clear_first":{"type":"boolean","title":"输入前清空"},"mode":{"type":"string","enum":["auto","human","insert"],"title":"输入模式"},"allow_typos":{"type":"boolean","default":false,"title":"允许拟真误击回退"},"timeout_ms":{"type":"integer","default":5000,"title":"超时毫秒数"},"wait_ms":{"type":"integer","title":"输入后等待毫秒数"},"include_snapshot":{"type":"boolean","default":true,"title":"附带最新 ax_tree"},"include_marks":{"type":"boolean","title":"附带 SoM 编号图"},"param_name":{"type":"string","title":"录制参数名"}}}`},
	{"paste", "剪贴板直贴", "通过页内 CDP ClipboardEvent 将纯文本、Markdown、HTML 或本地文件直贴到目标编辑器", "L1", "core", false, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"},"selector":{"type":"string","title":"元素选择器"},"ref":{"type":"integer","title":"元素编号"},"snapshot_id":{"type":"string","title":"快照代次校验"},"frame":{"type":"string","title":"目标 iframe 选择器"},"text":{"type":"string","title":"纯文本或 Markdown"},"html":{"type":"string","title":"富文本 HTML"},"file_path":{"type":"string","title":"本地文件绝对路径"},"clear_first":{"type":"boolean","title":"粘贴前清空"},"wait_ms":{"type":"integer","title":"粘贴后等待毫秒数"},"include_snapshot":{"type":"boolean","default":true,"title":"附带最新 ax_tree"},"include_marks":{"type":"boolean","title":"附带 SoM 编号图"}}}`},
	{"press_key", "按键", "发送键盘按键或组合键事件（如 Enter、Control+a）", "L1", "core", false, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"},"key":{"type":"string","title":"按键名"},"text":{"type":"string","title":"按键名别名"},"repeat":{"type":"integer","default":1,"title":"重复次数"},"wait_ms":{"type":"integer","title":"按键后等待毫秒数"},"include_snapshot":{"type":"boolean","default":true,"title":"附带最新 ax_tree"}}}`},
	{"scroll", "页面滚动", "滚动页面或指定容器", "L0", "core", false, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"},"selector":{"type":"string","title":"容器选择器"},"ref":{"type":"integer","title":"无障碍索引"},"frame":{"type":"string","title":"目标 iframe 选择器"},"to":{"type":"string","enum":["into_view","top","bottom"],"title":"滚动目标"},"delta_x":{"type":"integer","title":"水平像素增量"},"delta_y":{"type":"integer","title":"垂直像素增量"},"text":{"type":"string","title":"滚动方向兼容参数"}}}`},
	{"upload_file", "上传文件", "向文件输入框注入单个或多个本地文件路径", "L1", "core", false, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"},"selector":{"type":"string","title":"文件输入框选择器"},"ref":{"type":"integer","title":"无障碍索引"},"frame":{"type":"string","title":"目标 iframe 选择器"},"file_path":{"type":"string","title":"单个本地文件绝对路径"},"file_paths":{"type":"array","items":{"type":"string"},"title":"多个本地文件绝对路径"},"include_marks":{"type":"boolean","title":"附带 SoM 编号图"},"param_name":{"type":"string","title":"录制参数名"}}}`},
	{"wait_for_selector", "等待元素", "等待指定选择器或 ref 达到目标状态", "L0", "core", false, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"},"selector":{"type":"string","title":"元素选择器"},"ref":{"type":"integer","title":"无障碍索引"},"frame":{"type":"string","title":"目标 iframe 选择器"},"state":{"type":"string","title":"目标状态（attached/visible/hidden/detached）"},"wait_ms":{"type":"integer","title":"超时毫秒数"}}}`},
	{"extract", "提取页面数据", "从页面或元素提取文本、HTML、属性、URL、标题或正则匹配值", "L0", "core", false, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"},"selector":{"type":"string","title":"元素选择器"},"ref":{"type":"integer","title":"无障碍索引"},"frame":{"type":"string","title":"目标 iframe 选择器"},"source":{"type":"string","enum":["text","html","value","url","title","attr","count","exists"],"title":"提取来源"},"attribute":{"type":"string","title":"目标属性名"},"regex":{"type":"string","title":"正则表达式提取"},"output_key":{"type":"string","title":"录制输出变量名"}}}`},
	{"replay", "剧本重放", "按域名与剧本标识重放声明式浏览器自动化剧本", "L1", "core", false, true, `{"type":"object","required":["domain","playbook_key"],"properties":{"profile":{"type":"string","title":"浏览器配置"},"domain":{"type":"string","title":"目标域名"},"playbook_key":{"type":"string","title":"剧本标识"},"params":{"type":"object","title":"剧本参数"}}}`},
	{"submit", "提交表单/发布", "点击提交按钮或发送 Enter 执行高风险表单提交（独立 L2 治理动作）", "L2", "core", false, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"},"selector":{"type":"string","title":"提交按钮选择器"},"ref":{"type":"integer","title":"无障碍索引"},"snapshot_id":{"type":"string","title":"快照代次校验"},"frame":{"type":"string","title":"目标 iframe 选择器"},"timeout_ms":{"type":"integer","default":5000,"title":"超时毫秒数"},"wait_ms":{"type":"integer","title":"提交后等待毫秒数"},"include_snapshot":{"type":"boolean","default":true,"title":"附带最新 ax_tree"},"param_name":{"type":"string","title":"录制定位别名"}}}`},

	// --- Auxiliary navigation & interaction (11, deferred) ---
	{"reload", "刷新页面", "刷新当前页面（可选忽略缓存）", "L0", "navigation_aux", true, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"},"ignore_cache":{"type":"boolean","title":"忽略缓存"},"wait_until":{"type":"string","enum":["commit","dom","load","settle"],"title":"等待时机"},"wait_ms":{"type":"integer","title":"稳定等待毫秒数"}}}`},
	{"go_back", "后退", "浏览器历史后退一页", "L0", "navigation_aux", true, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"},"wait_until":{"type":"string","enum":["commit","dom","load","settle"]},"wait_ms":{"type":"integer"}}}`},
	{"go_forward", "前进", "浏览器历史前进一页", "L0", "navigation_aux", true, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"},"wait_until":{"type":"string","enum":["commit","dom","load","settle"]},"wait_ms":{"type":"integer"}}}`},
	{"hover", "拟真悬停", "移动光标悬停在目标元素上", "L0", "navigation_aux", true, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"},"selector":{"type":"string","title":"元素选择器"},"ref":{"type":"integer","title":"无障碍索引"},"frame":{"type":"string","title":"目标 iframe 选择器"}}}`},
	{"select_option", "下拉选择", "按 value、label 或 index 选择下拉框选项", "L1", "navigation_aux", true, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"},"selector":{"type":"string","title":"下拉框选择器"},"ref":{"type":"integer","title":"无障碍索引"},"frame":{"type":"string","title":"目标 iframe 选择器"},"value":{"type":"string","title":"选项 value"},"label":{"type":"string","title":"选项显示文本"},"index":{"type":"integer","title":"选项序号"},"text":{"type":"string","title":"选项值别名"},"timeout_ms":{"type":"integer","default":5000,"title":"超时毫秒数"},"wait_ms":{"type":"integer","title":"选择后等待毫秒数"},"include_snapshot":{"type":"boolean","default":true,"title":"附带最新 ax_tree"},"param_name":{"type":"string","title":"录制参数名"}}}`},
	{"check", "勾选复选框", "设置复选框或单选框的勾选状态", "L1", "navigation_aux", true, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"},"selector":{"type":"string","title":"元素选择器"},"ref":{"type":"integer","title":"无障碍索引"},"frame":{"type":"string","title":"目标 iframe 选择器"},"checked":{"type":"boolean","default":true,"title":"目标勾选状态"},"timeout_ms":{"type":"integer","default":5000,"title":"超时毫秒数"},"wait_ms":{"type":"integer","title":"勾选后等待毫秒数"},"include_snapshot":{"type":"boolean","default":true,"title":"附带最新 ax_tree"},"param_name":{"type":"string","title":"录制定位别名"}}}`},
	{"drag_drop", "拖拽元素", "将源元素拖拽至目标元素位置", "L1", "navigation_aux", true, false, `{"type":"object","required":["from_selector","to_selector"],"properties":{"profile":{"type":"string","title":"浏览器配置"},"from_selector":{"type":"string","title":"源元素选择器"},"to_selector":{"type":"string","title":"目标元素选择器"},"frame":{"type":"string","title":"目标 iframe 选择器"},"steps":{"type":"integer","title":"插值步数"}}}`},
	{"assert", "断言页面状态", "断言指定元素状态或文本内容", "L0", "navigation_aux", true, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"},"selector":{"type":"string","title":"元素选择器"},"ref":{"type":"integer","title":"无障碍索引"},"frame":{"type":"string","title":"目标 iframe 选择器"},"state":{"type":"string","title":"断言状态"},"text":{"type":"string","title":"期望文本"}}}`},
	{"extract_list", "提取结构化列表", "按列表项选择器与子字段映射批量提取结构化数据数组", "L0", "navigation_aux", true, false, `{"type":"object","required":["selector"],"properties":{"profile":{"type":"string","title":"浏览器配置"},"selector":{"type":"string","title":"列表项选择器"},"frame":{"type":"string","title":"目标 iframe 选择器"},"fields":{"type":"object","title":"子字段提取映射"},"source":{"type":"string","title":"单项来源"},"attribute":{"type":"string","title":"单项属性"},"limit":{"type":"integer","title":"最大提取条数"}}}`},
	{"detect_captcha", "检测人机验证", "按自定义或默认关键词检测当前页面是否出现验证码", "L0", "navigation_aux", true, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"},"keywords":{"type":"array","items":{"type":"string"},"title":"自定义检测关键词"}}}`},
	{"page_upload_fetch", "页内批量图床上传", "在当前已登录页面上下文内批量上传本地或外部图片 URL 到指定接口（自动带 Cookie），返回替换映射表", "L1", "navigation_aux", true, false, `{"type":"object","required":["endpoint","sources"],"properties":{"profile":{"type":"string","title":"浏览器配置"},"endpoint":{"type":"string","title":"图床上传接口 URL"},"sources":{"type":"array","items":{"type":"string"},"title":"图片路径或外部 URL 列表"},"base_dir":{"type":"string","title":"相对路径基准目录"},"field_name":{"type":"string","default":"file","title":"multipart 文件字段名"},"extra_fields":{"type":"object","title":"附加表单字段"},"headers":{"type":"object","title":"附加请求头"},"response_url_path":{"type":"string","title":"响应 JSON URL 路径"},"skip_host_contains":{"type":"array","items":{"type":"string"},"title":"跳过域名关键字"},"download_referer":{"type":"string","title":"下载防盗链 Referer"},"rewrite_file_path":{"type":"string","title":"待重写原文本文件路径"},"output_path":{"type":"string","title":"重写输出文件路径"},"context_url":{"type":"string","title":"上下文页面 URL"}}}`},

	// --- Tabs & Frames (2, deferred) ---
	{"tab", "标签页管理", "管理当前任务会话的浏览器标签页（op: list / new / switch / close）", "L1", "tabs_frames", true, false, `{"type":"object","required":["op"],"properties":{"op":{"type":"string","enum":["list","new","switch","close"],"description":"标签页操作类型"},"profile":{"type":"string","title":"浏览器配置"},"url":{"type":"string","title":"初始网址（op=new）"},"alias":{"type":"string","title":"标签页别名"},"index":{"type":"integer","title":"标签页序号（op=switch）"},"url_contains":{"type":"string","title":"URL 片段匹配（op=switch）"},"title_contains":{"type":"string","title":"标题片段匹配（op=switch）"},"latest":{"type":"boolean","title":"切到最新标签（op=switch）"},"main":{"type":"boolean","title":"切回主标签（op=switch）"}}}`},
	{"frame_switch", "切换 Frame", "切换到指定 iframe 或切回主文档", "L0", "tabs_frames", true, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"},"selector":{"type":"string","title":"iframe 选择器"},"url_contains":{"type":"string","title":"iframe URL 包含片段"},"main":{"type":"boolean","title":"切回主文档"}}}`},

	// --- Browser State (3, deferred) ---
	{"cookie", "Cookie 管理", "读取、写入或删除当前浏览器上下文的 Cookie（op: get / set / delete）", "L1", "browser_state", true, false, `{"type":"object","required":["op"],"properties":{"op":{"type":"string","enum":["get","set","delete"],"description":"Cookie 操作类型"},"profile":{"type":"string","title":"浏览器配置"},"urls":{"type":"array","items":{"type":"string"},"title":"限定 URL 列表（op=get）"},"cookie":{"type":"object","title":"Cookie 对象（op=set）"},"name":{"type":"string","title":"Cookie 名（op=delete）"},"url":{"type":"string","title":"URL（op=delete）"},"domain":{"type":"string","title":"域名（op=delete）"},"path":{"type":"string","title":"路径（op=delete）"}}}`},
	{"storage", "Web Storage 管理", "读写或删除 localStorage / sessionStorage 键值（op: get / set / remove）", "L1", "browser_state", true, false, `{"type":"object","required":["op","key"],"properties":{"op":{"type":"string","enum":["get","set","remove"],"description":"存储操作类型"},"profile":{"type":"string","title":"浏览器配置"},"area":{"type":"string","enum":["local","session"],"default":"local","title":"存储区域"},"key":{"type":"string","title":"键名"},"value":{"type":"string","title":"键值（op=set）"}}}`},
	{"dialog_policy", "设置弹窗策略", "配置原生 JS alert/confirm/prompt 弹窗的自动处理策略", "L1", "browser_state", true, false, `{"type":"object","required":["dialog_action"],"properties":{"profile":{"type":"string","title":"浏览器配置"},"dialog_action":{"type":"string","enum":["accept","dismiss"]},"prompt_text":{"type":"string"}}}`},

	// --- Recording & Playbooks (2, deferred) ---
	{"record", "剧本录制管理", "控制浏览器动作录制并编译为 Playbook v1.0（op: start / status / stop）", "L1", "recording_playbook", true, false, `{"type":"object","required":["op"],"properties":{"op":{"type":"string","enum":["start","status","stop"],"description":"录制操作类型"},"profile":{"type":"string","title":"浏览器配置"},"domain":{"type":"string","title":"目标域名（op=start）"},"playbook_key":{"type":"string","title":"剧本动作名（op=start）"},"description":{"type":"string","title":"剧本说明（op=start）"},"sample_inputs":{"type":"object","title":"样例输入字典（op=start）"},"auto_merge_domain":{"type":"boolean","default":true,"title":"自动合并域名配置（op=start）"},"auto_screenshot":{"type":"boolean","default":true,"title":"导航自动截图（op=start）"},"start_paused":{"type":"boolean","default":false,"title":"待机暂停启动（op=start）"},"save":{"type":"boolean","default":false,"title":"保存落盘（op=stop）"},"playbooks_dir":{"type":"string","title":"剧本目录路径（op=stop）"},"extract_output_url":{"type":"string","title":"末尾提取 URL 输出变量名（op=stop）"},"discard":{"type":"boolean","default":false,"title":"丢弃录制（op=stop）"}}}`},
	{"playbook", "剧本读写与校验", "读取、手术级打补丁修改或静态校验 Playbook v1.0 模板（op: get / patch / validate）", "L1", "recording_playbook", true, false, `{"type":"object","required":["op"],"properties":{"op":{"type":"string","enum":["get","patch","validate"],"description":"剧本管理操作类型"},"domain":{"type":"string","title":"目标域名（op=get/patch）"},"playbook_key":{"type":"string","title":"剧本动作名（op=get/patch）"},"playbooks_dir":{"type":"string","title":"剧本目录路径"},"include_domain":{"type":"boolean","default":true,"title":"返回域名配置（op=get）"},"dry_run":{"type":"boolean","default":false,"title":"仅校验试运行（op=patch）"},"ops":{"type":"array","title":"补丁操作列表（op=patch）","items":{"type":"object","required":["op"],"properties":{"op":{"type":"string","enum":["upsert_input","remove_input","upsert_locator","remove_locator","insert_step","replace_step","update_step","remove_step","upsert_guard","remove_guard","set_defaults","set_description","set_outputs"]},"scope":{"type":"string","enum":["template","domain"]},"name":{"type":"string"},"input":{"type":"object"},"target":{"type":"object"},"position":{"type":"string","enum":["before","after","start","end"]},"anchor_step_id":{"type":"string"},"step_id":{"type":"string"},"step":{"type":"object"},"patch":{"type":"object"},"guard":{"type":"object"},"defaults":{"type":"object"},"description":{"type":"string"},"outputs":{"type":"object"}}}}}}`},

	// --- Session & Admin (4, deferred) ---
	{"status", "查询浏览器池状态", "返回当前会话池、Profile、Stealth 档位与活动任务状态", "L0", "session_admin", true, false, `{"type":"object","properties":{}}`},
	{"stealth_probe", "探测浏览器隐身指纹", "在当前页面执行只读指纹与反检测状态诊断", "L0", "session_admin", true, false, `{"type":"object","properties":{"profile":{"type":"string","title":"浏览器配置"}}}`},
	{"live_session", "远程实时接管会话", "开启或关闭当前任务浏览器标签页的远程实时画面与交互接管通道（op: open / close）", "L1", "session_admin", true, false, `{"type":"object","required":["op"],"properties":{"op":{"type":"string","enum":["open","close"],"description":"接管会话操作类型"},"profile":{"type":"string","title":"浏览器配置（op=open）"},"record_controls":{"type":"boolean","default":false,"title":"显示录制控制条（op=open）"}}}`},
	{"close", "关闭会话或 Profile", "关闭当前任务会话标签页或优雅关闭指定 Profile 浏览器进程（target: session / profile）", "L0", "session_admin", true, false, `{"type":"object","properties":{"target":{"type":"string","enum":["session","profile"],"default":"session","description":"关闭目标（session 或 profile）"},"profile":{"type":"string","title":"浏览器配置名称"}}}`},
}

// CommonOutputSchema returns the shared JSON Schema for action outputs.
func CommonOutputSchema() json.RawMessage {
	return json.RawMessage(commonOutputSchemaJSON)
}

// ActionCatalog returns a fresh slice of all supported browser action definitions.
func ActionCatalog() []ActionDef {
	outSchema := CommonOutputSchema()
	catalog := make([]ActionDef, len(rawActionCatalog))
	for i, ad := range rawActionCatalog {
		catalog[i] = ActionDef{
			Name:          ad.name,
			Title:         ad.title,
			Description:   ad.desc,
			Risk:          ad.risk,
			Group:         ad.group,
			DeferLoad:     ad.deferLoad,
			DynamicSchema: ad.dynamic,
			InputSchema:   json.RawMessage(ad.inSchema),
			OutputSchema:  outSchema,
		}
	}
	return catalog
}

// LookupAction returns the ActionDef with the given name if present in the catalog.
func LookupAction(name string) (ActionDef, bool) {
	outSchema := CommonOutputSchema()
	for _, ad := range rawActionCatalog {
		if ad.name == name {
			return ActionDef{
				Name:          ad.name,
				Title:         ad.title,
				Description:   ad.desc,
				Risk:          ad.risk,
				Group:         ad.group,
				DeferLoad:     ad.deferLoad,
				DynamicSchema: ad.dynamic,
				InputSchema:   json.RawMessage(ad.inSchema),
				OutputSchema:  outSchema,
			}, true
		}
	}
	return ActionDef{}, false
}

// ActionGroups returns the ordered list of distinct action groups in the catalog.
func ActionGroups() []string {
	seen := make(map[string]bool)
	var groups []string
	for _, ad := range rawActionCatalog {
		if !seen[ad.group] {
			seen[ad.group] = true
			groups = append(groups, ad.group)
		}
	}
	return groups
}

// EnabledProtocols returns the protocols compiled into this binary.
func EnabledProtocols() []string {
	var protocols []string
	if RPCSupported {
		protocols = append(protocols, "rpc")
	}
	if MCPSupported {
		protocols = append(protocols, "mcp")
	}
	return protocols
}

// ResolveDynamicInputSchema resolves dynamic input schema refinements (such as replay playbook inputs).
func (s *Server) ResolveDynamicInputSchema(action string, partialInput json.RawMessage) (json.RawMessage, json.RawMessage, string, error) {
	def, ok := LookupAction(action)
	if !ok {
		return nil, nil, "", fmt.Errorf("unknown action %q", action)
	}
	if action != "replay" || s == nil || s.engine == nil || s.engine.Store == nil {
		return def.InputSchema, def.OutputSchema, "", nil
	}
	var partial struct {
		Domain      string `json:"domain"`
		PlaybookKey string `json:"playbook_key"`
		TemplateKey string `json:"template_key"` // Backward-compatible alias
	}
	_ = json.Unmarshal(partialInput, &partial)
	domain := strings.TrimSpace(partial.Domain)
	pbKey := strings.TrimSpace(partial.PlaybookKey)
	if pbKey == "" {
		pbKey = strings.TrimSpace(partial.TemplateKey)
	}
	if domain == "" || pbKey == "" {
		return def.InputSchema, def.OutputSchema, "", nil
	}
	tpl, found := s.engine.Store.GetTemplate(domain, pbKey)
	if !found || tpl == nil || len(tpl.Inputs) == 0 {
		return def.InputSchema, def.OutputSchema, "", nil
	}

	var base map[string]any
	_ = json.Unmarshal(def.InputSchema, &base)
	props, _ := base["properties"].(map[string]any)
	paramProps := make(map[string]any, len(tpl.Inputs))
	keys := make([]string, 0, len(tpl.Inputs))
	for k := range tpl.Inputs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var reqList []string
	for _, k := range keys {
		inSpec := tpl.Inputs[k]
		jType := strings.ToLower(strings.TrimSpace(inSpec.Type))
		switch jType {
		case "number", "boolean", "array", "object":
		default:
			jType = "string"
		}
		desc := strings.TrimSpace(inSpec.Description)
		if desc == "" {
			desc = "剧本所需输入参数 (" + k + ")"
		}
		pDef := map[string]any{"type": jType, "description": desc}
		if strings.TrimSpace(inSpec.Title) != "" {
			pDef["title"] = inSpec.Title
		}
		if inSpec.Default != nil {
			pDef["default"] = inSpec.Default
		}
		if len(inSpec.Enum) > 0 {
			pDef["enum"] = inSpec.Enum
		}
		if len(inSpec.EnumLabels) > 0 {
			pDef["x-ui-enum-labels"] = inSpec.EnumLabels
		}
		if strings.TrimSpace(inSpec.Group) != "" {
			pDef["x-ui-group"] = inSpec.Group
		}
		if strings.TrimSpace(inSpec.ControlType) != "" {
			pDef["x-ui-widget"] = inSpec.ControlType
		}
		if jType == "array" {
			pDef["items"] = map[string]any{"type": "string"}
		}
		paramProps[k] = pDef
		if inSpec.Required {
			reqList = append(reqList, k)
		}
	}
	paramsObj := map[string]any{
		"type":                 "object",
		"title":                "剧本参数",
		"properties":           paramProps,
		"additionalProperties": true,
	}
	if len(reqList) > 0 {
		paramsObj["required"] = reqList
	}
	props["params"] = paramsObj
	refinedRaw, _ := json.Marshal(base)
	return refinedRaw, def.OutputSchema, domain + "_" + pbKey, nil
}

type memResponseWriter struct {
	header http.Header
	code   int
	buf    bytes.Buffer
}

func newMemResponseWriter() *memResponseWriter {
	return &memResponseWriter{header: make(http.Header), code: http.StatusOK}
}

func (m *memResponseWriter) Header() http.Header         { return m.header }
func (m *memResponseWriter) WriteHeader(code int)        { m.code = code }
func (m *memResponseWriter) Write(p []byte) (int, error) { return m.buf.Write(p) }

// ExecuteAction invokes a browser action via the server's unified handler and returns
// a protocol-agnostic ActionResult.
func (s *Server) ExecuteAction(ctx context.Context, action string, input json.RawMessage, execCtx ActionExecContext, onProgress ProgressFunc) ActionResult {
	startedAt := time.Now()
	emitProgress := func(pct int, msg string) {
		if onProgress != nil {
			onProgress(pct, msg)
		}
	}

	inMap := map[string]any{}
	if len(input) > 0 {
		_ = json.Unmarshal(input, &inMap)
	}
	inMap["action"] = action
	mergedInput, _ := json.Marshal(inMap)

	emitProgress(10, formatBrowserStartProgress(action, inMap))

	if action == "replay" && onProgress != nil {
		ctx = automation.WithStepProgress(ctx, func(idx, total int, tr automation.StepTrace) {
			pct := 15
			if total > 0 {
				pct = 15 + (idx*80)/total
				if pct > 95 {
					pct = 95
				}
			}
			msg := fmt.Sprintf("[%d/%d] %s (%s) · %s (%dms)", idx, total, tr.StepID, tr.Op, tr.Status, tr.DurationMs)
			if tr.Error != "" {
				msg += " · " + truncateProgressText(tr.Error, 80)
			}
			emitProgress(pct, msg)
		})
	}

	reqBody, _ := json.Marshal(map[string]any{
		"task_id":         execCtx.TaskID,
		"step_id":         execCtx.StepID,
		"idempotency_key": execCtx.IdempotencyKey,
		"input":           json.RawMessage(mergedInput),
	})

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "/execute", bytes.NewReader(reqBody))
	if err != nil {
		return ActionResult{
			Outcome:      ActionOutcomeFailed,
			ErrorCode:    "E_BROWSER_REQ",
			ErrorMessage: err.Error(),
		}
	}
	httpReq.Header.Set("Content-Type", "application/json")
	mw := newMemResponseWriter()
	s.handleExecute(mw, httpReq)

	if mw.code < 200 || mw.code >= 300 {
		return ActionResult{
			Outcome:      ActionOutcomeFailed,
			ErrorCode:    "E_BROWSER_HTTP",
			ErrorMessage: strings.TrimSpace(mw.buf.String()),
		}
	}

	var legacyReply struct {
		Completed bool            `json:"completed"`
		Output    json.RawMessage `json:"output"`
		Error     string          `json:"error"`
	}
	if err := json.Unmarshal(mw.buf.Bytes(), &legacyReply); err != nil {
		return ActionResult{
			Outcome:      ActionOutcomeFailed,
			ErrorCode:    "E_BROWSER_DECODE",
			ErrorMessage: err.Error(),
		}
	}

	var outMap map[string]any
	if len(legacyReply.Output) > 0 {
		_ = json.Unmarshal(legacyReply.Output, &outMap)
	}

	if status, _ := outMap["status"].(string); status == "human_assist" {
		msg, _ := outMap["message"].(string)
		if msg == "" {
			if rr, ok := outMap["run_result"].(map[string]any); ok {
				if e, ok := rr["error"].(string); ok && e != "" {
					msg = e
				} else if m, ok := rr["message"].(string); ok && m != "" {
					msg = m
				}
			}
		}
		if msg == "" {
			msg = "请在浏览器窗口完成人工操作后继续执行。"
		}
		guardCode, _ := outMap["guard_code"].(string)
		liveSession, _ := outMap["live_session"].(map[string]any)
		return ActionResult{
			Outcome:   ActionOutcomeHumanAssist,
			RawOutput: legacyReply.Output,
			OutputMap: outMap,
			HumanAssist: &HumanAssistDetails{
				Reason:      "human assistance required",
				GuardCode:   guardCode,
				Message:     msg,
				Diagnostics: outMap["diagnostics"],
				LiveSession: liveSession,
			},
		}
	}

	if legacyReply.Error != "" {
		return ActionResult{
			Outcome:      ActionOutcomeFailed,
			ErrorCode:    "E_BROWSER_EXEC",
			ErrorMessage: legacyReply.Error,
		}
	}
	if status, _ := outMap["status"].(string); status == "failed" || status == "aborted" || status == "cancelled" {
		msg := "browser action stopped with status " + status
		if rr, ok := outMap["run_result"].(map[string]any); ok {
			if e, ok := rr["error"].(string); ok && e != "" {
				msg = e
			}
		}
		return ActionResult{
			Outcome:      ActionOutcomeFailed,
			ErrorCode:    "E_BROWSER_EXEC",
			ErrorMessage: msg,
		}
	}

	emitProgress(100, formatBrowserDoneProgress(action, inMap, outMap, time.Since(startedAt).Milliseconds()))
	return ActionResult{
		Outcome:   ActionOutcomeCompleted,
		RawOutput: legacyReply.Output,
		OutputMap: outMap,
	}
}

func truncateProgressText(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "))
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

func formatTargetHint(inMap map[string]any) string {
	if ref, ok := inMap["ref"].(float64); ok && ref > 0 {
		return fmt.Sprintf("ref=%d", int(ref))
	}
	if sel, _ := inMap["selector"].(string); strings.TrimSpace(sel) != "" {
		return truncateProgressText(sel, 48)
	}
	return ""
}

func formatBrowserStartProgress(action string, inMap map[string]any) string {
	paramName, _ := inMap["param_name"].(string)
	paramSuffix := ""
	if strings.TrimSpace(paramName) != "" {
		paramSuffix = fmt.Sprintf(" [param=%s]", strings.TrimSpace(paramName))
	}

	switch action {
	case "navigate":
		if u, _ := inMap["url"].(string); u != "" {
			return fmt.Sprintf("正在打开页面 %s", truncateProgressText(u, 96))
		}
	case "click", "submit", "hover":
		if t := formatTargetHint(inMap); t != "" {
			return fmt.Sprintf("正在执行 %s · %s%s", action, t, paramSuffix)
		}
	case "type":
		t := formatTargetHint(inMap)
		txt, _ := inMap["text"].(string)
		return fmt.Sprintf("正在输入 %s (%d 字符)%s", t, len([]rune(txt)), paramSuffix)
	case "check":
		t := formatTargetHint(inMap)
		checked := true
		if b, ok := inMap["checked"].(bool); ok {
			checked = b
		}
		return fmt.Sprintf("正在设置勾选 %s (checked=%v)%s", t, checked, paramSuffix)
	case "select_option":
		t := formatTargetHint(inMap)
		val, _ := inMap["value"].(string)
		if val == "" {
			val, _ = inMap["label"].(string)
		}
		return fmt.Sprintf("正在选择下拉项 %s = %s%s", t, truncateProgressText(val, 32), paramSuffix)
	case "upload_file":
		t := formatTargetHint(inMap)
		return fmt.Sprintf("正在上传文件 %s%s", t, paramSuffix)
	case "frame_switch":
		if m, _ := inMap["main"].(bool); m {
			return "正在切回主文档 (main frame)"
		}
		if sel, _ := inMap["selector"].(string); sel != "" {
			return fmt.Sprintf("正在切入 iframe %s", truncateProgressText(sel, 64))
		}
	case "screenshot":
		if fp, _ := inMap["full_page"].(bool); fp {
			return "正在截取整页画面 (full_page=true)"
		}
		return "正在截取可视区域画面"
	case "ax_tree":
		return "正在读取页面无障碍树 (AXTree)"
	case "extract":
		t := formatTargetHint(inMap)
		outKey, _ := inMap["output_key"].(string)
		if outKey != "" {
			return fmt.Sprintf("正在提取页面数据 %s -> outputs.%s", t, outKey)
		}
		if t != "" {
			return fmt.Sprintf("正在提取页面数据 %s", t)
		}
	case "record":
		op, _ := inMap["op"].(string)
		dom, _ := inMap["domain"].(string)
		key, _ := inMap["playbook_key"].(string)
		if dom != "" || key != "" {
			return fmt.Sprintf("正在执行 record(%s) · %s/%s", op, dom, key)
		}
		return fmt.Sprintf("正在执行 record(%s)", op)
	case "playbook":
		op, _ := inMap["op"].(string)
		dom, _ := inMap["domain"].(string)
		key, _ := inMap["playbook_key"].(string)
		if op == "patch" {
			if ops, ok := inMap["ops"].([]any); ok && len(ops) > 0 {
				return fmt.Sprintf("正在修补剧本 %s/%s (%d 项补丁)", dom, key, len(ops))
			}
		}
		if op == "validate" {
			return "正在校验剧本目录"
		}
		return fmt.Sprintf("正在读取剧本 %s/%s", dom, key)
	case "replay":
		dom, _ := inMap["domain"].(string)
		key, _ := inMap["playbook_key"].(string)
		return fmt.Sprintf("正在回放剧本 %s/%s", dom, key)
	}
	return "正在执行浏览器动作 " + action
}

func formatBrowserDoneProgress(action string, inMap, outMap map[string]any, durationMs int64) string {
	switch action {
	case "navigate":
		u, _ := outMap["url"].(string)
		title, _ := outMap["title"].(string)
		if title != "" || u != "" {
			return fmt.Sprintf("页面加载完成 · %s (%s, %dms)", truncateProgressText(title, 36), truncateProgressText(u, 64), durationMs)
		}
	case "screenshot":
		if b64, _ := outMap["screenshot_base64"].(string); len(b64) > 0 {
			return fmt.Sprintf("截图完成 (%d KB, %dms)", len(b64)/1024, durationMs)
		}
	case "page_upload_fetch":
		if msg, _ := outMap["message"].(string); msg != "" {
			if rw, _ := outMap["rewritten_file_path"].(string); rw != "" {
				return fmt.Sprintf("页内批量上传完成 · %s · rewritten (%dms)", msg, durationMs)
			}
			return fmt.Sprintf("页内批量上传完成 · %s (%dms)", msg, durationMs)
		}
	case "replay":
		dom, _ := inMap["domain"].(string)
		key, _ := inMap["playbook_key"].(string)
		if rr, ok := outMap["run_result"].(map[string]any); ok {
			if tr, ok := rr["trace"].([]any); ok {
				okCnt, skipCnt := 0, 0
				for _, item := range tr {
					if m, ok := item.(map[string]any); ok {
						st, _ := m["status"].(string)
						if st == "skipped" {
							skipCnt++
						} else if st == "ok" || st == "recovered" {
							okCnt++
						}
					}
				}
				return fmt.Sprintf("剧本回放完成 %s/%s · 共 %d 步（执行 %d / 跳过 %d，%dms）", dom, key, len(tr), okCnt, skipCnt, durationMs)
			}
		}
	case "playbook":
		op, _ := inMap["op"].(string)
		if op == "patch" {
			dom, _ := inMap["domain"].(string)
			key, _ := inMap["playbook_key"].(string)
			ver, _ := outMap["version"].(float64)
			cnt, _ := outMap["applied_ops_count"].(float64)
			return fmt.Sprintf("剧本补丁完成 %s/%s v%d · 已应用 %d 项补丁 (%dms)", dom, key, int(ver), int(cnt), durationMs)
		}
	case "record":
		op, _ := inMap["op"].(string)
		if op == "stop" {
			dom, _ := outMap["domain"].(string)
			key, _ := outMap["playbook_key"].(string)
			return fmt.Sprintf("录制编译完成 %s/%s (%dms)", dom, key, durationMs)
		}
	default:
		if t := formatTargetHint(inMap); t != "" {
			return fmt.Sprintf("动作 %s 完成 · %s (%dms)", action, t, durationMs)
		}
	}
	return fmt.Sprintf("动作 %s 完成 (%dms)", action, durationMs)
}
