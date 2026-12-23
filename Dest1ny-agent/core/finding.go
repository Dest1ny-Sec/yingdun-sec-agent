package core

import (
	"context"
	"strings"
	"time"
)

// Finding lifecycle. A worker records a finding as pending; the verifier
// either confirms it (demonstrated impact) or dismisses it (a phenomenon
// mistaken for a vulnerability).
const (
	FindingPending   = "pending"
	FindingConfirmed = "confirmed"
	FindingDismissed = "dismissed"
)

// Severity follows SRC norms. A configuration weakness is at most Low; only
// demonstrated data access / auth bypass / code execution is High or Critical.
const (
	SeverityCritical = "critical"
	SeverityHigh     = "high"
	SeverityMedium   = "medium"
	SeverityLow      = "low"
	SeverityInfo     = "info"
)

// Finding is one reported vulnerability. It is deliberately explicit about
// evidence: a finding without a reproduction and a demonstrable impact is a
// phenomenon, not a vulnerability, and must not survive verification.
type Finding struct {
	ID           string    `json:"id"`
	Title        string    `json:"title"`
	Severity     string    `json:"severity"`
	Status       string    `json:"status"`
	Target       string    `json:"target"`
	Category     string    `json:"category,omitempty"` // injection / authz / ssrf / ...
	Evidence     string    `json:"evidence"`           // request -> response observed
	Impact       string    `json:"impact"`             // what an attacker actually gains
	Reproduction string    `json:"reproduction"`       // numbered replay steps
	Fix          string    `json:"recommendation,omitempty"`
	Confidence   float64   `json:"confidence,omitempty"`
	Reason       string    `json:"reason,omitempty"` // verifier's verdict rationale
	ReplayOK     bool      `json:"replay_ok,omitempty"`
	ReplayNote   string    `json:"replay_note,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

// ValidSeverity reports whether s is one of the accepted severity labels.
func ValidSeverity(s string) bool {
	switch s {
	case SeverityCritical, SeverityHigh, SeverityMedium, SeverityLow, SeverityInfo:
		return true
	}
	return false
}

// CreateFinding stores a finding in the pending state.
func (b *SQLiteBoard) CreateFinding(ctx context.Context, f Finding) (string, error) {
	if f.ID == "" {
		f.ID = newID()
	}
	if f.Status == "" {
		f.Status = FindingPending
	}
	if f.Severity == "" {
		f.Severity = SeverityMedium
	}
	if f.CreatedAt.IsZero() {
		f.CreatedAt = time.Now().UTC()
	}
	_, err := b.db.ExecContext(ctx,
		`INSERT INTO findings (id,title,severity,status,target,category,evidence,impact,reproduction,recommendation,confidence,reason,replay_ok,replay_note,created_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		f.ID, f.Title, f.Severity, f.Status, f.Target, f.Category, f.Evidence, f.Impact,
		f.Reproduction, f.Fix, f.Confidence, f.Reason, boolToInt(f.ReplayOK), f.ReplayNote, f.CreatedAt.UnixMilli())
	return f.ID, err
}

// UpdateFinding applies a verifier verdict.
func (b *SQLiteBoard) UpdateFinding(ctx context.Context, f Finding) error {
	_, err := b.db.ExecContext(ctx,
		`UPDATE findings SET severity=?,status=?,reason=?,replay_ok=?,replay_note=? WHERE id=?`,
		f.Severity, f.Status, f.Reason, boolToInt(f.ReplayOK), f.ReplayNote, f.ID)
	return err
}

// ListFindings returns every finding ordered by creation time.
func (b *SQLiteBoard) ListFindings(ctx context.Context) ([]Finding, error) {
	rows, err := b.db.QueryContext(ctx,
		`SELECT id,title,severity,status,target,category,evidence,impact,reproduction,recommendation,confidence,reason,replay_ok,replay_note,created_at
		 FROM findings ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Finding{}
	for rows.Next() {
		var f Finding
		var replayOK int
		var createdMs int64
		if err := rows.Scan(&f.ID, &f.Title, &f.Severity, &f.Status, &f.Target, &f.Category,
			&f.Evidence, &f.Impact, &f.Reproduction, &f.Fix, &f.Confidence, &f.Reason,
			&replayOK, &f.ReplayNote, &createdMs); err != nil {
			return nil, err
		}
		f.ReplayOK = replayOK != 0
		f.CreatedAt = time.UnixMilli(createdMs).UTC()
		out = append(out, f)
	}
	return out, rows.Err()
}

// PendingFindings returns findings not yet adjudicated.
func (b *SQLiteBoard) PendingFindings(ctx context.Context) ([]Finding, error) {
	all, err := b.ListFindings(ctx)
	if err != nil {
		return nil, err
	}
	out := []Finding{}
	for _, f := range all {
		if f.Status == FindingPending {
			out = append(out, f)
		}
	}
	return out, nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// NormalizeSeverity maps a model-supplied label onto the accepted set.
func NormalizeSeverity(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case SeverityCritical:
		return SeverityCritical
	case SeverityHigh:
		return SeverityHigh
	case SeverityMedium:
		return SeverityMedium
	case SeverityLow:
		return SeverityLow
	default:
		return SeverityInfo
	}
}
