package executor

import (
	"context"
	"fmt"
	"github.com/destiny/destiny-agent/supervisor"
	"strings"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/compaction"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/permission"
	"github.com/Autumn-27/norma/tool"

	"github.com/destiny/destiny-agent/runner"
)

// Compile-time assertion: ToolProvider plugs into runner.Provider, so the
// M1 ScriptProvider can be swapped for the norma-backed tool loop unchanged.
var _ runner.Provider = (*ToolProvider)(nil)

// ToolProvider implements runner.Provider by running the phase through
// norma's agentcore tool loop. Unlike a plain chat call, the model can call
// bash/read/write/grep/ls to actually do the work before answering.
type ToolProvider struct {
	*Executor
}

// NewToolProvider builds a ToolProvider over an Executor config.
func NewToolProvider(cfg Config) *ToolProvider {
	return &ToolProvider{Executor: New(cfg)}
}

// Complete runs one phase with the tool loop and returns the model's final
// text (which the runner parses as a core.Outcome).
func (t *ToolProvider) Complete(ctx context.Context, phase, system, user string) (string, error) {
	var text string
	fn := func(ctx context.Context) error {
		values := make(chan string, 1)
		err := supervisor.Watch(ctx, t.cfg.Policy, func(run context.Context, pulse func()) error {
			value, err := t.completeOnce(run, phase, system, user, pulse)
			values <- value
			return err
		})
		select {
		case value := <-values:
			text = value
		default:
		}
		return err
	}
	if phase == "plan" || phase == "verify" || phase == "control" || phase == "blindspot" || phase == "progress_review" {
		err := supervisor.Retry(ctx, t.cfg.Policy, fn)
		return text, err
	}
	err := fn(ctx)
	return text, err
}
func (t *ToolProvider) completeOnce(ctx context.Context, phase, system, user string, pulse func()) (string, error) {
	tools := t.cfg.Tools
	if phase == "verify" || phase == "progress_review" {
		tools = []tool.CoreTool{tool.NewRead(), tool.NewGrep(), tool.NewLS(), tool.NewGlob()}
	}
	if phase == "plan" || phase == "control" || phase == "blindspot" {
		tools = []tool.CoreTool{}
		if phase == "plan" && t.cfg.MemoryBoard != nil {
			tools = append(tools, recallTool(t.cfg.MemoryBoard))
		}
	}
	session := agentcore.NewSession(agentcore.Options{
		Provider:               t.cfg.Provider,
		SystemPrompt:           []string{system},
		Tools:                  tools,
		WorkingDir:             t.cfg.WorkDir,
		BashEnv:                t.cfg.BashEnv,
		PermissionMode:         permission.ModeBypass,
		MaxTurns:               t.cfg.MaxTurns,
		MaxTokens:              t.cfg.MaxTokens,
		Compaction:             &compaction.Config{ContextWindow: t.cfg.ContextWindow},
		NonStreaming:           true,
		DisableBackgroundTasks: true,
	})
	defer session.Close()

	// The user payload is a serialized core.Request; give the model an
	// explicit instruction to finish with the structured outcome JSON.
	input := user + "\n\n请完成本阶段后，用一个 JSON 对象作为最终回复，字段：status, checkpoint, result, feedback, receipt。"

	if phase == "plan" || phase == "control" || phase == "blindspot" || phase == "progress_review" {
		input = user
	}
	var final string
	for ev, err := range session.Prompt(ctx, input) {
		pulse()
		if err != nil {
			return "", err
		}
		if ev.Kind == harness.KindResult && ev.Terminal != nil {
			if ev.Terminal.Err != nil {
				return "", ev.Terminal.Err
			}
			if ev.Terminal.Reason != harness.ReasonCompleted {
				return "", fmt.Errorf("agent did not complete: %s", ev.Terminal.Reason)
			}
			final = ev.Terminal.Text
		}
	}
	return strings.TrimSpace(final), nil
}
