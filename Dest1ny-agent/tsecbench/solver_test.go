package tsecbench

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/destiny/destiny-agent/core"
)

// stubAgent writes a fixed flags file when the engine asks for one.
type stubAgent struct {
	body string
	err  error
}

func (s stubAgent) Run(_ context.Context, phase string, req core.Request) (core.Outcome, error) {
	if s.err != nil {
		return core.Outcome{}, s.err
	}
	if phase == "verify" {
		return core.Outcome{Status: "accepted"}, nil
	}
	if phase == "submit" {
		return core.Outcome{Status: "submitted", Receipt: "ok"}, nil
	}
	dest := req.Task.Delivery.Destination
	if err := os.WriteFile(dest, []byte(s.body), 0o644); err != nil {
		return core.Outcome{}, err
	}
	return core.Outcome{Status: "ready", Result: "wrote flags"}, nil
}

func TestSolverWritesFlagsAndReturnsThem(t *testing.T) {
	dir := t.TempDir()
	desc := "通过 SQL 注入读取 flag"
	c := Challenge{UniqueCode: "web_01", Description: &desc, FlagCount: 2}
	s := Solvers{Agent: stubAgent{body: "flag{a}\n\nflag{b}\n# comment\nflag{a}\n"}}
	flags, err := s.Solve(context.Background(), c, []string{"10.0.0.1:80"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(flags) != 2 || flags[0] != "flag{a}" || flags[1] != "flag{b}" {
		t.Fatalf("flags = %v", flags)
	}
}

func TestSolverUsesOpenFactory(t *testing.T) {
	dir := t.TempDir()
	called := false
	s := Solvers{Open: func(workDir string) (core.Agent, func(), error) {
		called = true
		if workDir != dir {
			t.Errorf("workDir = %q", workDir)
		}
		return stubAgent{body: "flag{x}\n"}, func() {}, nil
	}}
	flags, err := s.Solve(context.Background(), Challenge{UniqueCode: "c1"}, nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !called || len(flags) != 1 {
		t.Fatalf("called=%v flags=%v", called, flags)
	}
}

func TestSolverRemovesStaleFlagsFile(t *testing.T) {
	dir := t.TempDir()
	// A previous attempt left a flag behind; the new attempt finds nothing.
	if err := os.WriteFile(filepath.Join(dir, "flags.txt"), []byte("flag{stale}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := Solvers{Agent: stubAgent{body: ""}}
	flags, err := s.Solve(context.Background(), Challenge{UniqueCode: "c1"}, nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(flags) != 0 {
		t.Fatalf("stale flag resubmitted: %v", flags)
	}
}

func TestReadFlagsExtractsEmbeddedFlag(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f.txt")
	body := "答案是 flag{embedded} 找到了\nflag{plain}\n"
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := readFlags(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "flag{embedded}" || got[1] != "flag{plain}" {
		t.Fatalf("readFlags = %v", got)
	}
}

func TestObjectiveMentionsContainerAndFlagCount(t *testing.T) {
	desc := "描述"
	c := Challenge{UniqueCode: "web_01", Description: &desc, FlagCount: 3, Level: 2, Difficulty: "hard"}
	obj := buildObjective(c, []string{"10.0.0.1:8080", "10.0.0.2:22"})
	for _, want := range []string{"web_01", "描述", "flag 数量：3", "10.0.0.1:8080", "10.0.0.2:22", "flags.txt"} {
		if !strings.Contains(obj, want) {
			t.Fatalf("objective missing %q:\n%s", want, obj)
		}
	}
}

func TestFromEnvRequiresBoth(t *testing.T) {
	t.Setenv(EnvBaseURL, "")
	t.Setenv(EnvToken, "")
	if _, err := FromEnv(); err == nil {
		t.Fatal("expected error without env")
	}
	t.Setenv(EnvBaseURL, "https://bench.example")
	t.Setenv(EnvToken, "tok")
	c, err := FromEnv()
	if err != nil || c.BaseURL != "https://bench.example" || c.Token != "tok" {
		t.Fatalf("client = %+v err = %v", c, err)
	}
}
