package main

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIHelper(t *testing.T) {
	if os.Getenv("DESTINY_CLI_TEST") != "1" {
		return
	}
	index := 0
	for i, s := range os.Args {
		if s == "--" {
			index = i + 1
			break
		}
	}
	os.Args = append([]string{"destiny-agent"}, os.Args[index:]...)
	flag.CommandLine = flag.NewFlagSet("destiny-agent", flag.ExitOnError)
	if err := run(); err != nil {
		_, _ = os.Stderr.WriteString(err.Error())
		os.Exit(1)
	}
	os.Exit(0)
}
func invokeCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestCLIHelper$", "--"}, args...)...)
	cmd.Env = append(os.Environ(), "DESTINY_CLI_TEST=1", "TS_LLM_KEY=")
	out, err := cmd.CombinedOutput()
	return string(out), err
}
func TestNoImplicitSimulationAndDemoStateIsolation(t *testing.T) {
	dir := t.TempDir()
	task := filepath.Join(dir, "task.json")
	state := filepath.Join(dir, "state.json")
	if err := os.WriteFile(task, []byte(`{"objective":"task","acceptance":["condition"],"submission":"delivery"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := invokeCLI(t, "-task", task, "-state", state); err == nil || !strings.Contains(out, "choose exactly one") {
		t.Fatal(out, err)
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatal("default run created production state", err)
	}
	if out, err := invokeCLI(t, "-task", task, "-state", state, "-demo"); err != nil || !strings.Contains(out, "SIMULATION") {
		t.Fatal(out, err)
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatal("demo polluted production state", err)
	}
	if _, err := os.Stat(state + ".simulation"); err != nil {
		t.Fatal(err)
	}
	if out, err := invokeCLI(t, "-task", task, "-state", state, "-llm"); err == nil || !strings.Contains(out, "TS_LLM_KEY is required") {
		t.Fatal("live run reused fake completion", out, err)
	}
}
