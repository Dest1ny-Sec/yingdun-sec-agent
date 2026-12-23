package scheduler

import (
	"context"
	"github.com/destiny/destiny-agent/core"
)

// Reviewer uses observations and failed hypotheses, not elapsed time, to advise continuation.
// It runs only between completed execution slices, after workers have settled.
type Reviewer interface {
	Review(context.Context, core.Graph, string) error
}
