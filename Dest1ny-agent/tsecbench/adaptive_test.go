package tsecbench

import (
	"context"
	"errors"
	"github.com/destiny/destiny-agent/core"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestPausedTaskGoesBehindFreshTasks(t *testing.T) {
	f := newFake(map[string][]string{"a": {"a"}, "b": {"b"}, "c": {"c"}})
	server := httptest.NewServer(f.handler(t))
	defer server.Close()
	var order []string
	attempt := map[string]int{}
	var mu sync.Mutex
	o := Orchestrator{Client: New(server.URL, "token"), Opts: Options{Root: t.TempDir(), Concurrency: 1, Revisits: 1}, Solver: solverFunc(func(_ context.Context, c Challenge, _ []string, dir string) ([]string, error) {
		mu.Lock()
		defer mu.Unlock()
		order = append(order, c.UniqueCode)
		attempt[c.UniqueCode]++
		if c.UniqueCode == "a" && attempt["a"] == 1 {
			os.WriteFile(filepath.Join(dir, "resume.json"), []byte(`{}`), 0600)
			return nil, &core.Pause{Reason: "no credible route"}
		}
		if c.UniqueCode == "a" {
			if c.ResumeDir == "" {
				t.Fatal("missing resume source")
			}
			if _, err := os.Stat(filepath.Join(c.ResumeDir, "resume.json")); err != nil {
				t.Fatal(err)
			}
		}
		return []string{c.UniqueCode}, nil
	})}
	sum, err := o.Run(context.Background())
	if err != nil || sum.Completed != 3 || !reflect.DeepEqual(order, []string{"a", "b", "c", "a"}) {
		t.Fatalf("%+v %v order=%v", sum, err, order)
	}
	if sum.Results[0].Attempts != 2 || f.maxActive > 1 {
		t.Fatalf("attempts or slots incorrect: %+v", sum)
	}
}
func TestNoRevisitLeavesPausedUnsolved(t *testing.T) {
	f := newFake(map[string][]string{"hard": {"x"}})
	server := httptest.NewServer(f.handler(t))
	defer server.Close()
	o := Orchestrator{Client: New(server.URL, "token"), Opts: Options{Root: t.TempDir()}, Solver: solverFunc(func(context.Context, Challenge, []string, string) ([]string, error) {
		return nil, &core.Pause{Reason: "no hypothesis"}
	})}
	sum, err := o.Run(context.Background())
	if err != nil || sum.Paused != 1 || sum.Completed != 0 || sum.Results[0].Attempts != 1 || !sum.Results[0].Closed {
		t.Fatalf("%+v %v", sum, err)
	}
}
func TestWaitForReadyAndConfirmedRelease(t *testing.T) {
	polls := 0
	closing := false
	closedPolls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/openapi/v1/challenges/start":
			writeJSON(w, 200, map[string]any{"unique_code": "a", "container_addr": []string{}})
		case "/openapi/v1/challenges/close":
			closing = true
			writeJSON(w, 200, map[string]any{"closed": true})
		default:
			status := ContainerPending
			var addresses []string
			if closing {
				closedPolls++
				status = ContainerStopPending
				if closedPolls >= 2 {
					status = ContainerStopped
				}
			} else {
				polls++
				if polls >= 3 {
					status = ContainerAvailable
					addresses = []string{"fresh-address"}
				}
			}
			writeJSON(w, 200, []Challenge{{UniqueCode: "a", ContainerStatus: status, ContainerAddr: addresses}})
		}
	}))
	defer server.Close()
	o := Orchestrator{Client: New(server.URL, "token"), Opts: Options{PollInterval: time.Millisecond, StartupTimeout: time.Second}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	addrs, err := o.startReady(ctx, "a")
	if err != nil || !reflect.DeepEqual(addrs, []string{"fresh-address"}) || polls < 3 {
		t.Fatalf("%v %v", addrs, err)
	}
	if err = o.release(ctx, "a"); err != nil || closedPolls < 2 {
		t.Fatalf("release %v polls=%d", err, closedPolls)
	}
}
func TestUnknownReleaseStopsNewStarts(t *testing.T) {
	starts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/openapi/v1/challenges/start":
			starts++
			writeJSON(w, 200, map[string]any{"container_addr": []string{"addr"}})
		case "/openapi/v1/challenges/close":
			writeJSON(w, 200, map[string]any{"closed": true})
		case "/openapi/v1/challenges":
			if starts == 0 {
				writeJSON(w, 200, []Challenge{{UniqueCode: "a", ContainerStatus: ContainerStopped}, {UniqueCode: "b", ContainerStatus: ContainerStopped}})
			} else {
				writeJSON(w, 500, map[string]string{"code": "permanent_test_failure"})
			}
		}
	}))
	defer server.Close()
	c := New(server.URL, "token")
	c.Attempts = 1
	o := Orchestrator{Client: c, Opts: Options{Root: t.TempDir(), Concurrency: 1}, Solver: solverFunc(func(context.Context, Challenge, []string, string) ([]string, error) { return nil, errors.New("unused") })}
	sum, err := o.Run(context.Background())
	if err != nil || starts != 1 || sum.Failed != 2 {
		t.Fatalf("starts=%d sum=%+v err=%v", starts, sum, err)
	}
}

func TestTransientStartupAndReleaseAreReconciled(t *testing.T) {
	starts, lists := 0, 0
	closing := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/openapi/v1/challenges/start":
			starts++
			if starts == 1 {
				writeJSON(w, 503, map[string]string{"code": CodeResourceUnavailable})
				return
			}
			writeJSON(w, 200, map[string]any{"container_addr": []string{"addr"}})
		case "/openapi/v1/challenges/close":
			closing = true
			writeJSON(w, 200, map[string]bool{"closed": true})
		default:
			status := ContainerAvailable
			if closing {
				lists++
				if lists == 1 {
					writeJSON(w, 503, map[string]string{"code": CodeResourceUnavailable})
					return
				}
				status = ContainerStopped
			}
			writeJSON(w, 200, []Challenge{{UniqueCode: "a", ContainerStatus: status, ContainerAddr: []string{"addr"}}})
		}
	}))
	defer server.Close()
	c := New(server.URL, "test")
	c.Attempts = 1
	o := Orchestrator{Client: c, Opts: Options{StartupTimeout: time.Second, PollInterval: time.Millisecond}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := o.startReady(ctx, "a"); err != nil || starts != 2 {
		t.Fatalf("startup %v starts=%d", err, starts)
	}
	if err := o.release(ctx, "a"); err != nil || lists != 2 {
		t.Fatalf("release %v lists=%d", err, lists)
	}
}
