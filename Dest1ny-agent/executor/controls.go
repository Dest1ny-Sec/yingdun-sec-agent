package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Autumn-27/norma/permission"
	"github.com/Autumn-27/norma/tool"
	"github.com/destiny/destiny-agent/core"
)

type controlStore interface {
	StageControls(context.Context, string) ([]core.Message, error)
	UnappliedControls(context.Context, string) ([]core.Message, error)
	ApplyControls(context.Context, string, []int64) error
}

func controlTools(board core.Board, id string) []tool.CoreTool {
	b, ok := board.(controlStore)
	if !ok {
		return nil
	}
	allow := func(context.Context, json.RawMessage, permission.Context) permission.Decision {
		return permission.Allowed()
	}
	read := tool.Build(tool.Spec{Name: "read_controls", Description: "Read up to 32 unapplied runtime instructions after an optional message ID. Read remaining pages before completing; instructions survive restarts until acknowledged.", Schema: map[string]any{"type": "object", "properties": map[string]any{"after_id": map[string]any{"type": "integer"}}}, Permissions: allow, Run: func(ctx context.Context, in json.RawMessage, _ *tool.ToolContext) (tool.Result, error) {
		var p struct {
			After int64 `json:"after_id"`
		}
		if err := json.Unmarshal(in, &p); err != nil {
			return tool.Result{}, err
		}
		all, err := b.StageControls(ctx, id)
		if err != nil {
			return tool.Result{}, err
		}
		page := []core.Message{}
		for _, m := range all {
			if m.ID > p.After && len(page) < 32 {
				page = append(page, m)
			}
		}
		data, _ := json.Marshal(struct {
			Unapplied int
			Messages  []core.Message
		}{len(all), page})
		return tool.Text(string(data)), nil
	}})
	ack := tool.Build(tool.Spec{Name: "ack_controls", Description: "Acknowledge instruction IDs only after incorporating them into your plan/actions. This acknowledges application, not mere delivery.", Schema: map[string]any{"type": "object", "properties": map[string]any{"ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}}, "checkpoint": map[string]any{"type": "string"}}, "required": []string{"ids", "checkpoint"}}, Permissions: allow, Run: func(ctx context.Context, in json.RawMessage, _ *tool.ToolContext) (tool.Result, error) {
		var p struct {
			IDs        []int64 `json:"ids"`
			Checkpoint string  `json:"checkpoint"`
		}
		if err := json.Unmarshal(in, &p); err != nil {
			return tool.Result{}, err
		}
		if strings.TrimSpace(p.Checkpoint) == "" {
			return tool.Errorf("checkpoint must describe the updated plan/actions"), nil
		}
		if len(p.IDs) == 0 {
			return tool.Errorf("ids is empty"), nil
		}
		data, _ := json.Marshal(struct {
			Checkpoint string  `json:"checkpoint"`
			Applied    []int64 `json:"applied_controls"`
		}{p.Checkpoint, p.IDs})
		if err := board.SetCheckpoint(ctx, "intent:"+id, data); err != nil {
			return tool.Result{}, err
		}
		if err := b.ApplyControls(ctx, id, p.IDs); err != nil {
			return tool.Result{}, err
		}
		return tool.Text(fmt.Sprintf("acknowledged %d instruction(s)", len(p.IDs))), nil
	}})
	return []tool.CoreTool{read, ack}
}
