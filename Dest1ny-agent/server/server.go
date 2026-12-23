// Package server exposes a minimal read-mostly web UI over a run's board.
//
// It is deliberately small: one page, no build step, embedded in the binary.
// The point is to make a run inspectable while it is happening and after it
// finishes — tasks, findings, the fact trail, and the generated report — not
// to rebuild a full platform console.
package server

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/destiny/destiny-agent/core"
	"github.com/destiny/destiny-agent/report"
)

//go:embed static
var staticFS embed.FS

// Config configures the UI server.
type Config struct {
	// Addr is the listen address, e.g. "127.0.0.1:8787".
	Addr string
	// StateDB is the board SQLite path for the run being inspected.
	StateDB string
	// Task is the task the run belongs to (used by the report view).
	Task core.Task
	// Launch, when non-nil, starts a new assessment run from a posted task.
	// It returns once started; the UI polls the board for progress.
	Launch func(ctx context.Context, t core.Task) error
}

// Server serves the UI and a small JSON API.
type Server struct {
	cfg Config
}

// New builds a server.
func New(cfg Config) *Server {
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:8787"
	}
	return &Server{cfg: cfg}
}

// Handler returns the HTTP handler (separated for tests).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	sub, err := fs.Sub(staticFS, "static")
	if err == nil {
		mux.Handle("/", http.FileServer(http.FS(sub)))
	}

	mux.HandleFunc("/api/state", s.handleState)
	mux.HandleFunc("/api/findings", s.handleFindings)
	mux.HandleFunc("/api/facts", s.handleFacts)
	mux.HandleFunc("/api/report", s.handleReport)
	mux.HandleFunc("/api/launch", s.handleLaunch)
	return mux
}

// ListenAndServe blocks until the server stops.
func (s *Server) ListenAndServe(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.cfg.Addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	fmt.Fprintf(os.Stderr, "UI: http://%s\n", ln.Addr())
	err = srv.Serve(ln)
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

// snapshot is the read model the UI polls.
type snapshot struct {
	Task      core.Task      `json:"task"`
	CanLaunch bool           `json:"can_launch"`
	Findings  []core.Finding `json:"findings"`
	Facts     []core.Fact    `json:"facts"`
	Confirmed int            `json:"confirmed"`
	Dismissed int            `json:"dismissed"`
	Pending   int            `json:"pending"`
	State     *core.State    `json:"state,omitempty"`
	UpdatedAt time.Time      `json:"updated_at"`
}

func (s *Server) read(ctx context.Context) (snapshot, error) {
	board, err := core.OpenBoard(s.cfg.StateDB)
	if err != nil {
		return snapshot{}, err
	}
	defer board.Close()

	findings, err := board.ListFindings(ctx)
	if err != nil {
		return snapshot{}, err
	}
	facts, err := board.ListFacts(ctx)
	if err != nil {
		return snapshot{}, err
	}
	snap := snapshot{Task: s.cfg.Task, CanLaunch: s.cfg.Launch != nil,
		Findings: findings, Facts: facts, UpdatedAt: time.Now()}
	for _, f := range findings {
		switch f.Status {
		case core.FindingConfirmed:
			snap.Confirmed++
		case core.FindingDismissed:
			snap.Dismissed++
		default:
			snap.Pending++
		}
	}
	// The engine state file sits next to the board.
	if data, err := os.ReadFile(strings.TrimSuffix(s.cfg.StateDB, ".db")); err == nil {
		var st core.State
		if json.Unmarshal(data, &st) == nil {
			snap.State = &st
		}
	}
	sort.SliceStable(snap.Findings, func(i, j int) bool {
		return severityRank(snap.Findings[i].Severity) < severityRank(snap.Findings[j].Severity)
	})
	return snap, nil
}

func severityRank(s string) int {
	switch s {
	case core.SeverityCritical:
		return 0
	case core.SeverityHigh:
		return 1
	case core.SeverityMedium:
		return 2
	case core.SeverityLow:
		return 3
	default:
		return 4
	}
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	snap, err := s.read(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, snap)
}

func (s *Server) handleFindings(w http.ResponseWriter, r *http.Request) {
	snap, err := s.read(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, snap.Findings)
}

func (s *Server) handleFacts(w http.ResponseWriter, r *http.Request) {
	snap, err := s.read(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, snap.Facts)
}

func (s *Server) handleReport(w http.ResponseWriter, r *http.Request) {
	snap, err := s.read(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	md := report.Render(report.Document{
		Task: snap.Task, Findings: snap.Findings, Facts: snap.Facts,
		StartedAt: time.Now(), EndedAt: snap.UpdatedAt,
	})
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	_, _ = w.Write([]byte(md))
}

func (s *Server) handleLaunch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	if s.cfg.Launch == nil {
		http.Error(w, "launching is not configured for this server", http.StatusNotImplemented)
		return
	}
	var task core.Task
	if err := json.NewDecoder(r.Body).Decode(&task); err != nil {
		http.Error(w, "invalid task JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.cfg.Launch(r.Context(), task); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]string{"status": "started"})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	http.Error(w, err.Error(), http.StatusInternalServerError)
}
