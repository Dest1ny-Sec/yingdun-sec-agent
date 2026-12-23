# 隐盾安全 Agent

隐盾安全 Agent 是一个面向授权安全评估与 CTF 任务的长任务 Agent。它把规划、任务调度、共享黑板、工具执行、证据复核、报告生成和结果交付放在同一条可恢复链路中。

## 能力

- 授权安全评估：资产登记、低影响探测、风险验证、漏洞证据链和报告草稿。
- CTF 解题：独立任务目录、并发题目调度、flag 收集与提交回执。
- 长任务恢复：SQLite 状态、任务锁、检查点、失败恢复和幂等交付。
- 证据优先：没有真实执行回执的推测不会直接写成已确认漏洞。
- 隐盾风格控制台：概览、漏洞发现、已排除项、评估事实、报告和授权范围页面。

## 目录

核心 Agent 位于 [`Dest1ny-agent/`](Dest1ny-agent/)，是一个独立 Go module：

```text
Dest1ny-agent/
├── cmd/destiny-agent/   命令行入口
├── core/                任务、黑板、状态与恢复
├── planner/             增量规划与任务拆分
├── scheduler/           调度、认领、续跑与收敛
├── executor/            工具循环与能力调用
├── verifier/            证据复核和现象过滤
├── report/              Markdown 报告
├── server/static/       隐盾 Web 控制台
└── knowledge/           安全评估知识库
```

## 运行

需要 Go 1.26.3 或兼容版本。模型通过运行时环境变量接入 OpenAI 兼容 API：

```bash
cd Dest1ny-agent
export TS_LLM_BASE_URL=https://your-provider.example/v1
export TS_LLM_MODEL=your-model
export TS_LLM_KEY=your-key

go run ./cmd/destiny-agent \
  -task examples/pentest.json \
  -state ./run/state.json \
  -llm
```

启动隐盾 Web 控制台：

```bash
cd Dest1ny-agent
go run ./cmd/destiny-agent \
  -ui \
  -task examples/pentest.json \
  -state ./run/state.json
```

默认地址为 `http://127.0.0.1:8787`。

## 评估模式

将任务的 `mode` 设为 `pentest`，并在 `scope.targets` 中写明授权目标。Agent 会把发现分成事实、待复核项、已确认漏洞和已排除现象；报告只把经过证据复核的内容标记为确认结果。

## 测试

```bash
cd Dest1ny-agent
go test ./...
go vet ./...
```

运行时状态、SQLite 黑板、日志和交付产物均应放在任务目录中，不要把 API Key 写入任务文件或提交到 Git。

## 设计原则

隐盾只在明确授权范围内操作。任务是否继续由目标覆盖、剩余未知项和证据质量决定，不使用固定时间或固定工具次数作为完成条件。暂停、崩溃或模型暂时失败后，可以从最后一个持久化检查点恢复。
