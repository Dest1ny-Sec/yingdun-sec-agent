# TSecBench 蒸馏冲榜实施计划

> 状态：M1 已完成（2026-11-22）
> 日期：2026-11-22
> 决策依据：隐盾(board/scheduler/verifier 源码) × Pojun(core/runner 已完成的引擎) × TSecBench 榜首公开复盘

> **进度**：M1 ✅ / M2 ✅ / M3 ✅ / M4 ✅ / M5 ✅ 提交闭环+Observer+真实LLM。`Dest1ny-agent/` 独立 module，10 包全绿。

## 0. 一句话目标

把「隐盾的黑板 + 调度 + 机械验收」蒸馏成一个**纯 Go 单二进制、无头、命令行走单任务**的
CTF 解题 Agent，砍掉三进程 / Vue 前端 / SRC 挖洞判定，叠一层 **串行优先 + Sidecar Observer** 的
解题策略，最终接入 TSecBench 冲榜（考：解题数、token 消耗、时间）。

---

## 1. 结论先行（三个已拍板的决策）

| 决策 | 结论 | 理由 |
|---|---|---|
| 主干策略 | **串行优先 + Sidecar Observer** | TSecBench 是 CTF 解题（有相对固定解），榜首 Heimdall 用串行押注 20 块拿第一；黑板并行是真实 src「多方向出洞」场景，会吃 token 分 |
| 实现语言 | **全 Go 重写** | 删 Python `agents/`，单二进制、复用 Pojun 已完成的 `core/`+`runner/`+`norma`(Go)，部署最简 |
| 交付形态 | 无头 engine，**无 UI** | 冲榜不看界面，逻辑越纯越好、越省 token 越好 |

---

## 2. 现状盘点（已核实源码，非推测）

### 2.1 隐盾可蒸馏的资产（`agents/core/`）

| 文件 | 机制 | 蒸馏去向 |
|---|---|---|
| `run_manager.py` | stigmergy 调度循环：seed origin/goal → dispatch worker → reap → reason → converge | `scheduler/` |
| `board.py` | 黑板 HTTP 客户端（facts/intents/hints 三表，claim 返回 200/409） | `core/blackboard.go`（改本地 SQLite） |
| `worker.py` | claim → 工具循环 → conclude/fail，取消时 shield release | `worker/` |
| `reason.py` | 增量规划（`known_fact_ids` 只发新增事实）+ 空板 bootstrap | `planner/` |
| `verifier.py` | 机械重放（`_replay` 重跑 PoC 判稳定性）+ LLM 判定 | `verifier/`（**只留 `_replay` 骨架**） |
| `agent.py` | 工具循环 + 滑窗压缩(`_compact_messages`) + ReAct 反思 + 图摘要 | `worker/` |

### 2.2 隐盾必须砍掉的（平台耦合 + SRC 专属）

- `frontend/`（Vue3 + dist）、`internal/handler/`（除 board/run 外）、`internal/middleware/`、`internal/stream/`
- `internal/toolbelt/` 的 graceful/cooldown/ai（保留 http/recon/custom）
- `verifier.py` 里的 `_REJECT_HINTS` / `_EXPLOIT_MARKERS` / `VERIFY_PROMPT`（整段 SRC 漏洞判定）
- `reason.py` / `run_manager.py` 里的 `noop` 收敛、`MAX_REASON_ROUNDS`、按意图描述完全相同去重
- `internal/agent/` 三进程 token 鉴权桥接、`assets/`(截图 gif)、`docs/`(宣传文档)

### 2.3 Pojun 已完成的资产（`Pojun-main`，11/22 新建）

- `core/task.go` — 无头任务生命周期：`Task{AObjective,Acceptance,Submission}` + `Engine{execute→verify→submit→reconcile}` 状态机 + 原子落盘 + 崩溃后 reconcile 不盲目重放。**已 80% 可复用**。
- `runner/agent.go` — 适配 `norma` harness，四阶段职责提示词 + JSON outcome 解析。
- `examples/task.json` — 通用任务样例（冒泡排序 → delivery.txt，带 acceptance + submission）。
- 测试已覆盖：reject-修正-提交、中断提交 reconcile、任务 mismatch 拒绝。

---

## 3. 目标架构

```
destiny-agent/                    ← yingdun-sec-agent 改造后的形态
├── cmd/destiny-agent/ main.go    ← 唯一入口：读 task.json → 跑 → 出 result + receipt
├── core/                         ← 从 Pojun core/ 精化（通用化，去 benchmark 专属）
│   ├── task.go      Task / Acceptance / Submission / State / Outcome
│   ├── engine.go    生命周期状态机 + 原子落盘 + reconcile + 单进程 owner 锁
│   └── blackboard.go  本地 SQLite 黑板：facts / intents / steps / artifacts / checkpoints
├── scheduler/        ← 蒸馏 run_manager：claim/release/conclude 语义（Go）
├── planner/          ← 蒸馏 reason.py：增量规划 + bootstrap（Go）
├── worker/           ← 蒸馏 worker.py + agent.py：认领→工具循环→收敛（Go）
├── verifier/         ← 蒸馏 verifier._replay 机械重放 + 读 acceptance 判定（Go）
├── observer/         ← 新增：Sidecar，产出 CONFIRMED/LOCK/ANGLES/FORBID map
├── mcp/              ← 隐盾 MCP 客户端，改从 config.yaml 加载 server 列表
├── submit/           ← 新增：提交回执核验 + 防重复提交
└── config/           ← config.yaml（LLM + MCP + 预算 + 策略开关，无 Web 后台）
```

**核心数据流（串行优先）：**

```
task.json ──► Engine
              ├─ blackboard: seed origin/goal
              ├─ loop(单 worker, 非并行):
              │    planner(增量) ──► 1 个 intent ──► worker(工具循环) ──► conclude
              │    observer(每圈) 产 CONFIRMED/LOCK/ANGLES map ──► 注入下一圈 prompt
              │    卡死/no-info≥2 ──► ReAct 反思换角度 / 冷却重试
              └─ verifier: 机械重放 acceptance ──► submit ──► 核验回执 ──► done
```

---

## 4. 关键设计决策（相对隐盾的「改与不改」）

### 4.1 黑板：去 HTTP，落 SQLite

- 隐盾 `board.py` 是 httpx 客户端调 Go 后端 `13343`。冲榜不需要这个后端，**黑板直接在本进程内用 `modernc.org/sqlite`**（隐盾 Go 端已有，零 cgo）。
- 表：`facts`(kind=info/hint/checkpoint, confidence, source) / `intents`(status=open/claimed/concluded/failed) / `artifacts`(path, digest) / `checkpoints`(phase, payload)。
- **连续性关键**：不只存「做完后的结论」，还要存「没做完时停在哪」——`checkpoints` 表记录 phase + 已认领 intent + 证据路径，进程崩溃/换 worker 后 Engine 从 checkpoints 恢复。

### 4.2 调度：保留 claim 语义，但**默认串行**

- 保留 `claim_intent → 200/409` 的 CAS 语义（防重复认领），保留 worker 取消时 `shield release`（防孤儿 intent）。
- **`MAX_WORKERS` 默认 = 1**（串行押注省 token），并行能力保留为 config 开关，冲榜时关闭。

### 4.3 规划：保留增量，删 noop

- 保留 `known_fact_ids`（只发新增事实 + 注入当前计划摘要），避免每圈重新理解整个任务。
- **删 `noop` 收敛**、删 `MAX_REASON_ROUNDS` 硬上限——改成「Observer 判定 LOCK 才收敛」，空板时强制 bootstrap recon（保留）。

### 4.4 验收器：只留机械重放，替换 SRC 规则

- **删** `_REJECT_HINTS` / `_EXPLOIT_MARKERS` / `VERIFY_PROMPT`（整段 SRC 漏洞判定）。
- **留** `_replay`（重跑 PoC 判 (status,body) 稳定性）作为「机械复核」骨架。
- 判定规则改为读 `task.json` 的 `acceptance[]`，逐项由 verify 阶段的 Agent 用工具核对真实产物（文件/测试/接口），不因执行者声称成功就放行。

### 4.5 新增 Observer（隐盾没有，需自己补）

- 蒸馏 Heimdall 的 Sidecar Observer：不执行攻击，只读盘 + 思考，每圈产出短 map：

```
<observer-map>
CONFIRMED: - 试了什么 → 结果
LOCK:     - 在考什么 | 难在哪 | flag 大概率在哪
ANGLES:   - 仍合理的待试方向（有序，爆破类后置）
FORBID:   - 低价值磨功限制（避免 dirbust/jwt-brute 无脑磨）
</observer-map>
```

- Observer 只给 `read/write/grep/ls` 工具，不给 bash（防「观棋者自己上」）。

### 4.6 提交闭环（TSecBench 必须自己补，隐盾没有）

- **自动提交**：engine `submit` 阶段按 `task.submission` 指定方式提交。
- **回执核验**：提交后必须取得远端回执或目标文件校验摘要才置 `done`，核不到回 `continue` 进 reconcile。
- **防重复**：submit 前先 `reconcile`（查提交目的地 + 本地提交记录），确认已提交则直接返回 receipt，禁止盲目重放。Pojun 的 `core/task.go` 已实现此状态机，直接继承。

### 4.7 明确不继承（写死，避免回潮）

| 隐盾机制 | 处置 |
|---|---|
| `noop` + 最大轮数直接结束 | 删，改 Observer LOCK 收敛 |
| 按意图描述完全相同去重 | 删，改语义去重 / 由 Observer 台账防重 |
| 历史压缩成一行「工具成功/失败」 | 改，保留关键参数与产物引用 |
| 根据「没发现漏洞」文字判失败 | 删，改 acceptance 客观判定 |
| 固定漏洞报告 / 界面 / 三进程 | 全删 |

---

## 5. 里程碑（可连续验收，非一次性大改）

> 每步一个 `go test ./...` + 一条端到端命令可验收，**不跳步**。

### M1 — 骨架跑通（复用 Pojun）✅ 已完成
- ✅ 从 Pojun 迁 `core/task.go` + `core/task_test.go`（**零外部依赖**，直接可用）。
- ✅ 新建独立子 module `Dest1ny-agent/`（`module github.com/dhunter/destiny-agent`），与隐盾 `dhunter/dhunter` 代码物理隔离——**关键决策**：不覆盖根 go.mod，避免破坏隐盾现有可编译状态。
- ✅ `runner/`：定义 `Provider` 接口 + `ScriptProvider`（脚本化 phase 结局，**不引 norma**，去 Pojun fork 耦合；真实 LLM 留到 M2 后接）。
- ✅ `cmd/destiny-agent/main.go`：读 task.json + 可选 script.json，跑全链路，打印 result/receipt。
- ✅ `examples/task.json` + `script.json` + `README.md`。
- 验收通过：`go build ./...`、`go vet ./...`、`go test ./...`（core/runner 全绿）；
  端到端 `execute→verify→submit→done` 跑通，重复运行幂等（不重做），state.json 带 task_hash 落盘。
- 落地的目录：`Dest1ny-agent/{core,runner,cmd/destiny-agent,examples}/`。

### M2 — 黑板落 Go（SQLite）✅ 已完成
- ✅ `core/blackboard.go`：`Fact`(kind+confidence, append-only) + `Intent`(open/claimed/concluded/failed 生命周期) + `Checkpoint`(phase+payload) + `Graph` 紧凑快照；`Board` 接口。
- ✅ `core/blackboard_sqlite.go`：本地 `modernc.org/sqlite` 实现，**零 cgo**，`MaxOpenConns(1)` + CAS UPDATE 保证并发安全。
- ✅ 复刻隐盾 CAS 语义：`Claim` 用 `UPDATE ... WHERE status='open' AND worker=''`，RowsAffected==0 → `ErrIntentClaimed`（隐盾 HTTP 409）；`Conclude` 单事务「置 concluded+to_fact_id + 插 fact」原子；`Release` 防孤儿；`Fail` 记死胡同。
- ✅ 新增 `checkpoints` 表（隐盾没有的续跑层）：phase+payload+updated_at，进程重启后 GetCheckpoint 恢复「没做完停在哪」。
- ✅ 单测覆盖：claim 竞态 409、conclude 原子性、错 worker conclude 拒绝、孤儿 release 再认领、checkpoint 跨重开持久化、**20 worker 并发抢 20 intent 恰好一一认领（-race 通过）**。
- 依赖：`modernc.org/sqlite v1.28.0`（与隐盾同版本，go 1.26 工具链，Go 1.21+ 自动下载）。
- 验收通过：`go build`、`go vet`、`go test -race` 全绿。

### M3 — 调度 + 规划迁入 ✅ 已完成
- ✅ `scheduler/scheduler.go`：蒸馏隐盾 `run_manager.py` 的 stigmergy 循环（seed origin/goal → planner 拆 intent → worker 认领 → 收敛），**默认串行（MaxWorkers=1）+ MaxRounds 上限**；保留空板 bootstrap、noop 时非空板才收敛。
- ✅ `planner/planner.go`：`Planner` 接口 + `Incremental`（known_fact_ids 增量，只发新事实）+ `BootstrapIntent`（空板强制侦察）；**不含**隐盾 SRC 专属判定提示词（"depth over breadth"/漏洞评分），这些留在 benchmark 自己的 prompt，由调用方注入。
- ✅ `worker/worker.go`：claim(200/409) → `Executor.Execute` → conclude/fail；`defer Release` 保证 executor 出错/取消时 intent 交回 open 不孤儿（隐盾 shield+release 语义）。
- ✅ `Executor` 接口：把「LLM+工具循环」抽象成可注入 seam，M3 用脚本化 executor 验证调度语义，真实 LLM+MCP 工具循环留到 M4/M5 无缝替换。
- ✅ 单测：串行 3 步任务端到端（planner 拆 3 intent → worker 依次 conclude → 收敛）；空板 bootstrap；noop 后非空板收敛；死胡同 fail 不写 fact；取消传播；Incremental 第二轮只见新事实；worker claim/conclude/dead-end/executor-error-release/已认领跳过。
- 验收通过：`go build`、`go vet`、`go test -race` 全绿（5 包：core/planner/runner/scheduler/worker）。
- 说明：`go.mod` 现为 `go 1.26.0`（`modernc.org/sqlite v1.28.0` 的传递依赖 libc 拉到最新要求 go1.26，Go 1.21+ 工具链自动下载，Docker 用 go1.26 镜像即可）。

### M4 — 验收器替换 + 内嵌工具集 ✅ 已完成
- ✅ `tools/`：内嵌 Go 工具集（**通用最小集** `bash`/`http_request`/`read`/`write`/`grep`/`ls`），
  `Tool` 接口（Name/Description/ArgsSchema/Call）+ `Set` 注册 + `Default()`；`bash` 走 `os/exec`（30s 超时+输出截断），
  `http_request` 走 `net/http`（15s 超时+body 截断），文件工具带 **fsRoot 沙箱**（`resolvePath` 拒绝 `../` 与绝对路径逃逸）。
  **砍掉 MCP 协议层**（隐盾 MCP 是跨进程调渗透工具的产物，单二进制无头场景下只增负资产）。
- ✅ `verifier/`：`Validator` 接口 + `Mechanical` 默认核对器，支持 `file:<path>` / `contains:<path>:<sub>` / `http:<url>[:status]`
  三种客观核对原语，**fail-closed**（未知 criterion 报 "unverified" → 拒绝，绝不静默通过）。
  **删**隐盾 verifier.py 的整段 SRC 判定（`_REJECT_HINTS`/`_EXPLOIT_MARKERS`/`VERIFY_PROMPT`），只留「重查真实产物，不信自述」这一条思想。
- ✅ 端到端集成：真实 tools 写 `delivery.txt` → worker conclude → verifier 机械核对通过；错误 marker 被拒（验证明 non-rubber-stamp）。
- 验收通过：`go build`、`go vet`、`go test -race` 全绿（7 包：core/planner/runner/scheduler/tools/verifier/worker）。

### M5 — 提交闭环 + Sidecar Observer + 真实 LLM 接入 ✅ 已完成
- ✅ `submit/`：`Submitter` 接口 + `FileSubmitter`（原子写 + receipt=`file:<path>:<sha256>`，`Verify` 回读按摘要比对）。
  **补齐隐盾没有的通用提交回执**（隐盾的 submit 只是漏洞写回自己的 Go 后端，无 general 回执/防重）；
  `core.Engine` 的 `submit→reconcile` 状态机 + `submitted 必须带 receipt` + `submit 前先 reconcile` 提供了防重骨架。
- ✅ `observer/`：`Observer` 接口 + `Mechanical`（从黑板图投影 CONFIRMED/FORBID/ANGLES）+ `Map` 结构 + `Render`（生成 `<heimdall-map>` 注入块）
  + `ReadOnlyTools()`（只给 read/grep/ls，结构上禁止 bash/http/write——观察者只能看不能上）。Heimdall 的 Circle-of-Circles 外圈思想。
- ✅ `llm/`：真实 OpenAI 兼容 `Provider`（`net/http` 标准库，非流式 chat completions + tool calling），
  用**编译期断言** `var _ runner.Provider = (*Provider)(nil)` 保证无缝替换 M1 的 ScriptProvider；
  蒸馏隐盾 `openai_client.py` 的 chat/completions 协议 + tool_calls 结构。
- ✅ 端到端：mock OpenAI server 驱动 `core.Engine` 全生命周期（execute→verify→submit→reconcile→done），engine 零改动。
- 验收通过：`go build`、`go vet`、`go test -race` 全绿（**10 包**：core/llm/observer/planner/runner/scheduler/submit/tools/verifier/worker）。

### M6 — TSecBench 适配 + 冲榜调参
- 按官方接入格式（题目输入/答案提交）封装 adapter。
- 调 token 预算、串行开关、prompt 精简、FORBID 白名单。
- 验收：真跑一个 benchmark 样本题，记录解题数/token/时间三指标。

---

## 6. 文件清单（新增 / 迁移 / 删除）

**新增**
- `core/blackboard.go` + `_test.go`
- `scheduler/*.go`、`planner/*.go`、`worker/*.go`、`verifier/*.go`、`observer/*.go`、`submit/*.go`、`tools/*.go`、`llm/*.go`
- `config/config.yaml`、`cmd/destiny-agent/main.go`

**从 Pojun 迁移（改造）**
- `core/task.go`（通用化，保留 Task/Acceptance/Submission 模型）
- `runner/agent.go`（四阶段职责提示词，去 benchmark 专属措辞）

**删除（隐盾存量）✅ 已全部完成（2026-11-22）**
已删除：`agents/`（Python 全部）、`internal/`、`cmd/dhunter-*`、`frontend/`、`assets/`、
`scripts/`、`configs/`、`tools/`、根 `go.mod`+`go.sum`、`README.md`（隐盾宣传稿）、
`CHANGELOG.md`、`DHUNTER_NOTES.md`、`Dockerfile`、`docs/adr`、`docs/arch`、`.github/`。

保留：`Dest1ny-agent/`（冲榜 agent 全部代码）、`docs/TSecBench-蒸馏冲榜实施计划.md`、
`LICENSE`、`.git`，以及重写的根 `README.md` 与 `.gitignore`。

仓库现状：只剩冲榜 agent，可独立 `go build` / `go test`。

---

## 7. 风险与消解

| 风险 | 消解 |
|---|---|
| 全删 Python 后丢隐盾已验证的调度细节 | 逐文件迁移前先对 `agents/core/*_test.py` 做行为盘点，测试用例翻译成 Go 单测 |
| Observer 串行 vs 黑板并行取舍错误 | M6 用 benchmark 样本 A/B：串行(worker=1)+Observer vs 并行(worker=2)，量化解题数/token/时间再定 |
| token 超预算被判负 | 复用隐盾 `_compact_messages` 滑窗 + `_learn_knowledge` 跨题先验，M6 专门压 token |
| TSecBench 官方规则变动（Heimdall 曾被下架） | 冲榜前重读官方规则，尤其是「禁止按题型设不同 prompt / 禁止自写 poc」；把 for 通用的调度 agent 分发题型作为合规方案 |
| 单进程 owner 锁 + 崩溃恢复 | Engine 落盘用 `os.CreateTemp+Sync+Rename`（Pojun 已实现），绝不留半写 state |

---

## 8. 验收总标准（Definition of Done）

1. `go build ./...` 通过，产出**单静态二进制**，无 Python/Node 运行时依赖。
2. 一个 task.json 全链路 `execute→verify→submit→reconcile` 走通，中断可续、提交不重复。
3. 黑板/调度/验收三个模块各自有 Go 单测，覆盖隐盾原测试的行为等价（孤儿 intent、机械重放不成立驳回、增量规划只发新增）。
4. 无 UI、无 SRC 判定、无三进程；config.yaml 驱动 LLM/MCP/预算/策略。
5. M6 结束时产出一份 benchmark 指标表（解题数 / token / 时间），用于后续调参基线。
