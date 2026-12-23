package core

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// UnappliedControls includes durably delivered messages not yet explicitly applied.
// delivered: 0=queued, 1=staged in a checkpoint, 2=application acknowledged.
func (b *SQLiteBoard) UnappliedControls(ctx context.Context, id string) ([]Message, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT id,intent_id,kind,body FROM messages WHERE intent_id=? AND delivered<2 ORDER BY id`, id)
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

// StageControls commits checkpoints and delivery markers together. Application is a separate action.
func (b *SQLiteBoard) StageControls(ctx context.Context, id string) ([]Message, error) {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id,intent_id,kind,body FROM messages WHERE intent_id=? AND delivered<2 ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	out := []Message{}
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.IntentID, &m.Kind, &m.Body); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, m)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for _, m := range out {
		data, _ := json.Marshal(m)
		if _, err := tx.ExecContext(ctx, `INSERT INTO checkpoints(phase,payload,updated_at)VALUES(?,?,?) ON CONFLICT(phase) DO NOTHING`, fmt.Sprintf("control:%s:%d", id, m.ID), data, time.Now().UTC().UnixMilli()); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE messages SET delivered=1 WHERE id=? AND intent_id=? AND delivered=0`, m.ID, id); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

// ApplyControls is intent-scoped and atomic; acking a message does not prove semantic correctness.
func (b *SQLiteBoard) ApplyControls(ctx context.Context, id string, ids []int64) error {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, messageID := range ids {
		var state int
		if err := tx.QueryRowContext(ctx, `SELECT delivered FROM messages WHERE id=? AND intent_id=?`, messageID, id).Scan(&state); err != nil {
			return fmt.Errorf("control does not belong to this intent: %w", err)
		}
		if state == 0 {
			return fmt.Errorf("control %d must be read before acknowledgement", messageID)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE messages SET delivered=2 WHERE id=? AND intent_id=?`, messageID, id); err != nil {
			return err
		}
	}
	if len(ids) > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO events(at,kind,intent_id,detail)VALUES(?,?,?,?)`, time.Now().UTC().Format(time.RFC3339Nano), "control_applied", id, fmt.Sprint(ids)); err != nil {
			return err
		}
	}
	return tx.Commit()
}
