package trader

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// traderPartitionTimeCols is the fixed allowlist for tables that may be
// monthly RANGE-partitioned after migration 000054. Write paths call
// ensureTraderPartition so a historical backfill can recreate a month that
// partition-drop retention already pruned (full lookback is 365d while the
// retention windows are 14d/30d).
var traderPartitionTimeCols = map[string]string{
	"trader_fill_buffer":  "filled_at",
	"trader_trades":       "closed_at",
	"trader_wallet_event": "occurred_at",
}

// ensureTraderPartition makes sure the monthly partition covering t exists.
// It is a no-op for an absent or non-partitioned table (pre-000054 schema).
// Positive results are cached in-process per (table, month) to avoid a DB
// check on every write; unknown months fall back to the DB check/create.
func (r *Repository) ensureTraderPartition(ctx context.Context, table string, t time.Time) error {
	return r.ensureTraderPartitionWith(ctx, r.pool, table, t)
}

func (r *Repository) ensureTraderPartitionWith(ctx context.Context, q sqlQueryer, table string, t time.Time) error {
	if _, ok := traderPartitionTimeCols[table]; !ok {
		return fmt.Errorf("ensure partition: unsupported table %q", table)
	}
	t = t.UTC()
	month := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	if month.IsZero() {
		return nil
	}
	key := table + "|" + month.Format("200601")
	r.partitionMu.Lock()
	if r.partitionCache == nil {
		r.partitionCache = map[string]struct{}{}
	}
	_, cached := r.partitionCache[key]
	r.partitionMu.Unlock()
	if cached {
		return nil
	}
	name := table + "_" + month.Format("200601")
	var exists bool
	if err := q.QueryRow(ctx,
		`SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists); err != nil {
		return err
	}
	if exists {
		r.cacheTraderPartition(key)
		return nil
	}
	var kind string
	err := q.QueryRow(ctx,
		`SELECT relkind FROM pg_class WHERE oid = to_regclass($1)`, table).Scan(&kind)
	if err == pgx.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if kind != "p" {
		return nil
	}
	next := month.AddDate(0, 1, 0)
	query := fmt.Sprintf(
		`CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM (%s) TO (%s)`,
		pgx.Identifier{name}.Sanitize(),
		pgx.Identifier{table}.Sanitize(),
		quoteTraderPartitionBound(month),
		quoteTraderPartitionBound(next))
	if _, err := q.Exec(ctx, query); err != nil {
		// A concurrent writer may have created it between the check and here.
		var nowExists bool
		if checkErr := q.QueryRow(ctx,
			`SELECT to_regclass($1) IS NOT NULL`, name).Scan(&nowExists); checkErr == nil && nowExists {
			r.cacheTraderPartition(key)
			return nil
		}
		return err
	}
	r.cacheTraderPartition(key)
	return nil
}

func (r *Repository) cacheTraderPartition(key string) {
	r.partitionMu.Lock()
	if r.partitionCache == nil {
		r.partitionCache = map[string]struct{}{}
	}
	r.partitionCache[key] = struct{}{}
	r.partitionMu.Unlock()
}

func quoteTraderPartitionBound(t time.Time) string {
	return "'" + t.UTC().Format("2006-01-02 15:04:05+00") + "'"
}
