// Board is the local blackboard: the durable, append-only coordination
// surface multiple workers share (stigmergy). It is the destiny-agent equivalent
// of yingdun's facts/intents tables, but owned in-process — no HTTP backend.
//
// Design invariants (carried over from yingdun's store/board.go):
//
//   - Facts are append-only confirmed observations (kind + confidence);
//     state changes are new facts, never edits.
//   - Intents are declared directions of exploration in a lifecycle
//     open -> claimed -> concluded|failed.
//   - Claim is a compare-and-swap: only an open, unclaimed intent can be
//     claimed; a loser gets ErrIntentClaimed (yingdun's HTTP 409).
//   - Conclude atomically resolves the intent AND writes its fact in one
//     transaction, so the graph can never reference a missing fact.
//   - Release hands a claimed-but-unfinished intent back to open so a
//     crash/pause never strands it in "claimed" forever.
package core

import (
	"context"
	"errors"
	"time"
)

// Intent lifecycle states.
const (
	IntentOpen      = "open"
	IntentClaimed   = "claimed"
	IntentConcluded = "concluded"
	IntentFailed    = "failed"
)

// Sentinels for CAS outcomes.
var (
	ErrControlsPending  = errors.New("runtime instructions must be applied before completing the step")
	ErrControlCancelled = errors.New("step cancelled by runtime instruction")
	// ErrIntentClaimed means another worker owns the intent. Safe to skip.
	ErrIntentClaimed = errors.New("intent already claimed")
	// ErrNotFound means the row is gone or already terminal. Safe to skip.
	ErrNotFound        = errors.New("board entry not found")
	ErrActionUncertain = errors.New("mutating tool interrupted with unknown outcome; inspect destination before resuming")
)

// Fact is one confirmed observation. Append-only.
type Fact struct {
	ID          string
	Description string
	Source      string  // origin | goal | intent:<id> | agent
	Kind        string  // info | port | service | vuln | finding | http | checkpoint | artifact
	Confidence  float64 // 0..1
	CreatedAt   time.Time
}

// Intent is one declared direction of exploration.
type Intent struct {
	ID          string
	DependsOn   []string // prerequisite intent IDs; enforced by Claim
	Acceptance  []string // step-level mechanical checks
	Requires    []string // prerequisites checked before dispatch
	FromFacts   []string
	Description string
	Creator     string // reason | bootstrap | agent
	Worker      string // empty until claimed
	Status      string
	ToFactID    string // set on Conclude
	CreatedAt   time.Time
	ClaimedAt   *time.Time
	ConcludedAt *time.Time
}

// Checkpoint records "where a task stopped" — the concrete position a
// resuming engine restores from, distinct from a Fact (which is a confirmed
// result). See docs: continuity needs both, not just post-hoc summaries.
type Checkpoint struct {
	Phase     string
	Payload   []byte // structured, opaquely owned by the caller
	UpdatedAt time.Time
}

// Graph is the compact view the planner and workers read each turn.
type Graph struct {
	NewFacts    []Fact // incremental delta; Facts always preserves the full durable context
	Facts       []Fact
	Intents     []Intent
	Checkpoints []Checkpoint
}

// Board is the blackboard interface. Implementations must be safe for
// concurrent access because multiple workers coordinate through it.
type Board interface {
	// Facts
	CreateFact(ctx context.Context, d Fact) (string, error)
	ListFacts(ctx context.Context) ([]Fact, error)

	// Intents
	CreateIntent(ctx context.Context, i Intent) (string, error)
	GetIntent(ctx context.Context, id string) (Intent, error)
	ListIntents(ctx context.Context) ([]Intent, error)
	OpenIntents(ctx context.Context) ([]Intent, error)
	Claim(ctx context.Context, id, worker string) error
	Release(ctx context.Context, id, worker string) error
	Fail(ctx context.Context, id, worker string) error
	Conclude(ctx context.Context, id, worker, description string) (*Fact, error)

	// Checkpoints (continuity)
	SetCheckpoint(ctx context.Context, phase string, payload []byte) error
	GetCheckpoint(ctx context.Context, phase string) (Checkpoint, error)

	// Graph: one compact snapshot for a planner/worker turn.
	Graph(ctx context.Context) (Graph, error)

	Close() error
}
