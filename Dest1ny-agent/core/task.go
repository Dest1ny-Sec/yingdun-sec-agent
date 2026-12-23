// Package core implements the headless task lifecycle without platform services.
//
// A Task is a self-contained assignment: an objective, optional inputs and
// constraints, an explicit acceptance criteria list, and a submission spec.
// The Engine drives the task through a small state machine
//
//	execute -> verify -> submit -> (reconcile) -> done
//
// persisting every phase boundary to disk so a crash, a worker replacement,
// or a process restart can resume without redoing completed work or blindly
// replaying an external submission.
package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Mode selects what the task is for. A CTF task is solved by recovering a
// flag; a pentest task is completed when one or more findings are verified as
// real vulnerabilities with demonstrable impact.
type Mode string

const (
	// ModeCTF is the benchmark default: recover a flag and submit it.
	ModeCTF Mode = "ctf"
	// ModePentest is an authorised security assessment: produce verified
	// findings instead of a flag.
	ModePentest Mode = "pentest"
)

// Scope is the authorisation boundary for a pentest. It is not an OS-level
// control: it tells the agent (and the report) what it may touch.
type Scope struct {
	// Targets are the in-scope hosts/URLs.
	Targets []string `json:"targets"`
	// Exclude are the out-of-scope hosts/URLs.
	Exclude []string `json:"exclude,omitempty"`
	// RedLines are hard constraints from the customer (no DoS, no data
	// destruction, business hours only, ...).
	RedLines []string `json:"red_lines,omitempty"`
	// AuthorisedBy records who authorised the test, for the report.
	AuthorisedBy string `json:"authorised_by,omitempty"`
}

// Task is the immutable assignment the engine executes. It is the unit of
// work handed to a run and the unit of identity (its JSON hash keys the
// persisted State).
type Task struct {
	// Mode defaults to CTF so existing benchmark tasks keep working.
	Mode        Mode      `json:"mode,omitempty"`
	Objective   string    `json:"objective"`
	Inputs      []string  `json:"inputs,omitempty"`
	Constraints []string  `json:"constraints,omitempty"`
	Acceptance  []string  `json:"acceptance,omitempty"`
	Submission  string    `json:"submission,omitempty"`
	Delivery    *Delivery `json:"delivery,omitempty"`
	// Scope is required for pentest mode: an assessment without a stated
	// authorisation boundary is not a runnable task.
	Scope *Scope `json:"scope,omitempty"`
}

// IsPentest reports whether this is an authorised assessment rather than a
// CTF solve.
func (t Task) IsPentest() bool { return t.Mode == ModePentest }

// Delivery names a concrete, verifiable file delivery. Source is relative to the work directory.
type Delivery struct {
	Source      string        `json:"source"`
	Destination string        `json:"destination"`
	HTTP        *HTTPDelivery `json:"http,omitempty"`
}

// HTTPDelivery describes an API with server-side idempotency and a lookup endpoint.
// LookupURL must contain {key}; success, key and sha256 are checked on the query response.
type HTTPDelivery struct {
	URL          string            `json:"url"`
	LookupURL    string            `json:"lookup_url"`
	TokenEnv     string            `json:"token_env,omitempty"`
	TokenHeader  string            `json:"token_header,omitempty"`
	TokenPrefix  string            `json:"token_prefix,omitempty"`
	PayloadField string            `json:"payload_field,omitempty"`
	Fields       map[string]string `json:"fields,omitempty"`
	SuccessPath  string            `json:"success_path"`
	SuccessValue json.RawMessage   `json:"success_value,omitempty"`
	KeyPath      string            `json:"key_path"`
	DigestPath   string            `json:"digest_path"`
	Idempotent   bool              `json:"idempotent"`
}

// State is the durable execution position. It is saved after every phase
// transition; in-flight tool recovery relies on persisted worker checkpoints.
type State struct {
	TaskHash          string `json:"task_hash"`
	Phase             string `json:"phase"`
	SubmissionStarted bool   `json:"submission_started,omitempty"` // durable attempt marker; does not prove remote I/O occurred
	Checkpoint        string `json:"checkpoint,omitempty"`
	Feedback          string `json:"feedback,omitempty"`
	Result            string `json:"result,omitempty"`
	Receipt           string `json:"receipt,omitempty"`
}

// Request is the unit handed to the Agent at each phase: the task, plus the
// exact state the agent must continue from.
type Request struct {
	Task  Task  `json:"task"`
	State State `json:"state"`
}

// Outcome is the Agent's structured answer for one phase. Status is a
// phase-specific verb; Checkpoint must record completed actions, evidence
// paths and the next step so resumption is concrete, not a prose summary.
type Outcome struct {
	Status     string `json:"status"` // continue, ready, accepted, rejected, submitted, blocked
	Checkpoint string `json:"checkpoint"`
	Result     string `json:"result,omitempty"`
	Feedback   string `json:"feedback,omitempty"`
	Receipt    string `json:"receipt,omitempty"`
}

// UnmarshalJSON accepts Outcome fields that a model may emit as either a
// string or a nested object: result and receipt are coerced to their JSON
// text when a model returns a structured object instead of a flat string.
// This keeps the engine's string comparisons ("", != "") intact while
// tolerating real-model output shapes.
func (o *Outcome) UnmarshalJSON(data []byte) error {
	var raw struct {
		Status     string          `json:"status"`
		Checkpoint string          `json:"checkpoint"`
		Result     json.RawMessage `json:"result"`
		Feedback   string          `json:"feedback"`
		Receipt    json.RawMessage `json:"receipt"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	o.Status = raw.Status
	o.Checkpoint = raw.Checkpoint
	o.Feedback = raw.Feedback
	o.Result = coerceToString(raw.Result)
	o.Receipt = coerceToString(raw.Receipt)
	return nil
}

// coerceToString turns a raw JSON value into a string: a JSON string is
// unquoted, anything else (object/array/number) is kept as its JSON text.
func coerceToString(raw json.RawMessage) string {
	raw = []byte(strings.TrimSpace(string(raw)))
	if len(raw) == 0 {
		return ""
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			return s
		}
	}
	if string(raw) == "null" {
		return ""
	}
	return string(raw)
}

// Agent executes one phase. Implementations are the only place model calls
// or tools happen; the Engine itself is deterministic and framework-only.
type Agent interface {
	Run(context.Context, string, Request) (Outcome, error)
}

// Engine persists every phase boundary. It never equates a model turn with
// success. One engine must own a state file at a time (the CLI enforces this
// using an operating-system file lock).
type Engine struct {
	Agent     Agent
	StatePath string
}

// Run executes task to completion (Phase == "done"), resuming from a prior
// State on StatePath when one exists, and rejecting a State that belongs to
// a different task (detected by TaskHash).
func (e Engine) Run(ctx context.Context, task Task) (State, error) {
	if strings.TrimSpace(task.Objective) == "" {
		return State{}, errors.New("objective is required")
	}
	if task.IsPentest() {
		// An assessment must state what it is authorised to touch; an
		// unbounded pentest is not a runnable task.
		if task.Scope == nil || len(task.Scope.Targets) == 0 {
			return State{}, errors.New("pentest mode requires scope.targets")
		}
	} else if len(task.Acceptance) == 0 || strings.TrimSpace(task.Submission) == "" {
		return State{}, errors.New("objective, acceptance and submission are required")
	}
	if e.Agent == nil || e.StatePath == "" {
		return State{}, errors.New("agent and state path are required")
	}
	if err := os.MkdirAll(filepath.Dir(e.StatePath), 0700); err != nil {
		return State{}, err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(e.StatePath))
	if err != nil {
		return State{}, err
	}
	parent, err = filepath.Abs(parent)
	if err != nil {
		return State{}, err
	}
	e.StatePath = filepath.Join(parent, filepath.Base(e.StatePath))
	if info, e := os.Lstat(e.StatePath); e == nil && info.Mode()&os.ModeSymlink != 0 {
		return State{}, errors.New("state path must not be a symlink")
	}
	unlock, err := acquireLock(e.StatePath + ".lock")
	if err != nil {
		return State{}, err
	}
	defer unlock()
	b, err := json.Marshal(task)
	if err != nil {
		return State{}, err
	}
	hash := sha256.Sum256(b)
	s := State{TaskHash: hex.EncodeToString(hash[:]), Phase: "execute"}
	if data, err := os.ReadFile(e.StatePath); err == nil {
		var old State
		if err := json.Unmarshal(data, &old); err != nil {
			return s, fmt.Errorf("read state: %w", err)
		}
		if old.TaskHash != s.TaskHash {
			return s, errors.New("state belongs to a different task; use a new state directory")
		}
		s = old
	} else if !errors.Is(err, os.ErrNotExist) {
		return s, err
	}
	// Phase names the current action. A durable submission marker selects recovery on restart.
	if s.Phase == "submit" && s.SubmissionStarted {
		s.Phase = "reconcile"
	}
	if s.Phase != "done" {
		if p, ok := e.Agent.(interface {
			Prepare(context.Context, Task) error
		}); ok {
			if err := p.Prepare(ctx, task); err != nil {
				return s, err
			}
		}
	}
	if err := e.save(s); err != nil {
		return s, err
	}
	for s.Phase != "done" {
		if err := ctx.Err(); err != nil {
			return s, err
		}
		switch s.Phase {
		case "execute", "verify", "submit", "reconcile":
		default:
			return s, fmt.Errorf("unknown phase %q", s.Phase)
		}
		phase := s.Phase
		// Persist uncertainty BEFORE external I/O, without changing the action passed to Agent.
		if phase == "submit" {
			s.SubmissionStarted = true
			if err := e.save(s); err != nil {
				return s, err
			}
		}
		out, err := e.Agent.Run(ctx, phase, Request{Task: task, State: s})
		if err != nil {
			return s, fmt.Errorf("%s: %w", phase, err)
		}
		s.Checkpoint = out.Checkpoint
		s.Feedback = out.Feedback
		if out.Status == "blocked" {
			if err := e.save(s); err != nil {
				return s, err
			}
			return s, fmt.Errorf("task blocked: %s", out.Feedback)
		}
		switch phase {
		case "execute":
			switch out.Status {
			case "continue":
			case "ready":
				if out.Result == "" {
					return s, errors.New("ready result is empty")
				}
				s.Result = out.Result
				s.Phase = "verify"
			default:
				return s, fmt.Errorf("invalid execution status %q", out.Status)
			}
		case "verify":
			switch out.Status {
			case "accepted":
				s.Phase = "submit"
			case "rejected":
				s.Phase = "execute"
			default:
				return s, fmt.Errorf("invalid verification status %q", out.Status)
			}
		case "submit", "reconcile":
			switch out.Status {
			case "revise":
				s.Phase = "execute"
				s.SubmissionStarted = false
				s.Result = ""
				s.Receipt = ""
			case "submitted":
				if out.Receipt == "" {
					return s, errors.New("submission requires a verified receipt")
				}
				s.Receipt = out.Receipt
				s.Phase = "done"
				s.SubmissionStarted = false
			case "continue":
				s.Phase = "reconcile"
			default:
				return s, fmt.Errorf("invalid submission status %q", out.Status)
			}
		}
		if err := e.save(s); err != nil {
			return s, err
		}
	}
	return s, nil
}

// save writes State atomically: temp file + fsync + rename, so a crash never
// leaves a half-written state file on disk.
func (e Engine) save(s State) error {
	if err := os.MkdirAll(filepath.Dir(e.StatePath), 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(e.StatePath), ".state-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(name, e.StatePath)
}
