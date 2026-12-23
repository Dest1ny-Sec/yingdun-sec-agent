package core

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

func jsonText(v []string) string {
	if v == nil {
		return "[]"
	}
	b, _ := json.Marshal(v)
	return string(b)
}
func NewID() string { return newID() }
func (b *SQLiteBoard) migrateRuntime() error {
	rows, err := b.db.Query(`PRAGMA table_info(intents)`)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for rows.Next() {
		var id, notnull, pk int
		var name, kind string
		var def any
		if err := rows.Scan(&id, &name, &kind, &notnull, &def, &pk); err != nil {
			rows.Close()
			return err
		}
		have[name] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, name := range []string{"depends_on", "acceptance", "requires"} {
		if !have[name] {
			if _, err := b.db.Exec(`ALTER TABLE intents ADD COLUMN ` + name + ` TEXT NOT NULL DEFAULT '[]'`); err != nil {
				return err
			}
		}
	}
	_, err = b.db.Exec(`CREATE TABLE IF NOT EXISTS findings(
	id TEXT PRIMARY KEY, title TEXT NOT NULL, severity TEXT NOT NULL, status TEXT NOT NULL,
	target TEXT NOT NULL, category TEXT NOT NULL DEFAULT '', evidence TEXT NOT NULL DEFAULT '',
	impact TEXT NOT NULL DEFAULT '', reproduction TEXT NOT NULL DEFAULT '',
	recommendation TEXT NOT NULL DEFAULT '', confidence REAL NOT NULL DEFAULT 0.5,
	reason TEXT NOT NULL DEFAULT '', replay_ok INTEGER NOT NULL DEFAULT 0,
	replay_note TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS events(id INTEGER PRIMARY KEY AUTOINCREMENT,at TEXT NOT NULL,kind TEXT NOT NULL,intent_id TEXT NOT NULL,detail TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS messages(id INTEGER PRIMARY KEY AUTOINCREMENT,intent_id TEXT NOT NULL,kind TEXT NOT NULL,body TEXT NOT NULL,delivered INTEGER NOT NULL DEFAULT 0);`)
	if err != nil {
		return err
	}
	_, err = b.db.Exec(`UPDATE intents SET from_facts='[]' WHERE from_facts='null' OR from_facts=''`)
	return err
}

type Event struct {
	ID                         int64
	At, Kind, IntentID, Detail string
}

func (b *SQLiteBoard) Record(ctx context.Context, kind, id, detail string) error {
	_, err := b.db.ExecContext(ctx, `INSERT INTO events(at,kind,intent_id,detail)VALUES(?,?,?,?)`, time.Now().UTC().Format(time.RFC3339Nano), kind, id, detail)
	return err
}
func (b *SQLiteBoard) Events(ctx context.Context, after int64) ([]Event, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT id,at,kind,intent_id,detail FROM events WHERE id>? ORDER BY id`, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.At, &e.Kind, &e.IntentID, &e.Detail); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

type Message struct {
	ID                   int64
	IntentID, Kind, Body string
}

func (b *SQLiteBoard) Send(ctx context.Context, id, kind, body string) error {
	if kind != "nudge" && kind != "cancel" {
		return fmt.Errorf("invalid control kind")
	}
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM intents WHERE id=?`, id).Scan(&status); err != nil {
		return ErrNotFound
	}
	if status != IntentOpen && status != IntentClaimed {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO messages(intent_id,kind,body)SELECT ?,?,? WHERE NOT EXISTS(SELECT 1 FROM messages WHERE intent_id=? AND kind=? AND body=?)`, id, kind, body, id, kind, body); err != nil {
		return err
	}
	return tx.Commit()

}
func (b *SQLiteBoard) Messages(ctx context.Context, id string) ([]Message, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT id,intent_id,kind,body FROM messages WHERE intent_id=? AND delivered=0 ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.IntentID, &m.Kind, &m.Body); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
func (b *SQLiteBoard) Ack(ctx context.Context, id int64) error {
	_, err := b.db.ExecContext(ctx, `UPDATE messages SET delivered=1 WHERE id=?`, id)
	return err
}

// ValidatePlan rejects missing references and cycles before any step is written.
func ValidatePlan(g Graph, newSteps []Intent) error {
	all := map[string]Intent{}
	facts := map[string]bool{}
	for _, f := range g.Facts {
		facts[f.ID] = true
	}
	for _, s := range g.Intents {
		all[s.ID] = s
	}
	for _, s := range newSteps {
		if s.ID == "" {
			return fmt.Errorf("step ID required")
		}
		if _, ok := all[s.ID]; ok {
			return fmt.Errorf("duplicate step ID")
		}
		all[s.ID] = s
	}
	for _, s := range newSteps {
		for _, id := range s.FromFacts {
			if !facts[id] {
				return fmt.Errorf("missing prerequisite fact %s", id)
			}
		}
		for _, id := range s.DependsOn {
			if _, ok := all[id]; !ok {
				return fmt.Errorf("missing prerequisite step %s", id)
			}
		}
	}
	colors := map[string]int{}
	var visit func(string) error
	visit = func(id string) error {
		if colors[id] == 1 {
			return fmt.Errorf("cyclic step dependencies")
		}
		if colors[id] == 2 {
			return nil
		}
		colors[id] = 1
		for _, dep := range all[id].DependsOn {
			if err := visit(dep); err != nil {
				return err
			}
		}
		colors[id] = 2
		return nil
	}
	for id := range all {
		if err := visit(id); err != nil {
			return err
		}
	}
	return nil
}

func (b *SQLiteBoard) CancelOpen(ctx context.Context, id string) error {
	_, err := b.db.ExecContext(ctx, `UPDATE intents SET status='cancelled' WHERE id=? AND status='open'`, id)
	return err
}

// AddPlan commits all steps together so a crash cannot leave half a dependency graph.
func (b *SQLiteBoard) AddPlan(ctx context.Context, steps []Intent) error {
	g, err := b.Graph(ctx)
	if err != nil {
		return err
	}
	if err := ValidatePlan(g, steps); err != nil {
		return err
	}
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, i := range steps {
		if _, err := tx.ExecContext(ctx, `INSERT INTO intents(id,from_facts,depends_on,acceptance,requires,description,creator,worker,status,to_fact_id,created_at)VALUES(?,?,?,?,?,?,?,'','open','',?)`, i.ID, jsonText(i.FromFacts), jsonText(i.DependsOn), jsonText(i.Acceptance), jsonText(i.Requires), i.Description, i.Creator, time.Now().UTC().UnixMilli()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// PendingActions is the durable unknown-outcome ledger. It does not contain tool arguments or secrets.
func (b *SQLiteBoard) PendingActions(ctx context.Context) (map[string]map[string]int, error) {
	events, err := b.Events(ctx, 0)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]int{}
	for _, e := range events {
		if len(e.Detail) < 6 || e.Detail[:6] != "write:" {
			continue
		}
		if out[e.IntentID] == nil {
			out[e.IntentID] = map[string]int{}
		}
		switch e.Kind {
		case "tool_started":
			out[e.IntentID][e.Detail]++
		case "tool_finished", "tool_error":
			if out[e.IntentID][e.Detail] > 0 {
				out[e.IntentID][e.Detail]--
			}
		case "action_resolved":
			out[e.IntentID][e.Detail] = 0
		}
	}
	for id, items := range out {
		for k, v := range items {
			if v == 0 {
				delete(items, k)
			}
		}
		if len(items) == 0 {
			delete(out, id)
		}
	}
	return out, nil
}

// ResolveAction must only be called after checking the external effect; it authorizes recovery, not replay.
func (b *SQLiteBoard) ResolveAction(ctx context.Context, id, action string) error {
	return b.Record(ctx, "action_resolved", id, action)
}

// FailDependents closes steps whose prerequisite is permanently failed/cancelled.
// The planner may propose an alternative chain; blocked steps are never dispatched.
func (b *SQLiteBoard) FailDependents(ctx context.Context) error {
	for {
		res, err := b.db.ExecContext(ctx, `UPDATE intents SET status='failed' WHERE status='open' AND EXISTS(SELECT 1 FROM json_each(intents.depends_on) AS d JOIN intents AS p ON p.id=d.value WHERE p.status IN ('failed','cancelled'))`)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
	}
}
