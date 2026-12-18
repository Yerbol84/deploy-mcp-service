package ledger

import "context"

// Counts — число продуктов и открытых операций (для панели и аудита бот-запросов).
func (l *Ledger) Counts(ctx context.Context) (products, openOps int64) {
	_ = l.db.QueryRowContext(ctx, `SELECT count(*) FROM products`).Scan(&products)
	_ = l.db.QueryRowContext(ctx, `SELECT count(*) FROM operations WHERE status IN ('QUEUED','RUNNING','NEEDS_HUMAN')`).Scan(&openOps)
	return products, openOps
}
