// Package runner adapts an LLM execution layer to the headless task
// lifecycle in core.
//
// The core.Engine is deterministic; a runner.Agent is the only place model
// calls and tools happen. This package defines the smallest Provider
// interface the engine needs (a single structured completion per phase) and
// ships two implementations:
//
//   - ScriptProvider: deterministic, scripted per-phase outcomes. It is the
//     M1 acceptance harness and the later unit-test foundation (no paid API,
//     no network).
//   - a live LLM Provider (see package llm) wired to the same interface.
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/destiny/destiny-agent/core"
)

// Provider answers one phase with a structured Outcome. It is the seam where
// a real LLM plugs in; ScriptProvider keeps M1 hermetic.
type Provider interface {
	// Complete returns the raw model text for a phase, given the assembled
	// system prompt and user payload. The caller (Agent) parses the result
	// into a core.Outcome, so providers stay transport-agnostic.
	Complete(ctx context.Context, phase, system, user string) (string, error)
}

// Agent implements core.Agent by delegating each phase to a Provider and
// parsing the result into a core.Outcome.
type Agent struct {
	Provider Provider
}

// Run executes one phase. It assembles the phase instruction (system) and the
// serialized Request (user), asks the provider, then decodes the returned
// text as a single JSON core.Outcome.
func (a Agent) Run(ctx context.Context, phase string, req core.Request) (core.Outcome, error) {
	if a.Provider == nil {
		return core.Outcome{}, errors.New("runner: nil provider")
	}
	reqJSON, err := json.Marshal(req)
	if err != nil {
		return core.Outcome{}, err
	}
	system := phaseInstructions[phase]
	if system == "" {
		system = phaseInstructions["execute"]
	}
	raw, err := a.Provider.Complete(ctx, phase, system, string(reqJSON))
	if err != nil {
		return core.Outcome{}, err
	}
	return ParseOutcome(raw)
}

// phaseInstructions is the system prompt each phase receives. It is
// framework-level (no benchmark-specific or SRC-specific wording): it tells
// the model which phase it is in and what structured outcome to return.
var phaseInstructions = map[string]string{
	"execute":   "你是自主任务执行框架的执行阶段。根据任务objective自主规划并执行，检查现有文件和checkpoint后接续，不重复已完成工作。需要时把计划/观察/下一步写入工作目录。产出候选结果就返回ready；还做不完就保存具体检查点返回continue。本阶段不得最终提交。最终回复必须是单个JSON对象，字段：status, checkpoint, result, feedback, receipt。",
	"verify":    "你是自主任务执行框架的验收阶段。独立验收候选结果，逐项核对acceptance，用工具检查真实产物，不因执行者声称成功就通过。通过返回accepted；不通过返回rejected并在feedback写清修正要求。本阶段不得最终提交。最终回复必须是单个JSON对象，字段：status, checkpoint, result, feedback, receipt。",
	"submit":    "你是自主任务执行框架的提交阶段。结果已通过验收，严格按submission指定方式提交，用稳定任务标识避免重复。核实远端回执或目标文件后返回submitted和receipt；核不到就返回continue，不得虚构成功。最终回复必须是单个JSON对象，字段：status, checkpoint, result, feedback, receipt。",
	"reconcile": "你是自主任务执行框架的核对阶段。上次提交可能已生效，先查提交目的地和本地提交记录，禁止盲目重复提交。确认已提交就返回submitted和receipt；只有能证明上次未生效才能补交；无法确定返回blocked并解释。最终回复必须是单个JSON对象，字段：status, checkpoint, result, feedback, receipt。",
}

// ParseOutcome decodes a model's final text into a core.Outcome. It tolerates
// real-model quirks: a ```json fence, a leading prose prefix, or prose after
// the JSON. The JSON object is extracted by scanning for the first balanced
// {...} block whose contents parse as a core.Outcome.
func ParseOutcome(final string) (core.Outcome, error) {
	final = strings.TrimSpace(final)
	if final == "" {
		return core.Outcome{}, errors.New("agent ended without a structured result")
	}
	// Strip a fenced code block if the whole message is one.
	if strings.HasPrefix(final, "```") {
		lines := strings.Split(final, "\n")
		if len(lines) >= 3 {
			final = strings.Join(lines[1:len(lines)-1], "\n")
		}
	}
	// Fast path: the whole text is valid JSON.
	var out core.Outcome
	if err := json.Unmarshal([]byte(final), &out); err == nil {
		return out, nil
	}
	// Otherwise, find the first balanced {...} that decodes as an Outcome.
	for i, c := range final {
		if c != '{' {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(final[i:]))
		if err := dec.Decode(&out); err == nil && out.Status != "" {
			return out, nil
		}
	}

	return out, fmt.Errorf("invalid agent outcome: no parseable JSON object")
}

// firstOutcomeJSON returns the byte offset of the first '{' that begins a
// balanced JSON object, or -1. It scans iteratively: for each '{', try to
// find its matching '}' (brace counting) and attempt to unmarshal the slice;
// if that fails, continue to the next '{'.
func firstOutcomeJSON(s string) int {
	for i := 0; i < len(s); i++ {
		if s[i] != '{' {
			continue
		}
		depth := 0
		inStr := false
		esc := false
		end := -1
		for j := i; j < len(s); j++ {
			c := s[j]
			if inStr {
				if esc {
					esc = false
				} else if c == '\\' {
					esc = true
				} else if c == '"' {
					inStr = false
				}
				continue
			}
			switch c {
			case '"':
				inStr = true
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					end = j
				}
			}
			if end >= 0 {
				break
			}
		}
		if end < 0 {
			continue
		}
		var probe map[string]json.RawMessage
		if err := json.Unmarshal([]byte(s[i:end+1]), &probe); err == nil {
			return i
		}
	}
	return -1
}

// ScriptProvider returns a fixed Outcome for a given phase. It is the M1
// acceptance harness: no model, no network, fully deterministic.
type ScriptProvider map[string]core.Outcome

// Complete returns the scripted outcome for phase, or a clear error when the
// script has no entry for it. The system/user args are ignored.
func (s ScriptProvider) Complete(_ context.Context, phase string, _, _ string) (string, error) {
	out, ok := s[phase]
	if !ok {
		return "", fmt.Errorf("script: no outcome for phase %q", phase)
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
