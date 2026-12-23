package executor

import (
	"context"
	"crypto/sha256"
	"encoding/json"

	"fmt"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/tool"
	"github.com/destiny/destiny-agent/core"
	"sync"
	"time"
)

var ErrActionUncertain = core.ErrActionUncertain

type noReplayError struct{ err error }

func (e *noReplayError) Error() string {
	return "automatic replay disabled after a mutating tool: " + e.err.Error()
}
func (e *noReplayError) Unwrap() error  { return e.err }
func (e *noReplayError) NoReplay() bool { return true }

type activity struct {
	seen      map[int64]bool
	cancelRun context.CancelFunc
	mailMu    sync.Mutex
	board     core.Board
	id        string
	tools     map[string]tool.CoreTool
	pulse     func()
	mu        sync.Mutex
	pending   map[string]int
	writes    int
	err       error
}

func newActivity(b core.Board, id string, tools []tool.CoreTool) *activity {
	a := &activity{board: b, id: id, tools: map[string]tool.CoreTool{}, pending: map[string]int{}, seen: map[int64]bool{}}
	for _, t := range tools {
		a.tools[t.Name()] = t
	}
	return a
}
func record(b core.Board, ctx context.Context, kind, id, detail string) {
	if r, ok := b.(interface {
		Record(context.Context, string, string, string) error
	}); ok {
		c, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_ = r.Record(c, kind, id, detail)
	}
}
func (a *activity) beat() {
	if a.pulse != nil {
		a.pulse()
	}
}
func (a *activity) key(name string, input []byte) string {
	return fmt.Sprintf("%s:%x", name, sha256.Sum256(input))
}
func (a *activity) mutates(name string, input []byte) bool {
	if name == "save_checkpoint" || name == "recall_history" || name == "read_controls" || name == "ack_controls" {
		return false
	}
	t, ok := a.tools[name]
	return !ok || !t.IsReadOnly(json.RawMessage(input))
}
func (a *activity) mail(ctx context.Context) (string, error) {
	a.mailMu.Lock()
	defer a.mailMu.Unlock()
	if a.pendingWrites() {
		return "", nil
	} // do not cancel a concurrent mutating tool mid-flight
	durable, enhanced := a.board.(controlStore)
	if !enhanced {
		if _, ok := a.board.(interface {
			Messages(context.Context, string) ([]core.Message, error)
		}); ok {
			return "", fmt.Errorf("runtime controls require durable staging and application acknowledgement")
		}
		return "", nil
	}
	messages, err := durable.StageControls(ctx, a.id)
	if err != nil {
		return "", err
	}

	text := ""
	shown := 0
	for _, m := range messages {
		if m.Kind == "cancel" {
			if enhanced {
				if err := durable.ApplyControls(ctx, a.id, []int64{m.ID}); err != nil {
					return "", err
				}
			}
			if a.cancelRun != nil {
				a.cancelRun()
			}
			return "", core.ErrControlCancelled
		}
		if a.seen[m.ID] || shown >= 32 {
			continue
		}
		a.seen[m.ID] = true
		shown++
		text += fmt.Sprintf("\nPlanner instruction #%d: %s", m.ID, m.Body)
	}
	if shown > 0 && enhanced {
		text += "\nUse read_controls for any remaining instructions; call ack_controls with IDs after incorporating them. Unacknowledged instructions prevent completing this step."
	}

	return text, nil
}
func (a *activity) PreToolUse(ctx context.Context, name string, input []byte) (bool, string, []byte) {
	a.beat()
	if a.failure() != nil {
		return true, "execution already cancelled or journal unavailable", nil
	}
	msg, err := a.mail(ctx)
	if err != nil {
		a.mu.Lock()
		a.err = err
		a.mu.Unlock()
		return true, "control mailbox unavailable or cancelled", nil
	}
	if msg != "" {
		return true, msg, nil
	}
	detail := a.key(name, input)
	if a.mutates(name, input) {
		detail = "write:" + detail
	} else {
		detail = "read:" + detail
	}
	if r, ok := a.board.(interface {
		Record(context.Context, string, string, string) error
	}); ok {
		if err := r.Record(ctx, "tool_started", a.id, detail); err != nil {
			a.mu.Lock()
			a.err = err
			a.mu.Unlock()
			return true, "cannot persist action journal", nil
		}
	}
	if a.mutates(name, input) {
		a.mu.Lock()
		a.writes++
		a.pending[a.key(name, input)]++
		a.mu.Unlock()
	}
	return false, "", nil
}
func (a *activity) PostToolUse(ctx context.Context, name string, input, result []byte, isErr bool) {
	a.beat()
	if a.mutates(name, input) {
		a.mu.Lock()
		key := a.key(name, input)
		if a.pending[key] > 0 {
			a.pending[key]--
		}
		a.mu.Unlock()
	}
	kind := "tool_finished"
	if isErr {
		kind = "tool_error"
	}
	detail := a.key(name, input)
	if a.mutates(name, input) {
		detail = "write:" + detail
	} else {
		detail = "read:" + detail
	}
	record(a.board, context.WithoutCancel(ctx), kind, a.id, detail)
}
func (a *activity) Stop(ctx context.Context, _ []llm.Message) (bool, []string, string) {
	msg, err := a.mail(ctx)
	if err != nil {
		a.mu.Lock()
		a.err = err
		a.mu.Unlock()
		return true, nil, "control mailbox unavailable or cancelled"
	}
	if msg != "" {
		return false, []string{msg}, ""
	}
	return false, nil, ""
}
func (a *activity) pendingWrites() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, n := range a.pending {
		if n > 0 {
			return true
		}
	}
	return false
}
func (a *activity) hasWrites() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.writes > 0 }
func (a *activity) failure() error  { a.mu.Lock(); defer a.mu.Unlock(); return a.err }
