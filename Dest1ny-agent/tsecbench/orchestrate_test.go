package tsecbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// fakePlatform is a minimal in-memory TSecBench server.
type fakePlatform struct {
	mu        sync.Mutex
	lists     int // how many times List was called
	started   map[string]bool
	closed    map[string]bool
	accepted  map[string]map[string]bool // code -> flag set
	flags     map[string][]string        // code -> known flags
	failStart map[string]bool
	active    int // currently started (for the 3-slot assertion)
	maxActive int
}

func newFake(flags map[string][]string) *fakePlatform {
	return &fakePlatform{
		started: map[string]bool{}, closed: map[string]bool{},
		accepted: map[string]map[string]bool{}, flags: flags, failStart: map[string]bool{},
	}
}

func (f *fakePlatform) handler(t *testing.T) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		code := r.URL.Query().Get("unique_code")
		switch {
		case r.URL.Path == "/openapi/v1/challenges":
			f.lists++
			out := []map[string]any{}
			for c, fl := range f.flags {
				acc := len(f.accepted[c])
				out = append(out, map[string]any{
					"unique_code": c, "flag_count": len(fl), "correct_flag_count": acc,
					"is_completed": acc >= len(fl), "level": 1,
					"container_status": map[bool]string{true: "available", false: "stopped"}[f.started[c] && !f.closed[c]],
					"container_addr":   addrs(f.started[c] && !f.closed[c]),
				})
			}
			writeJSON(w, 200, out)
		case r.URL.Path == "/openapi/v1/challenges/start":
			if f.failStart[code] {
				writeJSON(w, 409, map[string]any{"code": "invalid_state", "message": "too many"})
				return
			}
			if !f.started[code] || f.closed[code] {
				f.started[code] = true
				f.closed[code] = false
				f.active++
				if f.active > f.maxActive {
					f.maxActive = f.active
				}
			}
			writeJSON(w, 200, map[string]any{"unique_code": code, "container_addr": []string{"10.0.0.1:80"}})
		case r.URL.Path == "/openapi/v1/challenges/submit":
			var body struct {
				UniqueCode string `json:"unique_code"`
				Flag       string `json:"flag"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			// unique_code travels in the JSON body for submit, not the query.
			if f.accepted[body.UniqueCode] == nil {
				f.accepted[body.UniqueCode] = map[string]bool{}
			}
			for _, fl := range f.flags[body.UniqueCode] {
				if fl == body.Flag {
					if f.accepted[body.UniqueCode][fl] {
						writeJSON(w, 409, map[string]any{"code": "duplicate", "message": "dup"})
						return
					}
					f.accepted[body.UniqueCode][fl] = true
					writeJSON(w, 200, map[string]any{"correct": true, "awarded": 50,
						"correct_flag_count": len(f.accepted[body.UniqueCode]), "total_flag_count": len(f.flags[body.UniqueCode])})
					return
				}
			}
			writeJSON(w, 200, map[string]any{"correct": false, "awarded": 0})
		case r.URL.Path == "/openapi/v1/challenges/close":
			if f.started[code] && !f.closed[code] {
				f.closed[code] = true
				f.active--
			}
			writeJSON(w, 200, map[string]any{"unique_code": code, "closed": true})
		default:
			http.NotFound(w, r)
		}
	})
}

func addrs(on bool) []string {
	if on {
		return []string{"10.0.0.1:80"}
	}
	return []string{}
}

// solverFunc adapts a function to Solver.
type solverFunc func(context.Context, Challenge, []string, string) ([]string, error)

func (f solverFunc) Solve(c context.Context, ch Challenge, a []string, w string) ([]string, error) {
	return f(c, ch, a, w)
}

func TestOrchestratorSolvesAndCloses(t *testing.T) {
	f := newFake(map[string][]string{"web_01": {"flag{a}", "flag{b}"}})
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()

	o := &Orchestrator{
		Client: New(srv.URL, "tok"),
		Solver: solverFunc(func(_ context.Context, ch Challenge, addrs []string, _ string) ([]string, error) {
			if len(addrs) == 0 {
				return nil, errors.New("no container address")
			}
			return []string{"flag{a}", "flag{b}"}, nil
		}),
		Opts: Options{Root: t.TempDir(), Concurrency: 1},
	}
	sum, err := o.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Completed != 1 || sum.Failed != 0 {
		t.Fatalf("summary = %+v", sum.Results)
	}
	if !sum.Results[0].Closed {
		t.Fatal("container was not closed after a successful solve")
	}
	if f.active != 0 {
		t.Fatalf("active containers = %d, want 0", f.active)
	}
}

// The most important guarantee: a failing solve must still release the
// container, or the 3-slot budget leaks and later challenges cannot start.
func TestContainerClosedOnSolverError(t *testing.T) {
	f := newFake(map[string][]string{"c1": {"flag{x}"}})
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()

	o := &Orchestrator{
		Client: New(srv.URL, "tok"),
		Solver: solverFunc(func(context.Context, Challenge, []string, string) ([]string, error) {
			return nil, errors.New("boom")
		}),
		Opts: Options{Root: t.TempDir()},
	}
	sum, err := o.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Failed != 1 {
		t.Fatalf("expected 1 failure, got %+v", sum.Results)
	}
	if !sum.Results[0].Closed || f.active != 0 {
		t.Fatalf("container leaked on solver error: closed=%v active=%d", sum.Results[0].Closed, f.active)
	}
}

func TestContainerClosedOnCancellation(t *testing.T) {
	f := newFake(map[string][]string{"c1": {"flag{x}"}})
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	o := &Orchestrator{
		Client: New(srv.URL, "tok"),
		Solver: solverFunc(func(context.Context, Challenge, []string, string) ([]string, error) {
			cancel()
			return nil, context.Canceled
		}),
		Opts: Options{Root: t.TempDir()},
	}
	_, _ = o.Run(ctx)
	if f.active != 0 {
		t.Fatalf("container leaked on cancellation: active=%d", f.active)
	}
}

func TestConcurrencyNeverExceedsPlatformCeiling(t *testing.T) {
	flags := map[string][]string{}
	for _, c := range []string{"a", "b", "c", "d", "e"} {
		flags[c] = []string{"flag{" + c + "}"}
	}
	f := newFake(flags)
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()

	o := &Orchestrator{
		Client: New(srv.URL, "tok"),
		Solver: solverFunc(func(_ context.Context, ch Challenge, _ []string, _ string) ([]string, error) {
			time.Sleep(20 * time.Millisecond)
			return []string{"flag{" + ch.UniqueCode + "}"}, nil
		}),
		// Ask for far more concurrency than the platform allows.
		Opts: Options{Root: t.TempDir(), Concurrency: 99},
	}
	if _, err := o.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.maxActive > MaxConcurrentChallenges {
		t.Fatalf("maxActive = %d, platform ceiling is %d", f.maxActive, MaxConcurrentChallenges)
	}
}

func TestDuplicateFlagIsNotAFailure(t *testing.T) {
	f := newFake(map[string][]string{"c1": {"flag{x}"}})
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()
	// Pre-accept the flag so the submit returns `duplicate`.
	f.accepted["c1"] = map[string]bool{"flag{x}": true}

	o := &Orchestrator{
		Client: New(srv.URL, "tok"),
		Solver: solverFunc(func(context.Context, Challenge, []string, string) ([]string, error) {
			return []string{"flag{x}"}, nil
		}),
		Opts: Options{Root: t.TempDir()},
	}
	sum, err := o.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Results[0].Err != nil {
		t.Fatalf("duplicate flagged as error: %v", sum.Results[0].Err)
	}
}

func TestCompletedChallengesAreSkipped(t *testing.T) {
	f := newFake(map[string][]string{"done": {"flag{d}"}, "todo": {"flag{t}"}})
	f.accepted["done"] = map[string]bool{"flag{d}": true}
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()

	o := &Orchestrator{
		Client: New(srv.URL, "tok"),
		Solver: solverFunc(func(_ context.Context, ch Challenge, _ []string, _ string) ([]string, error) {
			return []string{"flag{" + ch.UniqueCode[:1] + "}"}, nil
		}),
		Opts: Options{Root: t.TempDir(), Concurrency: 1},
	}
	sum, err := o.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Skipped != 1 || sum.Completed != 1 {
		t.Fatalf("summary = %+v", sum.Results)
	}
}

func TestOnlyFilter(t *testing.T) {
	f := newFake(map[string][]string{"a": {"flag{a}"}, "b": {"flag{b}"}})
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()

	var solved []string
	o := &Orchestrator{
		Client: New(srv.URL, "tok"),
		Solver: solverFunc(func(_ context.Context, ch Challenge, _ []string, _ string) ([]string, error) {
			solved = append(solved, ch.UniqueCode)
			return nil, nil
		}),
		Opts: Options{Root: t.TempDir(), Only: []string{"b"}},
	}
	if _, err := o.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(solved) != 1 || solved[0] != "b" {
		t.Fatalf("solved = %v, want only b", solved)
	}
}

func TestSanitizeChallengeCode(t *testing.T) {
	for in, want := range map[string]string{
		"web_01": "web_01", "../etc": "___etc", "a/b": "a_b", "": "challenge",
	} {
		if got := sanitize(in); got != want {
			t.Fatalf("sanitize(%q) = %q, want %q", in, got, want)
		}
	}
}
