package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	_ "modernc.org/sqlite" // pure-Go sqlite driver, no cgo
)

// SQLiteBoard is a local, in-process Board backed by a single SQLite file.
// It is the distilled yingdun board without the HTTP backend: the same CAS
// semantics (claim race -> ErrIntentClaimed, conclude as one transaction),
// owned entirely by the engine process.
type SQLiteBoard struct {
	db *sql.DB
}

const schema = `
CREATE TABLE IF NOT EXISTS facts (
	id          TEXT PRIMARY KEY,
	description TEXT NOT NULL,
	source      TEXT NOT NULL DEFAULT '',
	kind        TEXT NOT NULL DEFAULT 'info',
	confidence  REAL NOT NULL DEFAULT 0.5,
	created_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_facts_created ON facts(created_at);

CREATE TABLE IF NOT EXISTS intents (
	id           TEXT PRIMARY KEY,
	from_facts   TEXT NOT NULL DEFAULT '[]',
	description  TEXT NOT NULL,
	creator      TEXT NOT NULL DEFAULT '',
	worker       TEXT NOT NULL DEFAULT '',
	status       TEXT NOT NULL DEFAULT 'open',
	to_fact_id   TEXT NOT NULL DEFAULT '',
	created_at   INTEGER NOT NULL,
	claimed_at   INTEGER,
	concluded_at INTEGER
);
CREATE INDEX IF NOT EXISTS idx_intents_status ON intents(status);

CREATE TABLE IF NOT EXISTS checkpoints (
	phase      TEXT PRIMARY KEY,
	payload    BLOB NOT NULL,
	updated_at INTEGER NOT NULL
);
`

// OpenBoard opens (creating if needed) a SQLite board at path. The caller
// owns Close. "file::memory:?cache=shared" or ":memory:" gives an in-memory
// board for tests.
func OpenBoard(path string) (*SQLiteBoard, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	// A single writer keeps the CAS UPDATEs race-free under SQLite's
	// default serialized mode; exactly one connection is enough.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate board: %w", err)
	}
	board := &SQLiteBoard{db: db}
	if err := board.migrateRuntime(); err != nil {
		db.Close()
		return nil, err
	}
	return board, nil
}

func (b *SQLiteBoard) Close() error { return b.db.Close() }

// --- Facts ---

func (b *SQLiteBoard) CreateFact(ctx context.Context, d Fact) (string, error) {
	if d.ID == "" {
		d.ID = newID()
	}
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now().UTC()
	}
	if d.Kind == "" {
		d.Kind = "info"
	}
	if d.Confidence == 0 {
		d.Confidence = 0.5
	}
	_, err := b.db.ExecContext(ctx,
		`INSERT INTO facts (id, description, source, kind, confidence, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		d.ID, d.Description, d.Source, d.Kind, d.Confidence, d.CreatedAt.UnixMilli())
	return d.ID, err
}

func (b *SQLiteBoard) ListFacts(ctx context.Context) ([]Fact, error) {
	rows, err := b.db.QueryContext(ctx,
		`SELECT id, description, source, kind, confidence, created_at FROM facts ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Fact, 0)
	for rows.Next() {
		var f Fact
		var ms int64
		if err := rows.Scan(&f.ID, &f.Description, &f.Source, &f.Kind, &f.Confidence, &ms); err != nil {
			return nil, err
		}
		f.CreatedAt = time.UnixMilli(ms).UTC()
		out = append(out, f)
	}
	return out, rows.Err()
}

// --- Intents ---

func (b *SQLiteBoard) CreateIntent(ctx context.Context, i Intent) (string, error) {
	if i.ID == "" {
		i.ID = newID()
	}
	if i.CreatedAt.IsZero() {
		i.CreatedAt = time.Now().UTC()
	}
	if i.Status == "" {
		i.Status = IntentOpen
	}
	from := jsonText(i.FromFacts)
	_, err := b.db.ExecContext(ctx,
		`INSERT INTO intents (id, from_facts, depends_on, acceptance, requires, description, creator, worker, status, to_fact_id, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		i.ID, from, jsonText(i.DependsOn), jsonText(i.Acceptance), jsonText(i.Requires), i.Description, i.Creator, i.Worker, i.Status, i.ToFactID, i.CreatedAt.UnixMilli())
	return i.ID, err
}

func (b *SQLiteBoard) GetIntent(ctx context.Context, id string) (Intent, error) {
	row := b.db.QueryRowContext(ctx,
		`SELECT id, from_facts, depends_on, acceptance, requires, description, creator, worker, status, to_fact_id, created_at, claimed_at, concluded_at FROM intents WHERE id = ?`, id)
	return scanIntent(row)
}

func (b *SQLiteBoard) ListIntents(ctx context.Context) ([]Intent, error) {
	rows, err := b.db.QueryContext(ctx,
		`SELECT id, from_facts, depends_on, acceptance, requires, description, creator, worker, status, to_fact_id, created_at, claimed_at, concluded_at FROM intents ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Intent, 0)
	for rows.Next() {
		i, err := scanIntent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func (b *SQLiteBoard) OpenIntents(ctx context.Context) ([]Intent, error) {
	rows, err := b.db.QueryContext(ctx,
		`SELECT id, from_facts, depends_on, acceptance, requires, description, creator, worker, status, to_fact_id, created_at, claimed_at, concluded_at FROM intents WHERE status IN ('open','claimed') ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Intent, 0)
	for rows.Next() {
		i, err := scanIntent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// Claim is a CAS: only an open, unclaimed intent can be claimed. A race
// loser gets ErrIntentClaimed — the same observable as yingdun's HTTP 409.
func (b *SQLiteBoard) Claim(ctx context.Context, id, worker string) error {
	res, err := b.db.ExecContext(ctx,
		`UPDATE intents SET worker = ?, status = ?, claimed_at = ? WHERE id = ? AND status = ? AND worker = '' AND NOT EXISTS (SELECT 1 FROM json_each(intents.depends_on) AS dep WHERE NOT EXISTS (SELECT 1 FROM intents AS p WHERE p.id=dep.value AND p.status='concluded')) AND NOT EXISTS(SELECT 1 FROM json_each(intents.from_facts) AS f WHERE NOT EXISTS(SELECT 1 FROM facts WHERE facts.id=f.value))`,
		worker, IntentClaimed, time.Now().UTC().UnixMilli(), id, IntentOpen)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrIntentClaimed
	}
	return nil
}

// Release returns a claimed intent to open (worker gave up before
// concluding). This is what prevents a crash from stranding "claimed"
// intents forever.
func (b *SQLiteBoard) Release(ctx context.Context, id, worker string) error {
	res, err := b.db.ExecContext(ctx,
		`UPDATE intents SET worker = '', status = ? WHERE id = ? AND worker = ? AND status = 'claimed'`,
		IntentOpen, id, worker)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (b *SQLiteBoard) Fail(ctx context.Context, id, worker string) error {
	res, err := b.db.ExecContext(ctx,
		`UPDATE intents SET status = ?, concluded_at = ? WHERE id = ? AND worker = ? AND status = 'claimed'`,
		IntentFailed, time.Now().UTC().UnixMilli(), id, worker)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Conclude atomically resolves the intent and writes its fact in one
// transaction, so the graph can never show an intent pointing at a missing
// fact. Only the owning worker may conclude.
func (b *SQLiteBoard) Conclude(ctx context.Context, id, worker, description string) (*Fact, error) {
	f := &Fact{
		ID:          newID(),
		Description: description,
		Source:      "intent:" + id,
		Kind:        "info",
		Confidence:  0.5,
		CreatedAt:   time.Now().UTC(),
	}
	now := time.Now().UTC()
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx,
		`UPDATE intents SET status = ?, to_fact_id = ?, concluded_at = ? WHERE id = ? AND worker = ? AND status = 'claimed' AND NOT EXISTS(SELECT 1 FROM messages WHERE messages.intent_id=intents.id AND delivered<2)`,
		IntentConcluded, f.ID, now.UnixMilli(), id, worker)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM messages WHERE intent_id=? AND delivered<2`, id).Scan(&count); err != nil {
			return nil, err
		}
		if count > 0 {
			return nil, ErrControlsPending
		}
		return nil, ErrNotFound
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO facts (id, description, source, kind, confidence, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		f.ID, f.Description, f.Source, f.Kind, f.Confidence, f.CreatedAt.UnixMilli()); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return f, nil
}

// --- Checkpoints ---

func (b *SQLiteBoard) SetCheckpoint(ctx context.Context, phase string, payload []byte) error {
	_, err := b.db.ExecContext(ctx,
		`INSERT INTO checkpoints (phase, payload, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(phase) DO UPDATE SET payload = excluded.payload, updated_at = excluded.updated_at`,
		phase, payload, time.Now().UTC().UnixMilli())
	return err
}

func (b *SQLiteBoard) GetCheckpoint(ctx context.Context, phase string) (Checkpoint, error) {
	var c Checkpoint
	var ms int64
	err := b.db.QueryRowContext(ctx,
		`SELECT phase, payload, updated_at FROM checkpoints WHERE phase = ?`, phase).
		Scan(&c.Phase, &c.Payload, &ms)
	if err == sql.ErrNoRows {
		return Checkpoint{}, ErrNotFound
	}
	if err != nil {
		return Checkpoint{}, err
	}
	c.UpdatedAt = time.UnixMilli(ms).UTC()
	return c, nil
}

// --- Graph ---

func (b *SQLiteBoard) Graph(ctx context.Context) (Graph, error) {
	facts, err := b.ListFacts(ctx)
	if err != nil {
		return Graph{}, err
	}
	intents, err := b.ListIntents(ctx)
	if err != nil {
		return Graph{}, err
	}
	rows, err := b.db.QueryContext(ctx, `SELECT phase, payload, updated_at FROM checkpoints ORDER BY phase ASC`)
	if err != nil {
		return Graph{}, err
	}
	defer rows.Close()
	cps := make([]Checkpoint, 0)
	for rows.Next() {
		var c Checkpoint
		var ms int64
		if err := rows.Scan(&c.Phase, &c.Payload, &ms); err != nil {
			return Graph{}, err
		}
		c.UpdatedAt = time.UnixMilli(ms).UTC()
		cps = append(cps, c)
	}
	return Graph{Facts: facts, Intents: intents, Checkpoints: cps}, rows.Err()
}

// --- helpers ---

func scanIntent(row interface{ Scan(...any) error }) (Intent, error) {
	var i Intent
	var fromJSON, dependsJSON, acceptJSON, requiresJSON string
	var createdMs int64
	var claimedMs, conclMs sql.NullInt64
	err := row.Scan(&i.ID, &fromJSON, &dependsJSON, &acceptJSON, &requiresJSON, &i.Description, &i.Creator, &i.Worker,
		&i.Status, &i.ToFactID, &createdMs, &claimedMs, &conclMs)
	if err != nil {
		return Intent{}, err
	}
	_ = json.Unmarshal([]byte(fromJSON), &i.FromFacts)
	_ = json.Unmarshal([]byte(dependsJSON), &i.DependsOn)
	_ = json.Unmarshal([]byte(acceptJSON), &i.Acceptance)
	_ = json.Unmarshal([]byte(requiresJSON), &i.Requires)
	if i.FromFacts == nil {
		i.FromFacts = []string{}
	}
	i.CreatedAt = time.UnixMilli(createdMs).UTC()
	if claimedMs.Valid {
		t := time.UnixMilli(claimedMs.Int64).UTC()
		i.ClaimedAt = &t
	}
	if conclMs.Valid {
		t := time.UnixMilli(conclMs.Int64).UTC()
		i.ConcludedAt = &t
	}
	return i, nil
}
