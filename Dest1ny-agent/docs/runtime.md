# 长任务运行与平台提交

## 明确依赖的步骤

Planner 可以输出如下计划，本批次 key 会映射为持久步骤 ID：

```json
{
  "kind": "intents",
  "intents": [
    {"key":"prepare", "description":"生成 candidate.txt", "acceptance":["file:candidate.txt"]},
    {"key":"check", "description":"检查并完善内容", "depends_on":["prepare"], "requires":["file:candidate.txt"]}
  ]
}
```

框架先验证引用和循环，再通过一个 SQLite 事务写入整批步骤。Scheduler 只分派依赖已完成、所需事实存在且 requires 检查通过的步骤；SQLite 领取操作也检查步骤与事实依赖。acceptance 是步骤完成前的机械验收，任务本身还有独立的最终验收。

失败或被取消步骤的后继不会执行，转为失败并交给 Planner 规划替代路线。三次相同的持久检查点会触发无进展诊断，结束该方法并重新规划，不会把任务标记完成。它是一个启发式：长操作应持续保存有意义的检查点。

## Supervisor 与事件

`-idle-timeout 5m`：一个操作在没有模型事件或工具活动的情况下达到该时间，会被取消；不是任务总预算。`-retries 3`：安全操作遇到网络错误、429/部分5xx时退避重试；认证、配置或格式错误不重试。默认退避为 1s、2s，实际取决于 attempts。

规划和只读复核可以重试。Worker 在发生写操作之后遇到错误，禁止自动重放整个执行；工具的未知结果需要先核对。SDK/网络执行必须响应 context 取消；若超出取消宽限仍不返回，Supervisor 返回 unresponsive，禁止并行启动替代执行，宿主应结束/隔离该进程。Supervisor 不会强行杀死任意 Go goroutine。

持久事件在 `<state>.db` 的 events 表，可用 SQLite 查看：

```sql
SELECT at,kind,intent_id,detail FROM events ORDER BY id DESC LIMIT 50;
```

日志不保存工具参数或响应正文，动作记录使用工具名和参数摘要。模型/工具输出仍应按任务权限管理。工具开始与完成不匹配的写操作会阻止崩溃恢复，不能因重启而遗忘。核对外部实际状态后，可由集成程序调用 `SQLiteBoard.ResolveAction` 记入审计记录，再恢复；该方法不是允许盲目重放的开关。

## 运行中纠偏

默认每 10 秒，或有 Worker 完成而其他 Worker 仍在执行时，由只读协调器检查有界状态；`-control-interval` 调整间隔，`-no-control` 关闭该模型调用。协调器只可以向当前步骤发送 nudge/cancel。

消息持久化并去重，状态区分 queued（未投递）、staged（已写入恢复检查点）、applied（执行者明确确认已纳入计划/动作）。暂存和投递标记在同一 SQLite 事务提交；暂存不等于应用。Worker 启动、下一次工具调用前或收尾边界读取尚未应用的指令；不再按“最近四条”裁掉未应用消息。超过一页时通过 read_controls 继续读取；ack_controls 要求携带指令 ID 和更新后的检查点，先保存更新计划再确认应用。步骤完成事务会拒绝仍有未应用消息的意图；已完成意图拒绝新指令，过期的协调结果不会取消其他 Worker。自定义 Board 若支持消息，必须实现事务暂存及显式应用接口。确认应用是执行者的结构化声明，不代表程序能证明语义正确。cancel 是协作式停止，不因策略改变强行打断正在执行的写操作。若调用本身不返回，依靠 Supervisor 超时处理。取消指令不能保证撤回已发生的外部效果。

## 分层记忆与盲点复核

模型提示仅携带目标、最新反馈、相关事实、近期步骤与检查点的有界视图。完整记录继续保存在 SQLite。Planner 与 Worker 可用只读 `recall_history` 查询历史事实和步骤；关键目标始终保留。

任务连续两次验收失败后，自动进行独立盲点复核，识别未经验证的假设和缺失条件。建议以低置信度 review_hint 保存，不直接当成事实或修改完成状态。同一反馈不会重复触发相同复核。验收仍以实际检查为准。

## HTTP 提交契约

参考 `examples/task-http.json`。仅当平台支持以下契约时，才使用内置 HTTP 适配器：

1. 接受 `Idempotency-Key` 请求头，保证同一键重放不会重复产生业务效果。
2. POST JSON 接受 payload_field 指定的内容字段，以及 idempotency_key、sha256；fields 可附加任务标识等字符串字段。
3. 有同源查询接口，lookup_url 中 `{key}` 替换为幂等键。不存在时返回 HTTP 404。
4. 查询 JSON 提供可核对的业务成功字段、幂等键和原始内容 SHA256。字段支持点分路径；success_value 默认 true，可指定其他 JSON 标量（例如 200 或 "accepted"）。

例如：

```json
{"result":{"accepted":true,"idempotency_key":"...","sha256":"..."}}
```

Token 从 token_env 指定的运行时环境变量读取，不放进任务。默认使用 Authorization: Bearer；token_header 可指定 BENCHMARK_TOKEN / X-API-Key 等自定义请求头，token_prefix 可指定前缀。幂等键由不可变任务身份和已验收内容摘要生成。HTTP 200 不等于业务完成；业务状态、身份和摘要均匹配才进入 done。

第一次提交前持久化内容快照与预期回执。POST 返回错误后再次运行/自动重试时，先查询；服务端已保存则不再次 POST。若查询 404，只有依靠平台承诺的幂等契约才能安全重放相同键。服务端没有这一契约时，不能简单设置 idempotent=true 来获得幂等性，应实现专用 Submitter。平台不回显摘要、使用不同的认证方式或请求结构时，也需要专用适配器。

当前使用本地模拟平台验证了上述行为，没有对接任何实际业务提交平台。第三方平台的最终字段和成功语义必须通过其 API 文档确定。

## 提交状态与恢复标记

`State.Phase` 表示本次要执行的动作，传给 Agent 的 phase 参数与它一致。首次提交前先保存 `submission_started=true`，仍以 submit 执行；若中断，下一次加载状态时选择 reconcile。确认交付后清除该标记。旧版已保存的 reconcile 状态仍可恢复。即使进程在真正发请求之前退出，也应保守地先核对，不能删掉提交前的持久化保护。

只有明确实现 `submit.RetrySafe` 并返回 true 的适配器，才参与自动提交重试。新适配器默认不自动重试；仍须遵守 Submitter 的幂等与可核对契约，Verify 对“结果未知”必须报错，不能伪装成确定不存在。

旧 Executor.RunPhase、ToolProvider.RunPhase 及重复阶段提示已移除，生产执行应通过 Workflow，而非旧模型阶段包装入口。

旧版 delivered=1 会保守地视为尚未明确应用，恢复时可能再次提示；不会因此直接重放工具。确认应用时必须保存包含纠偏的最新计划检查点。

## TSecBench 评测接入

TSecBench 与上面的通用 HTTP 提交契约**不是一回事**，因此走独立的 `tsecbench` 包，不经过 `delivery.http`：

| 维度 | 通用 HTTP 交付 | TSecBench |
|---|---|---|
| 单位 | 一个任务一份产物 | 一个任务 N 道题，每道题多个 flag |
| 提交物 | 文件字节流 | flag 字符串 |
| 生命周期 | 一次性 POST | start → 解题 → submit → close（必须释放） |
| 幂等 | `Idempotency-Key` + 查询回执 | 平台自带 `duplicate` 幂等，按 `unique_code` + flag 索引 |
| 并发约束 | 无 | 同时最多 3 道题启动 |

接口共 5 个，路径前缀 `/openapi/v1/challenges`，鉴权头 `BENCHMARK_TOKEN`。

**错误码处理**：

- `503 resource_unavailable`：靶场资源无响应，客户端指数退避重试（默认 4 次）。
- `404 task_not_found` / `challenge_not_found`、`409 invalid_state`：确定性失败，不重试。
- `409 duplicate`：同一 flag 已计分，不是错误。
- `422`：框架级参数校验失败（如 flag 长度不在 1–4096），与业务错误格式不同；客户端在发请求前就本地拒绝越界 flag。

**容器释放**是这里最关键的约束。平台只允许 3 个容器同时存在，因此 `solveOne` 用 `defer` 保证任意路径（解题失败、ctx 取消、panic）都会调用 `close`，且使用 `context.WithoutCancel` 让释放请求不受取消影响。

**地址不缓存**：`container_addr` 只在该题 `start` 与 `close` 之间有效，`close` 后同一地址可能分配给其他题，所以每道题都重新 `start` 取地址。

**对账**：每道题提交后重新 `GET /challenges`，以平台的 `correct_flag_count` / `is_completed` 为准；本地计数与平台取较大值，防止列表短暂滞后覆盖刚成功的提交。
