// Command destiny-agent runs a persisted plan/worker/verification/delivery workflow.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/tool"
	"github.com/destiny/destiny-agent/core"
	"github.com/destiny/destiny-agent/executor"
	"github.com/destiny/destiny-agent/modelconfig"
	"github.com/destiny/destiny-agent/report"
	"github.com/destiny/destiny-agent/runner"
	"github.com/destiny/destiny-agent/server"
	"github.com/destiny/destiny-agent/supervisor"
	"github.com/destiny/destiny-agent/tsecbench"
	"github.com/destiny/destiny-agent/workflow"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "destiny-agent:", err)
		os.Exit(1)
	}
}
func run() error {
	taskPath := flag.String("task", "", "task JSON")
	statePath := flag.String("state", "", "state file; default <task directory>/run/state.json")
	live := flag.Bool("llm", false, "use a live model")
	demo := flag.Bool("demo", false, "explicit simulation (isolated state; no actual task execution)")
	script := flag.String("script", "", "simulation outcome script (isolated state)")
	base := flag.String("base-url", "", "override TS_LLM_BASE_URL")
	model := flag.String("model", "", "override TS_LLM_MODEL")
	tools := flag.String("tools", "default", "default or files (working directory is NOT a sandbox)")
	workers := flag.Int("workers", 1, "maximum parallel independent workers")
	rounds := flag.Int("max-rounds", 0, "optional planning round limit; 0 unlimited; exhaustion is an error")
	window := flag.Int("context-window", 128000, "model context window in tokens")
	idle := flag.Duration("idle-timeout", 5*time.Minute, "cancel an operation with no model/tool activity; not a task budget")
	retries := flag.Int("retries", 3, "attempts for safe transient failures")
	controlEvery := flag.Duration("control-interval", 10*time.Second, "runtime coordination interval")
	noControl := flag.Bool("no-control", false, "disable runtime model coordination")
	bench := flag.Bool("bench", false, "run a TSecBench task (reads BENCHMARK_BASE_URL/BENCHMARK_TOKEN)")
	benchOnly := flag.String("bench-only", "", "comma-separated unique_codes to solve (default: all incomplete)")
	benchConcurrency := flag.Int("bench-concurrency", 1, "challenges in flight at once (platform ceiling is 3)")
	benchHint := flag.Bool("bench-hint", false, "request the score-deducting hint before solving")
	benchRoot := flag.String("bench-root", "", "base directory for per-challenge state (default: ./bench)")
	benchRevisits := flag.Int("bench-revisits", 1, "later passes for checkpointed paused challenges; 0 disables revisits")
	benchStartup := flag.Duration("bench-startup-timeout", 10*time.Minute, "maximum environment startup wait; not a solving time limit")
	benchSlice := flag.Int("bench-slice-turns", 24, "tool turns before checkpoint and independent progress review")
	ui := flag.Bool("ui", false, "serve the read-only assessment UI (needs -task and a run state)")
	uiAddr := flag.String("ui-addr", "127.0.0.1:8787", "UI listen address")
	uiRun := flag.Bool("ui-run", false, "allow starting an assessment from the UI (spends model tokens)")
	flag.Parse()
	if *ui {
		return serveUI(*uiAddr, *taskPath, *statePath, *uiRun, *window, *workers, *rounds, *idle, *retries, *controlEvery, *noControl, *tools)
	}
	if *workers < 1 || *rounds < 0 || *window < 4096 || *idle <= 0 || *retries < 1 || *controlEvery <= 0 {
		return fmt.Errorf("invalid execution configuration")
	}
	if err := runBench(*bench, *benchRoot, *benchOnly, *benchConcurrency, *benchHint, *window, *workers, *rounds, *idle, *retries, *controlEvery, *noControl, *tools, *benchRevisits, *benchStartup, *benchSlice); err != nil {
		return err
	} else if *bench {
		return nil
	}
	if *taskPath == "" {
		return fmt.Errorf("-task is required")
	}
	modes := 0
	if *live {
		modes++
	}
	if *demo {
		modes++
	}
	if *script != "" {
		modes++
	}
	if modes != 1 {
		return fmt.Errorf("choose exactly one: -llm, -demo, or -script; simulation is never the default")
	}
	if *workers < 1 || *rounds < 0 || *window < 4096 || *idle <= 0 || *retries < 1 || *controlEvery <= 0 {
		return fmt.Errorf("invalid workers, max-rounds or context-window")
	}
	var selected []tool.CoreTool
	switch *tools {
	case "default":
		selected = executor.AllTools()
	case "files":
		selected = executor.FileTools()
	default:
		return fmt.Errorf("unknown tool set %q", *tools)
	}
	b, err := os.ReadFile(*taskPath)
	if err != nil {
		return err
	}
	var task core.Task
	if err := json.Unmarshal(b, &task); err != nil {
		return err
	}
	state := *statePath
	if state == "" {
		state = filepath.Join(filepath.Dir(*taskPath), "run", "state.json")
	}
	if !*live {
		state += ".simulation"
	} // simulated success can never skip a later real run.
	state, err = filepath.Abs(state)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(state), 0700); err != nil {
		return err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(state))
	if err != nil {
		return err
	}
	state = filepath.Join(parent, filepath.Base(state))
	root := filepath.Join(parent, "work")
	if !*live {
		root = filepath.Join(parent, "simulation-work")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var agent core.Agent
	if !*live {
		p := defaultProvider()
		if *script != "" {
			b, err := os.ReadFile(*script)
			if err != nil {
				return err
			}
			if err := json.Unmarshal(b, &p); err != nil {
				return err
			}
		}
		fmt.Fprintln(os.Stderr, "SIMULATION: no task execution, verification or external submission")
		agent = runner.Agent{Provider: p}
	} else {
		key := os.Getenv("TS_LLM_KEY")
		if key == "" {
			return fmt.Errorf("TS_LLM_KEY is required")
		}
		endpoint := firstNonEmpty(*base, os.Getenv("TS_LLM_BASE_URL"))
		name := firstNonEmpty(*model, os.Getenv("TS_LLM_MODEL"))
		if endpoint == "" || name == "" {
			return fmt.Errorf("TS_LLM_BASE_URL and TS_LLM_MODEL (or corresponding flags) are required")
		}
		resolved, format, err := modelconfig.Runtime(endpoint)
		if err != nil {
			return err
		}
		prov, err := llm.NewProvider(llm.Config{Format: format, BaseURL: resolved, APIKey: key, Model: name, HTTPClient: &http.Client{Timeout: 15 * time.Minute}})
		if err != nil {
			return err
		}
		policy := supervisor.Policy{Idle: *idle, Attempts: *retries}

		board, err := core.OpenBoard(state + ".db")
		if err != nil {
			return err
		}
		defer board.Close()
		p := executor.NewToolProvider(executor.Config{MemoryBoard: board, Policy: policy, Provider: prov, WorkDir: root, Tools: selected, Pentest: task.IsPentest(), MaxTurns: 0, ContextWindow: *window, MaxTokens: 8192})
		agent = &workflow.Agent{Policy: policy, ControlInterval: *controlEvery, DisableControl: *noControl, Board: board, Provider: p, Executor: p.Executor, Root: root, MaxWorkers: *workers, MaxRounds: *rounds}
	}
	started := time.Now()
	final, err := (core.Engine{Agent: agent, StatePath: state}).Run(ctx, task)
	if err != nil {
		return err
	}
	if task.IsPentest() {
		if reportErr := writePentestReport(state+".db", task, started); reportErr != nil {
			fmt.Fprintf(os.Stderr, "warning: report generation failed: %v\n", reportErr)
		}
	}
	return json.NewEncoder(os.Stdout).Encode(final)
}
func firstNonEmpty(vals ...string) string {
	for _, s := range vals {
		if s != "" {
			return s
		}
	}
	return ""
}
func defaultProvider() runner.ScriptProvider {
	return runner.ScriptProvider{"execute": {Status: "ready", Result: "SIMULATED candidate"}, "verify": {Status: "accepted"}, "submit": {Status: "submitted", Receipt: "SIMULATED receipt"}}
}

// runBench executes a whole TSecBench scoring task: list challenges, solve
// the incomplete ones within the platform's concurrency ceiling, submit the
// recovered flags, and release every lab container.
func runBench(enabled bool, root, only string, concurrency int, hint bool, window, workers, rounds int, idle time.Duration, retries int, controlEvery time.Duration, noControl bool, toolSet string, revisits int, startup time.Duration, slice int) error {
	if !enabled {
		return nil
	}
	if revisits < 0 || startup <= 0 || slice < 1 {
		return errors.New("invalid benchmark adaptive configuration")
	}
	if concurrency < 1 || concurrency > tsecbench.MaxConcurrentChallenges {
		return fmt.Errorf("-bench-concurrency must be 1..%d (platform ceiling)", tsecbench.MaxConcurrentChallenges)
	}
	key := os.Getenv("TS_LLM_KEY")
	endpoint := firstNonEmpty(os.Getenv("TS_LLM_BASE_URL"), "")
	name := firstNonEmpty(os.Getenv("TS_LLM_MODEL"), "")
	if key == "" || endpoint == "" || name == "" {
		return fmt.Errorf("benchmark runs need TS_LLM_KEY, TS_LLM_BASE_URL and TS_LLM_MODEL")
	}
	client, err := tsecbench.FromEnv()
	if err != nil {
		return err
	}
	if root == "" {
		root = "bench"
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	var selected []tool.CoreTool
	switch toolSet {
	case "default":
		selected = executor.AllTools()
	case "files":
		selected = executor.FileTools()
	default:
		return fmt.Errorf("unknown tool set %q", toolSet)
	}

	resolved, format, err := modelconfig.Runtime(endpoint)
	if err != nil {
		return err
	}
	prov, err := llm.NewProvider(llm.Config{Format: format, BaseURL: resolved, APIKey: key, Model: name, HTTPClient: &http.Client{Timeout: 15 * time.Minute}})
	if err != nil {
		return err
	}
	policy := supervisor.Policy{Idle: idle, Attempts: retries}

	// The solver drives the same engine pipeline per challenge, with its own
	// board/state under root/<unique_code>/.
	solver := tsecbench.Solvers{
		MaxRounds: rounds,
		Platform:  client,
		OpenChallenge: func(workDir string, c tsecbench.Challenge, addrs []string) (core.Agent, func(), error) {
			board, err := core.OpenBoard(filepath.Join(workDir, "board.db"))
			if err != nil {
				return nil, nil, err
			}
			p := executor.NewToolProvider(executor.Config{Adaptive: true, MaxTurns: slice, MemoryBoard: board, Policy: policy, Provider: prov, WorkDir: workDir, Tools: selected, BashEnv: []string{"BENCHMARK_TOKEN=", "TS_LLM_KEY="}, ContextWindow: window, MaxTokens: 8192})
			agent := &workflow.Agent{Adaptive: true, Backend: tsecbench.Backend{Client: client, Code: c.UniqueCode, Journal: board}, Policy: policy, ControlInterval: controlEvery, DisableControl: noControl, Board: board, Provider: p, Executor: p.Executor, Root: workDir, MaxWorkers: workers, MaxRounds: rounds}
			return agent, func() { _ = board.Close() }, nil
		},
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var onlyCodes []string
	for _, c := range strings.Split(only, ",") {
		if c = strings.TrimSpace(c); c != "" {
			onlyCodes = append(onlyCodes, c)
		}
	}
	o := &tsecbench.Orchestrator{Client: client, Solver: solver, Opts: tsecbench.Options{
		Concurrency: concurrency, Root: root, Only: onlyCodes, Hint: hint, Revisits: revisits, StartupTimeout: startup,
	}}
	sum, err := o.Run(ctx)
	if err != nil {
		return err
	}
	out, _ := tsecbench.MarshalSummary(sum)
	fmt.Println(string(out))
	fmt.Fprintf(os.Stderr, "benchmark: %d completed, %d failed, %d skipped, %d paused\n", sum.Completed, sum.Failed, sum.Skipped, sum.Paused)
	if sum.Failed > 0 || sum.Paused > 0 {
		return fmt.Errorf("%d challenge(s) failed or remain unconfirmed", sum.Failed+sum.Paused)
	}
	return nil
}

// writePentestReport renders the assessment to <state>.report.md next to the
// run state, so the deliverable sits with its evidence.
func writePentestReport(dbPath string, task core.Task, started time.Time) error {
	board, err := core.OpenBoard(dbPath)
	if err != nil {
		return err
	}
	defer board.Close()
	ctx := context.Background()
	findings, err := board.ListFindings(ctx)
	if err != nil {
		return err
	}
	facts, err := board.ListFacts(ctx)
	if err != nil {
		return err
	}
	md := report.Render(report.Document{
		Task: task, Findings: findings, Facts: facts,
		StartedAt: started, EndedAt: time.Now(),
	})
	out := strings.TrimSuffix(dbPath, ".db") + ".report.md"
	if err := os.WriteFile(out, []byte(md), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "report written: %s (%d findings)\n", out, len(findings))
	return nil
}

// serveUI starts the read-only assessment console for an existing run.
func serveUI(addr, taskPath, statePath string, allowLaunch bool, window, workers, rounds int, idle time.Duration, retries int, control time.Duration, noCtl bool, toolSet string) error {
	if taskPath == "" {
		return errors.New("-ui requires -task")
	}
	b, err := os.ReadFile(taskPath)
	if err != nil {
		return err
	}
	var task core.Task
	if err := json.Unmarshal(b, &task); err != nil {
		return err
	}
	state := statePath
	if state == "" {
		state = filepath.Join(filepath.Dir(taskPath), "run", "state.json")
	}
	state, err = filepath.Abs(state)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	root := filepath.Join(filepath.Dir(state), "work")
	var launch func(context.Context, core.Task) error
	if allowLaunch {
		// Launching from the page starts a real assessment, so it is opt-in:
		// a read-only console must not be able to spend tokens by accident.
		launch = func(lctx context.Context, t core.Task) error {
			go func() {
				if _, err := startRun(context.WithoutCancel(lctx), t, launchConfig{
					state: state, root: root, window: window, workers: workers, rounds: rounds,
					idle: idle, retries: retries, control: control, noCtl: noCtl, tools: toolSet,
				}); err != nil {
					fmt.Fprintln(os.Stderr, "launched run failed:", err)
				}
			}()
			return nil
		}
	}
	// A run may have written its board beside either the state path itself or
	// its ".simulation" variant; pick whichever actually exists so the console
	// shows real data instead of an empty board.
	db := state + ".db"
	if _, err := os.Stat(db); err != nil {
		if _, err := os.Stat(state + ".simulation.db"); err == nil {
			db = state + ".simulation.db"
		}
	}
	return server.New(server.Config{Addr: addr, StateDB: db, Task: task, Launch: launch}).ListenAndServe(ctx)
}

// launchConfig carries everything needed to start one assessment run.
type launchConfig struct {
	state   string
	root    string
	window  int
	workers int
	rounds  int
	idle    time.Duration
	retries int
	control time.Duration
	noCtl   bool
	tools   string
}

// startRun builds the agent for one task and runs it to completion. It is the
// single place a real (non-simulated) run is constructed, so the CLI and the
// UI's launch endpoint share identical behaviour.
func startRun(ctx context.Context, task core.Task, cfg launchConfig) (core.State, error) {
	key := os.Getenv("TS_LLM_KEY")
	endpoint := firstNonEmpty(os.Getenv("TS_LLM_BASE_URL"))
	name := os.Getenv("TS_LLM_MODEL")
	if key == "" || endpoint == "" || name == "" {
		return core.State{}, fmt.Errorf("TS_LLM_KEY, TS_LLM_BASE_URL and TS_LLM_MODEL are required")
	}
	resolved, format, err := modelconfig.Runtime(endpoint)
	if err != nil {
		return core.State{}, err
	}
	prov, err := llm.NewProvider(llm.Config{Format: format, BaseURL: resolved, APIKey: key, Model: name, HTTPClient: &http.Client{Timeout: 15 * time.Minute}})
	if err != nil {
		return core.State{}, err
	}
	var selected []tool.CoreTool
	switch cfg.tools {
	case "files":
		selected = executor.FileTools()
	default:
		selected = executor.AllTools()
	}
	policy := supervisor.Policy{Idle: cfg.idle, Attempts: cfg.retries}
	if err := os.MkdirAll(cfg.root, 0o700); err != nil {
		return core.State{}, err
	}
	board, err := core.OpenBoard(cfg.state + ".db")
	if err != nil {
		return core.State{}, err
	}
	defer board.Close()
	p := executor.NewToolProvider(executor.Config{MemoryBoard: board, Policy: policy, Provider: prov,
		WorkDir: cfg.root, Tools: selected, Pentest: task.IsPentest(), ContextWindow: cfg.window, MaxTokens: 8192})
	agent := &workflow.Agent{Policy: policy, ControlInterval: cfg.control, DisableControl: cfg.noCtl,
		Board: board, Provider: p, Executor: p.Executor, Root: cfg.root, MaxWorkers: cfg.workers, MaxRounds: cfg.rounds}
	return (core.Engine{Agent: agent, StatePath: cfg.state}).Run(ctx, task)
}
