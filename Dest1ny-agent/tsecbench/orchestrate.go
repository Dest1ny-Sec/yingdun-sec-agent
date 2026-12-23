// Package tsecbench: orchestration of a whole benchmark run.
//
// A benchmark task is not one deliverable: it is N CTF challenges, each of
// which must be started (allocating a lab container), solved, answered with
// possibly several flags, then closed to release resources. This file owns
// that lifecycle on top of the single-task engine.
//
// Design decisions:
//
//   - One challenge == one engine run, with its own state file and work dir,
//     keyed by unique_code. A finished challenge never blocks another one, and
//     a crash only affects the challenge in flight.
//   - The platform allows at most 3 started challenges at a time, so the
//     orchestrator caps concurrency below that ceiling and always closes a
//     challenge before starting the next when the budget is full.
//   - Container addresses are ephemeral: they are only valid between start
//     and close, and an address freed here can be handed to a different
//     challenge later. They are therefore never cached beyond one solve.
package tsecbench

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/destiny/destiny-agent/core"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// MaxConcurrentChallenges is the platform ceiling for simultaneously started
// labs. The orchestrator must never exceed it.
const MaxConcurrentChallenges = 3

// Solver solves one started challenge and returns the flags it found.
//
// Callers implement this by driving the agent against ContainerAddr. Returning
// an empty slice is a legitimate "solved nothing" outcome, not an error, so
// the orchestrator can close the container and move on.
type Solver interface {
	Solve(ctx context.Context, c Challenge, addrs []string, workDir string) ([]string, error)
}

// Result records the outcome of one challenge.
type Result struct {
	Paused     bool
	Attempts   int
	WorkDir    string `json:"-"`
	Code       string
	Err        error `json:"-"` // non-nil when the challenge could not be completed
	Flags      int   // flags the solver produced
	Correct    int   // flags the platform accepted
	Completed  bool  // all flags accepted
	Closed     bool  // container release confirmed
	Skipped    bool  // challenge was already complete before this run
	StartedAt  time.Time
	FinishedAt time.Time
}

// Options tunes one orchestrated run.
type Options struct {
	// Concurrency is how many challenges may be in flight at once. It is
	// clamped to [1, MaxConcurrentChallenges].
	Concurrency int
	// Revisits is the number of later passes after an evidence-based pause; 0 disables revisits.
	Revisits       int
	StartupTimeout time.Duration
	PollInterval   time.Duration
	// Root is the base directory; each challenge gets Root/<unique_code>/.
	Root string
	// Only restricts the run to the named challenges (empty = all incomplete).
	Only []string
	// Hint requests the platform hint before solving (it reduces the score).
	Hint bool
	// KeepOpen leaves the container running after a solve (debugging only).
	KeepOpen bool
}

// Summary is the aggregate outcome of a run.
type Summary struct {
	Results   []Result
	Completed int
	Failed    int
	Skipped   int
	Paused    int
}

// Orchestrator runs a benchmark task end to end.
type Orchestrator struct {
	Client *Client
	Solver Solver
	Opts   Options
}

// Run lists the task's challenges and solves the incomplete ones, respecting
// the platform's concurrency ceiling.
func (o *Orchestrator) Run(ctx context.Context) (Summary, error) {
	if o.Client == nil || o.Solver == nil {
		return Summary{}, errors.New("tsecbench: nil client or solver")
	}
	challenges, err := o.Client.List(ctx)
	if err != nil {
		return Summary{}, fmt.Errorf("list challenges: %w", err)
	}
	todo := o.selectChallenges(challenges)
	if len(todo) == 0 {
		return Summary{}, nil
	}
	concurrency := o.Opts.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	if concurrency > MaxConcurrentChallenges {
		concurrency = MaxConcurrentChallenges
	}

	type job struct {
		index, attempt int
		c              Challenge
	}
	pending := make([]job, 0, len(todo))
	for i, c := range todo {
		pending = append(pending, job{i, 1, c})
	}
	results := make([]Result, len(todo))
	type completed struct {
		job    job
		result Result
	}
	done := make(chan completed, concurrency)
	active := 0
	blocked := false
	revisits := o.Opts.Revisits
	if revisits < 0 {
		return Summary{}, errors.New("negative revisits")
	}
	for len(pending) > 0 || active > 0 {
		for !blocked && ctx.Err() == nil && active < concurrency && len(pending) > 0 {
			j := pending[0]
			pending = pending[1:]
			active++
			go func() { r := o.solveOne(ctx, j.c); r.Attempts = j.attempt; done <- completed{j, r} }()
		}
		if active == 0 {
			break
		}
		finished := <-done
		active--
		j, r := finished.job, finished.result
		results[j.index] = r
		if !r.Closed && (!r.Skipped || r.Err != nil) {
			blocked = true
		} // never reuse an unconfirmed platform slot
		if r.Paused && r.Closed && j.attempt <= revisits && ctx.Err() == nil {
			j.attempt++
			j.c.ResumeDir = r.WorkDir
			pending = append(pending, j)
		}
	}
	for _, j := range pending {
		cause := ctx.Err()
		if cause == nil {
			cause = errors.New("dispatch stopped because a platform slot was not confirmed released")
		}
		results[j.index] = Result{Code: j.c.UniqueCode, Err: cause}
	}
	sum := Summary{Results: results}
	for _, r := range results {
		switch {
		case r.Paused:
			sum.Paused++
		case r.Err != nil:
			sum.Failed++
		case r.Skipped:
			sum.Skipped++
		case r.Completed:
			sum.Completed++
		}
	}

	return sum, nil
}

// selectChallenges drops already-completed challenges and applies Options.Only.
func (o *Orchestrator) selectChallenges(all []Challenge) []Challenge {
	only := map[string]bool{}
	for _, code := range o.Opts.Only {
		only[code] = true
	}
	out := make([]Challenge, 0, len(all))
	for _, c := range all {
		if len(only) > 0 && !only[c.UniqueCode] {
			continue
		}
		if c.IsCompleted {
			out = append(out, c) // reported as skipped, not solved again
			continue
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Level != out[j].Level {
			return out[i].Level < out[j].Level
		}
		return out[i].UniqueCode < out[j].UniqueCode
	})
	return out
}

// solveOne runs start -> solve -> submit -> close for a single challenge.
//
// The container is closed on every path, including solver errors and
// cancellation, so a crashed solve never burns a slot of the 3-container
// budget. `r` is a named result so the deferred close can record its outcome.
func (o *Orchestrator) solveOne(ctx context.Context, c Challenge) (r Result) {
	r = Result{Code: c.UniqueCode, StartedAt: time.Now()}
	defer func() { r.FinishedAt = time.Now() }()

	if c.IsCompleted {
		r.Skipped, r.Completed = true, true
		if !o.Opts.KeepOpen && (c.ContainerStatus == ContainerAvailable || c.ContainerStatus == ContainerPending || c.ContainerStatus == ContainerStopPending) {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
			defer cancel()
			r.Err = o.release(cleanup, c.UniqueCode)
			r.Closed = r.Err == nil
		}
		return r
	}

	defer func() {
		if o.Opts.KeepOpen {
			return
		}
		// Release on a context that outlives cancellation: a cancelled solve
		// must still give the container back.
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
		defer cancel()
		if err := o.release(releaseCtx, c.UniqueCode); err != nil {
			r.Paused = false
			r.Err = errors.Join(r.Err, fmt.Errorf("close: %w", err))
		} else {
			r.Closed = true
		}
	}()

	addrs, err := o.startReady(ctx, c.UniqueCode)
	if err != nil {
		r.Err = fmt.Errorf("start: %w", err)
		return r
	}

	if o.Opts.Hint {
		// A hint reduces the score and is optional; failure is not fatal.
		c.Hint, _ = o.Client.Hint(ctx, c.UniqueCode)
	}

	namespace := sha256.Sum256([]byte(o.Client.BaseURL + "\x00" + o.Client.Token + "\x00" + c.UniqueCode))
	parent := filepath.Join(o.Opts.Root, fmt.Sprintf("%x", namespace[:16]))
	if err := os.MkdirAll(parent, 0700); err != nil {
		r.Err = err
		return r
	}
	workDir, dirErr := os.MkdirTemp(parent, "run-")
	if dirErr != nil {
		r.Err = dirErr
		return r
	}
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		r.Err = fmt.Errorf("work dir: %w", err)
		return r
	}

	r.WorkDir = workDir
	flags, err := o.Solver.Solve(ctx, c, addrs, workDir)
	r.Flags = len(flags)
	if err != nil {
		var paused *core.Pause
		r.Paused = errors.As(err, &paused)
		r.Err = fmt.Errorf("solve: %w", err)
		return r
	}

	// Submit what the solver found. `duplicate` is not a failure: it means an
	// earlier submission of the same flag index already counted.
	accepted := map[string]bool{}
	owns := false
	if integrated, ok := o.Solver.(interface{ SubmitsToPlatform() bool }); ok {
		owns = integrated.SubmitsToPlatform()
	}
	for _, f := range flags {
		if owns {
			break
		}
		f = strings.TrimSpace(f)
		if f == "" || accepted[f] {
			continue
		}
		res, err := o.Client.Submit(ctx, c.UniqueCode, f)
		if err != nil {
			if IsCode(err, CodeDuplicate) {
				continue
			}
			r.Err = errors.Join(r.Err, fmt.Errorf("submit: %w", err))
			continue
		}
		if res.Correct {
			accepted[f] = true
		}
	}
	r.Correct = len(accepted)

	// Reconcile against the authoritative list rather than trusting local
	// counters: the platform is the source of truth for completion. Take the
	// larger value so a lagging list can never erase a just-accepted flag.
	if after, err := o.Client.List(ctx); err == nil {
		for _, a := range after {
			if a.UniqueCode != c.UniqueCode {
				continue
			}
			if a.CorrectFlagCount > r.Correct {
				r.Correct = a.CorrectFlagCount
			}
			r.Completed = a.IsCompleted
			break
		}
	} else {
		r.Err = errors.Join(r.Err, fmt.Errorf("reconcile completion: %w", err))
	}
	if !r.Completed && r.Err == nil {
		r.Err = errors.New("challenge remains incomplete")
	}
	return r
}

// sanitize keeps a challenge code usable as a single directory name. It
// collapses path separators and any ".." run to a single underscore, so a
// hostile code cannot escape the work root or create an empty name.
func sanitize(code string) string {
	out := strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', '.':
			return '_'
		}
		return r
	}, code)
	if out == "" || strings.Trim(out, "_") == "" {
		return "challenge"
	}
	return out
}

// MarshalJSON preserves readable failures instead of encoding errors as {}.
func (r Result) MarshalJSON() ([]byte, error) {
	type alias Result
	message := ""
	if r.Err != nil {
		message = r.Err.Error()
	}
	return json.Marshal(struct {
		alias
		Error string `json:"error,omitempty"`
	}{alias(r), message})
}
