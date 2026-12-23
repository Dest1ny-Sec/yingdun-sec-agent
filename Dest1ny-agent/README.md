# 隐盾安全 Agent

任务 Agent，支持两种模式：

- **CTF 解题**：`mode` 省略或设为 `ctf`，交付 flag。
- **实战评估**：`mode` 设为 `pentest`，产出经过「现象 vs 真实漏洞」复核的漏洞发现与报告。

两种模式共用同一套引擎（规划 / 调度 / 共享黑板 / 工具循环 / 崩溃恢复），区别只在任务定义。

## 运行

需要 Go 1.26.3。模型使用 OpenAI 兼容 API，凭据只通过运行时环境变量提供。

```bash
export TS_LLM_BASE_URL=https://your-provider.example/v1
export TS_LLM_MODEL=your-model
export TS_LLM_KEY=...
go run ./cmd/destiny-agent -task examples/task.json -state ./run/state.json -llm
```

`-workers 3` 允许最多三个独立步骤并行；有依赖的后续步骤由 Planner 根据前一步结果分轮生成。默认串行。`-max-rounds 0` 不限制规划轮数；设置正值后，达到上限返回错误，保留状态，不标记完成。`-context-window` 应匹配模型上下文窗口。

默认工具包含文件操作和 Bash；`-tools files` 可禁用 Shell。工作目录是 `<state 所在目录>/work`。工具具有运行进程的权限；工作目录不是安全沙箱。请使用适合任务权限的账号或容器运行。

## 任务与验收

参考 [examples/task.json](examples/task.json)：

- `objective`：目标。
- `inputs`：输入位置，建议使用绝对路径。
- `constraints`：任务范围与操作限制，注入规划和执行上下文；不是操作系统级访问控制。
- `acceptance`：完成条件。
- `submission`：提交说明。
- `delivery.source`：相对工作目录的候选文件，不允许目录穿越或指向目录外的符号链接。
- `delivery.destination`：最终文件路径，相对工作目录或绝对路径；必须是文件路径。

机械验收支持：

```text
file:candidate.txt
contains:candidate.txt:expected text
http:https://example.com/path|200
```

HTTP URL 可以包含端口，预期状态使用 `|` 分隔；未指定时为 200。自然语言条件交给独立模型会话，用 Read/Grep/Glob/LS 只读工具检查产物，需要返回检查依据。机械条件失败时不会被模型覆盖。主观条件的模型验收不是数学证明，适合机器检查的要求应尽量写成机械条件。

确定性提交支持**文件交付与 HTTP API**。文件交付保存验收内容快照并回读校验 SHA256；HTTP 适配器使用稳定幂等键、业务状态查询、身份与内容摘要核验。HTTP 平台必须真正支持该幂等/回执契约，不能把任意接口地址直接视为已适配。配置与能力边界见 [长任务运行与平台提交](docs/runtime.md)，示例见 [task-http.json](examples/task-http.json)。命令提交尚未实现。

## 实际执行链路

```text
Engine（独占状态锁）
  → Workflow.execute
    → Scheduler → 模型 Planner → Worker / Norma 工具循环
    → SQLite 黑板、事实、每意图检查点、Observer 摘要
  → Workflow.verify
    → 机械检查 + 必要时只读模型复核
    → 保存验收内容快照
  → Workflow.submit / reconcile
    → 写入或查询目的文件 → 回读校验
  → done
```

Planner 无执行工具，Worker 不负责最终交付。Worker 使用 `save_checkpoint` 保存中间进度，结束返回结构化 done/continue/blocked，不用“未发现”等词猜测成败。continue 恢复同一意图。模型调用异常返回错误，重跑恢复；不会把超时当完成。

SQLite 黑板保存在 `<state>.db`，状态锁为 `<state>.lock`。锁由操作系统持有，退出或崩溃自动释放；锁文件可留在磁盘，不需要删除。取得锁并确认任务身份后，才恢复遗留领取。不要同时使用不同 state 文件控制同一个任务，也不要让外部进程修改运行目录。更换任务或修改定义必须使用新的状态路径。

恢复时重新运行同一命令。已经完成的任务不再次提交；提交前持久化 submission_started 标记，中断后选择 reconcile，使用验收快照核对或幂等写回，不使用后来改变的源文件。检查点恢复不是任意外部副作用的事务回滚：Worker 的外部写操作仍需任务自身提供幂等或查询方法。

旧版通过默认脚本产生的 done 不是真实执行凭据，应使用新的运行目录。

## TSecBench 评测

`-bench` 模式直接跑一个完整的 TSecBench 跑分任务：列出题目、启动 1–3 个靶场容器、解题、提交 flag、关闭容器释放资源。

```bash
export BENCHMARK_BASE_URL=https://<平台地址>
export BENCHMARK_TOKEN=<创建跑分任务时下发的 token>
export TS_LLM_KEY=... TS_LLM_BASE_URL=... TS_LLM_MODEL=...

go run ./cmd/destiny-agent -bench -bench-concurrency 2 -bench-root ./bench
```

每个题目是一套独立的任务：`bench/<unique_code>/` 下有各自的 state、SQLite 黑板和 work 目录，一题完成不影响其他题。Agent 的交付物固定为 `flags.txt`（一行一个 flag），框架读回后逐个提交。

关键行为：

- **容器一定会被关闭**：解题失败、取消、超时都会在 defer 中释放容器，否则会占满平台的 3 个并发槽位。`-bench-hint` 可在解题前取提示（会按题目配置扣分）。
- **并发受平台上限约束**：`-bench-concurrency` 最大 3，超过直接报错而不是静默截断。
- **提交去重**：同一 flag 重复提交返回 `duplicate` 不视为失败；完成后回查题目列表对账，以平台数据为准，且只取更大值，避免列表滞后把刚成功的 flag 抹掉。
- **错误码分类**：`503 resource_unavailable` 自动退避重试；`task_not_found` / `challenge_not_found` / `invalid_state` 直接失败，不重试。
- **入口地址不缓存**：容器地址只在本题 start 与 close 之间有效，close 后同一 IP 可能分配给别的题。

`-bench-only a,b` 只解指定题目；默认跳过已通关的题目。

## 实战评估模式

把 `mode` 设为 `pentest`，Agent 就从"解题"切换为"授权评估"：产出**经过复核的漏洞发现**，而不是 flag。

```bash
go run ./cmd/destiny-agent \
  -task examples/pentest.json \
  -state ./run/state.json \
  -llm
```

与 CTF 模式的差别只在任务定义（框架同一套）：

| | CTF | 实战 |
|---|---|---|
| 完成条件 | 提交正确 flag | 至少 1 个漏洞通过 SRC 复核 |
| 必填字段 | `acceptance` + `submission` | `scope.targets`（授权范围） |
| Agent 交付物 | `flags.txt` | 调用 `report_finding` 记录发现 |
| 验收 | 机械核对（file/contains/http） | 现象 vs 真实漏洞判定 |

### 现象 vs 真实漏洞（SRC 判定）

这是实战模式的核心。一个发现只有在能展示**攻击结果**时才被确认为漏洞：

- 未授权读到他人/受保护数据（不是"返回 200"）
- 认证/授权绕过且真正获得访问
- 注入导致取回数据或执行代码
- 任何可复现、PoC 能展示实际危害的利用

以下只是**现象**，单独不构成漏洞，会被驳回：
CORS 配置、缺失安全响应头、HSTS、版本号/指纹泄露、端点存在、目录列表、自 XSS、开放重定向、限流缺失、用户名枚举。

判定分两层，避免被弱模型带偏：

1. **确定性预筛**（不调模型）——命中现象关键词且证据中没有利用标记的，直接驳回；配置类问题严重度强制压到 Low。
2. **证据复核**——通过预筛的发现交给模型按 SRC 标准审，要求指出具体危害；复核不通过即驳回。

被驳回的发现不会消失，会以「已排除项」列进报告，说明评估覆盖面。

### SRC 打法库

镜像内嵌一套 SRC 实战知识库（56 篇：49 个技术手册 + payload 弹药库 + 绕过速查），来自
[Des-src-master](https://github.com/wangjunjie92/deepseek-v4-pro-unrestricted) 的 `知识库`/`弹药库`。

规划器启动时带着**速查卡**（过滤垃圾 / 进站节奏 / 参数角色 / 证据要求）和**安全红线**（最小伤害、不压测、不留后门）；具体技术手册由 Agent 用 `recall_knowledge` 工具按需拉取：

```
recall_knowledge(card=true)          # 读速查卡与路由表
recall_knowledge(query="ssrf jwt")   # 按关键词搜手册
recall_knowledge(doc="idor-test")    # 读整篇
```

按需加载而不是全塞进 prompt：知识库约 930KB，逐轮注入会撑爆上下文；检索时文件名/标题命中
权重远高于正文命中，避免「正文提到 SSRF」的其它手册挤掉 `ssrf-test` 本身。

**知识库只决定怎么测，不决定什么算漏洞。** 判定权仍在 SRC gate（现象 vs 真实漏洞），
知识库无法把不成立的发现「说成」漏洞。

### 报告

任务结束后自动生成 `<state>.report.md`：摘要、按严重度排序的漏洞详情（影响/证据/复现/修复建议）、已排除项、事实附录。

### 界面

```bash
# 只读控制台（只查看，不启动）
go run ./cmd/destiny-agent -ui -task examples/pentest.json -state ./run/state.json

# 可在页面上直接启动评估（会消耗模型 token）
go run ./cmd/destiny-agent -ui -ui-run -task examples/pentest.json -state ./run/state.json
# → http://127.0.0.1:8787
```

单页控制台，零依赖、内嵌在二进制里，每 3 秒自动刷新：

| 页面 | 内容 |
|---|---|
| **概览** | 四个计数卡（确认/待复核/已排除/事实）+ 确认漏洞列表 + 严重度分布 |
| **漏洞发现** | 已确认与待复核分组，点击展开看影响/证据/复现/修复建议 |
| **已排除** | 记录为现象但未构成漏洞的项，附排除理由（说明评估覆盖面） |
| **评估事实** | Agent 过程中确认的中间结论，带来源步骤和置信度 |
| **评估报告** | 可直接交付客户的 Markdown 全文 |
| **授权范围** | 目标、排除项、红线、授权方 |

界面按严重度着色（严重=红、高危=橙、中危=黄、低危=绿），支持浅色/深色自动切换，窄屏自适应。

## 显式模拟

```bash
go run ./cmd/destiny-agent -task examples/task.json -state ./run/state.json -demo
go run ./cmd/destiny-agent -task examples/task.json -state ./run/state.json -script examples/script.json
```

模拟会打印明显提示，状态路径自动加 `.simulation` 后缀，不污染真实任务。未指定 `-llm`、`-demo` 或 `-script` 会报错。

## 验证

```bash
go build ./...
go vet ./...
go test -race ./...
```

测试包含真实 Norma SDK + 本地模拟模型服务、实际文件工具调用、SQLite 调度、机械验收、文件交付与中断核对。不调用付费模型。执行测试需要本机回环端口权限。真实模型完成质量仍需用具体任务验收。

## 长任务能力

- 持久步骤依赖、前置条件和步骤级验收；整批计划事务写入。
- 操作级活动监督、安全错误重试与未知写入结果保护。
- 持久运行事件和 Planner→Worker 纠偏消息。
- 有界记忆视图与历史检索。
- 连续验收失败时的按需盲点复核。

没有固定任务总时限或默认总轮数上限。`-idle-timeout` 只用于识别操作失活；不响应取消的工具或未知外部写入，不能用不断重启来假装恢复成功。完整配置与恢复限制见 [runtime.md](docs/runtime.md)。

托管沙箱接入与环境变量说明：[docs/hosted.md](docs/hosted.md)。

难题停滞复核、换题与恢复：[docs/adaptive-scheduling.md](docs/adaptive-scheduling.md)。
