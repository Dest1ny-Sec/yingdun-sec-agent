package core

import "context"

// RecoverClaims is only called under Engine's exclusive run lock, after task identity validation.
func (b *SQLiteBoard) RecoverClaims(ctx context.Context) error {
	_, err := b.db.ExecContext(ctx, `UPDATE intents SET status='open',worker='',claimed_at=NULL WHERE status='claimed'`)
	return err
}
