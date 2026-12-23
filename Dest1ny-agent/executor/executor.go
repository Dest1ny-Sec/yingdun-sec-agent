// Package executor drives the LLM + tool loop with the norma SDK. It is the
// bridge between destiny-agent's framework (task engine, board, scheduler) and
// norma's production-grade agent core: tool calling, streaming, token
// accounting, compaction and permission modes come from
// norma — no reimplementation.
//
// The M1/M4 hand-rolled llm/ and tools/ packages were a hermetic scaffold;
// executor replaces their execution half with the real thing, keeping the
// framework half (core/scheduler/planner/worker/verifier/submit/observer).
package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/destiny/destiny-agent/knowledge"
	"github.com/destiny/destiny-agent/memory"
	"github.com/destiny/destiny-agent/runner"
	"github.com/destiny/destiny-agent/supervisor"
	"strings"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/compaction"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	"github.com/Autumn-27/norma/tool"

	"github.com/destiny/destiny-agent/core"
	"github.com/destiny/destiny-agent/worker"
)

// Config configures the executor's LLM backend and run shape.
type Config struct {
	BashEnv     []string
	Policy      supervisor.Policy
	MemoryBoard core.Board
	Provider    llm.Provider
	// WorkDir is the working directory, not a security sandbox.
	WorkDir string
	// Pentest enables the report_finding tool: the agent records
	// vulnerabilities (evidence + impact + reproduction) instead of flags.
	Pentest bool
	// Tools is the tool set to expose. nil = DefaultTools (includes bash).
	Tools []tool.CoreTool
	// MaxTurns bounds the tool-loop iterations per execution (0 = SDK default).
	MaxTurns int
	Adaptive bool
	// ContextWindow is the model context window in tokens for compaction.
	ContextWindow int
	// MaxTokens is the per-model-turn output cap.
	MaxTokens int
}

// FileTools returns the non-shell tool set (read/write/edit/multiedit/ls/
// glob/grep). It is used on platforms where spawning a shell subprocess is
// unsafe (macOS fork-with-objc-runtime crash) and is a sound default for
// tasks that never need a shell.
func FileTools() []tool.CoreTool {
	return []tool.CoreTool{
		tool.NewRead(), tool.NewWrite(), tool.NewEdit(), tool.NewMultiEdit(),
		tool.NewLS(), tool.NewGlob(), tool.NewGrep(),
	}
}

// AllTools returns norma's full default tool set (file tools + bash + sleep).
func AllTools() []tool.CoreTool { return tool.DefaultTools() }

// Executor runs one intent's exploration to a conclusion using norma's
// agentcore. It satisfies worker.Executor.
type Executor struct {
	cfg Config
}

// New builds an Executor from an llm.Provider and derived settings.
func New(cfg Config) *Executor {
	if cfg.ContextWindow <= 0 {
		cfg.ContextWindow = 128_000
	}
	if cfg.MaxTokens <= 0 {
		cfg.MaxTokens = 8192
	}
	if cfg.Tools == nil {
		cfg.Tools = AllTools()
	}
	return &Executor{cfg: cfg}
}

// Execute runs the tool loop for one intent and returns its conclusion. The
// board is read to render context, but the executor itself does not mutate
// the board (claim/conclude are the worker's job).
func (e *Executor) Execute(ctx context.Context, intent core.Intent, board core.Board) (worker.Conclusion, error) {
	var result worker.Conclusion
	policy := e.cfg.Policy
	policy.OnEvent = func(kind string) { record(board, context.WithoutCancel(ctx), kind, intent.ID, "worker") }
	err := supervisor.Retry(ctx, policy, func(attempt context.Context) error {
		hooks := newActivity(board, intent.ID, e.cfg.Tools)
		values := make(chan worker.Conclusion, 1)
		err := supervisor.Watch(attempt, policy, func(run context.Context, pulse func()) error {
			hooks.pulse = pulse
			value, err := e.executeOnce(run, intent, board, hooks)
			values <- value
			return err
		})
		select {
		case value := <-values:
			result = value
		default:
		}
		if errors.Is(hooks.failure(), core.ErrControlCancelled) {
			return core.ErrControlCancelled
		}
		if hooks.pendingWrites() {
			return fmt.Errorf("%w: intent %s", ErrActionUncertain, intent.ID)
		}
		if err != nil && hooks.hasWrites() {
			return &noReplayError{err}
		}
		return err
	})
	return result, err
}
func (e *Executor) executeOnce(ctx context.Context, intent core.Intent, board core.Board, hooks *activity) (worker.Conclusion, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	hooks.cancelRun = cancel
	system := []string{
		"你是自主任务执行引擎。在授权范围内自主规划、用工具执行、产出结果。" +
			"输出全部用中文（技术术语可保留英文缩写）。完成后在最终文本里给出结论。",
	}

	g, err := board.Graph(ctx)
	if err != nil {
		return worker.Conclusion{}, err
	}
	input := renderIntentPrompt(intent, memory.View(g, intent.Description, 24))
	contract, _ := json.Marshal(struct{ Requires, Acceptance []string }{intent.Requires, intent.Acceptance})
	input += "\n步骤合同：" + string(contract)
	needed := map[string]bool{}
	for _, id := range intent.FromFacts {
		needed[id] = true
	}
	for _, f := range g.Facts {
		if needed[f.ID] {
			desc := []rune(f.Description)
			if len(desc) > 2000 {
				desc = desc[:2000]
			}
			input += "\n前置事实 " + f.ID + ": " + string(desc) + "（完整内容可按ID召回）"
		}
	}
	// One checkpoint source; unapplied controls are restored from their durable inbox, not a last-N history slice.
	for _, cp := range g.Checkpoints {
		if cp.Phase == "intent:"+intent.ID {
			input += "\n恢复检查点：" + string(cp.Payload)
		}
	}
	updates, err := hooks.mail(ctx)
	if err != nil {
		return worker.Conclusion{}, err
	}
	input += updates

	input += "\n用save_checkpoint保存中间进度。最终只返回JSON：{status: done|continue|blocked, checkpoint: 具体进度与下一步, result: 已确认结论, feedback: 阻塞原因}。未发现某问题也可以是有效结论。不得最终提交。"
	tools := append([]tool.CoreTool{}, e.cfg.Tools...)
	tools = append(tools, checkpointTool(board, intent.ID), recallTool(board))
	if e.cfg.Pentest {
		tools = append(tools, findingTool(board), knowledgeTool())
	}
	tools = append(tools, controlTools(board, intent.ID)...)

	session := agentcore.NewSession(agentcore.Options{
		Provider:               e.cfg.Provider,
		Hooks:                  hooks,
		SystemPrompt:           system,
		Tools:                  tools,
		WorkingDir:             e.cfg.WorkDir,
		BashEnv:                e.cfg.BashEnv,
		PermissionMode:         permission.ModeBypass,
		MaxTurns:               e.cfg.MaxTurns,
		Settlement:             e.settlement(),
		MaxTokens:              e.cfg.MaxTokens,
		Compaction:             &compaction.Config{ContextWindow: e.cfg.ContextWindow},
		NonStreaming:           true,
		DisableBackgroundTasks: true,
	})
	defer session.Close()

	var final string
	for ev, err := range session.Prompt(ctx, input) {
		hooks.beat()
		if err != nil {
			return worker.Conclusion{}, err
		}
		if ev.Kind == harness.KindResult && ev.Terminal != nil {
			if ev.Terminal.Err != nil {
				return worker.Conclusion{}, ev.Terminal.Err
			}
			if e.cfg.Adaptive && ev.Terminal.Reason == harness.ReasonMaxTurns {
				if err := hooks.failure(); err != nil {
					return worker.Conclusion{}, err
				}
				if hooks.pendingWrites() {
					return worker.Conclusion{}, core.ErrActionUncertain
				}
				if ev.Terminal.Text != "" {
					if err := board.SetCheckpoint(ctx, "intent:"+intent.ID, []byte(ev.Terminal.Text)); err != nil {
						return worker.Conclusion{}, err
					}
				}
				return worker.Conclusion{}, worker.ErrContinue
			}
			if ev.Terminal.Reason != harness.ReasonCompleted {
				return worker.Conclusion{}, fmt.Errorf("worker interrupted: %s", ev.Terminal.Reason)
			}
			final = ev.Terminal.Text
		}
	}
	if err := hooks.failure(); err != nil {
		return worker.Conclusion{}, err
	}
	final = strings.TrimSpace(final)
	out, err := runner.ParseOutcome(final)
	if err != nil {
		return worker.Conclusion{}, err
	}
	if out.Checkpoint != "" {
		b, _ := json.Marshal(out)
		if err := board.SetCheckpoint(ctx, "intent:"+intent.ID, b); err != nil {
			return worker.Conclusion{}, err
		}
	}
	switch out.Status {
	case "done":
		if b, ok := board.(controlStore); ok {
			pending, err := b.UnappliedControls(ctx, intent.ID)
			if err != nil {
				return worker.Conclusion{}, err
			}
			if len(pending) > 0 {
				return worker.Conclusion{}, worker.ErrContinue
			}
		}
		if strings.TrimSpace(out.Result) == "" {
			return worker.Conclusion{}, errors.New("empty worker result")
		}
		return worker.Conclusion{Text: out.Result}, nil
	case "continue":
		if strings.TrimSpace(out.Checkpoint) == "" {
			return worker.Conclusion{}, errors.New("continue requires a persistent checkpoint")
		}
		return worker.Conclusion{}, worker.ErrContinue
	case "blocked":
		if e.cfg.Adaptive {
			if strings.TrimSpace(out.Feedback) == "" {
				return worker.Conclusion{}, errors.New("blocked requires a reason")
			}
			_, err := board.CreateFact(ctx, core.Fact{Source: "worker_blocked", Kind: "failed_hypothesis", Description: intent.Description + ": " + out.Feedback})
			return worker.Conclusion{DeadEnd: true}, err
		}
		return worker.Conclusion{}, fmt.Errorf("worker blocked: %s", out.Feedback)
	default:
		return worker.Conclusion{}, fmt.Errorf("invalid worker status %q", out.Status)
	}

}

func renderIntentPrompt(intent core.Intent, g core.Graph) string {
	var b strings.Builder
	b.WriteString("当前任务意图：")
	b.WriteString(intent.Description)
	b.WriteString("\n\n")
	if len(g.Facts) > 0 {
		b.WriteString("已知事实：\n")
		for _, f := range g.Facts {
			b.WriteString("- ")
			b.WriteString(f.Description)
			b.WriteString("\n")
		}
	}

	b.WriteString("\n请用工具执行这个意图，完成后给出结论。")
	return b.String()
}

func checkpointTool(board core.Board, id string) tool.CoreTool {
	return tool.Build(tool.Spec{Name: "save_checkpoint", Description: "Persist completed actions, evidence paths and next step before risky or long operations.", Schema: map[string]any{"type": "object", "properties": map[string]any{"checkpoint": map[string]any{"type": "string"}}, "required": []string{"checkpoint"}}, Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
		return permission.Allowed()
	}, Run: func(ctx context.Context, in json.RawMessage, _ *tool.ToolContext) (tool.Result, error) {
		var p struct {
			Checkpoint string `json:"checkpoint"`
		}
		if err := json.Unmarshal(in, &p); err != nil {
			return tool.Result{}, err
		}
		if p.Checkpoint == "" {
			return tool.Errorf("checkpoint is empty"), nil
		}
		if err := board.SetCheckpoint(ctx, "intent:"+id, in); err != nil {
			return tool.Result{}, err
		}
		return tool.Text("checkpoint saved"), nil
	}})
}

func recallTool(board core.Board) tool.CoreTool {
	return tool.Build(tool.Spec{Name: "recall_history", Description: "Search durable facts by query; returns full matching facts without loading the entire history.", Schema: map[string]any{"type": "object", "properties": map[string]any{"query": map[string]any{"type": "string"}}, "required": []string{"query"}}, ReadOnly: func(json.RawMessage) bool { return true }, Concurrent: func(json.RawMessage) bool { return true }, Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
		return permission.Allowed()
	}, Run: func(ctx context.Context, in json.RawMessage, _ *tool.ToolContext) (tool.Result, error) {
		var p struct {
			Query string `json:"query"`
		}
		if err := json.Unmarshal(in, &p); err != nil {
			return tool.Result{}, err
		}
		g, err := board.Graph(ctx)
		if err != nil {
			return tool.Result{}, err
		}
		b, _ := json.Marshal(struct {
			Facts []core.Fact
			Steps []core.Intent
		}{memory.Search(g, p.Query, 12), memory.Steps(g, p.Query, 8)})
		return tool.Text(string(b)), nil
	}})
}

func (e *Executor) settlement() *harness.Settlement {
	if !e.cfg.Adaptive {
		return nil
	}
	return &harness.Settlement{MaxTurns: 2, DisabledTools: []string{"Bash", "Write", "Edit", "MultiEdit"}, Prompt: "这是一个执行片段的检查点，不是任务终止。停止新的目标操作，用save_checkpoint保存实际观测、失败路线、未验证假设、正在运行或结果未知的操作和下一步；仅凭实际结果陈述，不把活动当作进展。最后返回JSON {status:continue,checkpoint:具体进度,result:已确认事实,feedback:阻塞原因}。"}
}

// findingTool lets a worker record a vulnerability. It is only registered in
// pentest mode: a CTF run submits a flag, an assessment records findings.
//
// The schema forces the three things the SRC gate needs to distinguish a real
// vulnerability from a phenomenon: what was observed (evidence), what an
// attacker gains (impact), and how to reproduce it. A record missing those is
// rejected at the gate, so asking for them here saves a wasted cycle.
func findingTool(board core.Board) tool.CoreTool {
	return tool.Build(tool.Spec{
		Name: "report_finding",
		Description: "记录一个漏洞发现。必须能展示实际攻击结果（读到数据/绕过认证/执行代码）。" +
			"只有现象（如响应头、版本号、CORS、端点存在）不要调用本工具，改记 write_fact。",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"title":          map[string]any{"type": "string", "description": "漏洞标题"},
				"severity":       map[string]any{"type": "string", "enum": []string{"critical", "high", "medium", "low", "info"}},
				"target":         map[string]any{"type": "string", "description": "受影响的目标 URL/主机"},
				"category":       map[string]any{"type": "string", "description": "分类：sqli/idor/ssrf/rce/xss/upload/authz/deserialization/..."},
				"evidence":       map[string]any{"type": "string", "description": "实际请求与响应（含关键回显）"},
				"impact":         map[string]any{"type": "string", "description": "攻击者实际获得了什么"},
				"reproduction":   map[string]any{"type": "string", "description": "编号的复现步骤（curl 命令 + 预期结果）"},
				"recommendation": map[string]any{"type": "string", "description": "修复建议"},
			},
			"required": []string{"title", "severity", "target", "evidence", "impact", "reproduction"},
		},
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: func(ctx context.Context, in json.RawMessage, _ *tool.ToolContext) (tool.Result, error) {
			var p struct {
				Title          string `json:"title"`
				Severity       string `json:"severity"`
				Target         string `json:"target"`
				Category       string `json:"category"`
				Evidence       string `json:"evidence"`
				Impact         string `json:"impact"`
				Reproduction   string `json:"reproduction"`
				Recommendation string `json:"recommendation"`
			}
			if err := json.Unmarshal(in, &p); err != nil {
				return tool.Result{}, err
			}
			if strings.TrimSpace(p.Evidence) == "" || strings.TrimSpace(p.Impact) == "" || strings.TrimSpace(p.Reproduction) == "" {
				return tool.Errorf("evidence, impact and reproduction are all required: a finding without them is a phenomenon"), nil
			}
			id, err := board.(interface {
				CreateFinding(context.Context, core.Finding) (string, error)
			}).CreateFinding(ctx, core.Finding{
				Title: p.Title, Severity: core.NormalizeSeverity(p.Severity), Target: p.Target,
				Category: p.Category, Evidence: p.Evidence, Impact: p.Impact,
				Reproduction: p.Reproduction, Fix: p.Recommendation, Confidence: 0.7,
			})
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Text("finding recorded as pending; it will be adjudicated by the SRC gate. id=" + id), nil
		},
	})
}

// knowledgeTool exposes the embedded SRC playbook on demand.
//
// The playbook is ~930KB; injecting it into every prompt would blow the
// context window. Instead the agent pulls the quick-reference card when it
// changes direction, searches for a technique by keyword, or reads one full
// manual. This keeps the technique library available without paying for it on
// every turn.
func knowledgeTool() tool.CoreTool {
	return tool.Build(tool.Spec{
		Name: "recall_knowledge",
		Description: "查阅 SRC 实战打法库（56 篇技术手册 + payload 弹药库）。" +
			"用 query 按关键词搜索，用 doc 读整篇，用 card=true 读速查卡。换方向前先读速查卡。",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{"type": "string", "description": "关键词，如 ssrf、jwt、waf bypass"},
				"doc":   map[string]any{"type": "string", "description": "手册名，如 ssrf-test、idor-test；不带 .md"},
				"card":  map[string]any{"type": "boolean", "description": "true 返回速查卡全文"},
			},
		},
		ReadOnly:   func(json.RawMessage) bool { return true },
		Concurrent: func(json.RawMessage) bool { return true },
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: func(_ context.Context, in json.RawMessage, _ *tool.ToolContext) (tool.Result, error) {
			var p struct {
				Query string `json:"query"`
				Doc   string `json:"doc"`
				Card  bool   `json:"card"`
			}
			if err := json.Unmarshal(in, &p); err != nil {
				return tool.Result{}, err
			}
			switch {
			case p.Card:
				return tool.Text(knowledge.QuickCard()), nil
			case p.Doc != "":
				d, ok := knowledge.Get(p.Doc)
				if !ok {
					return tool.Errorf("no such doc " + p.Doc + "; use query to search, or card=true for the quick reference"), nil
				}
				return tool.Text(d.Content), nil
			case p.Query != "":
				terms := strings.Fields(p.Query)
				hits := knowledge.Search(terms, 5)
				if len(hits) == 0 {
					return tool.Text("（没有匹配的手册，换关键词，或 card=true 看速查卡路由）"), nil
				}
				var b strings.Builder
				for _, d := range hits {
					b.WriteString("### " + d.Name + " — " + d.Title + "\n")
					b.WriteString(clipText(d.Content, 1200))
					b.WriteString("\n\n")
				}
				return tool.Text(b.String()), nil
			default:
				return tool.Text(indexSummary()), nil
			}
		},
	})
}

// indexSummary lists every available manual, grouped by name, so the agent can
// discover what exists before searching.
func indexSummary() string {
	var b strings.Builder
	b.WriteString("可用手册：\n")
	for _, d := range knowledge.Index() {
		b.WriteString("- " + d.Name + " — " + d.Title + "\n")
	}
	b.WriteString("\n用 recall_knowledge(doc=\"名字\") 读整篇，query=\"关键词\" 搜索，card=true 读速查卡。")
	return b.String()
}

func clipText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "\n…[已截断，用 doc 读全文]"
}
