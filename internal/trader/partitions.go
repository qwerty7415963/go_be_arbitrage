package trader

import (
	"context"
	"fmt"
	"strings"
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
// Attachment to the parent is revalidated on every call (no process-local cache).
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
	name := table + "_" + month.Format("200601")

	// Determine attachment to parent (not to_regclass of the name).
	var attached bool
	if err := q.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_inherits i JOIN pg_class p ON p.oid = i.inhparent JOIN pg_class c ON c.oid = i.inhrelid WHERE p.oid = to_regclass($2) AND c.relname = $1)`,
		name, table).Scan(&attached); err != nil {
		return err
	}
	if attached {
		return nil
	}

	// Skip when parent isn't partitioned.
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

	// Target name exists as a non-attached table?
	var exists bool
	if err := q.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists); err != nil {
		return err
	}
	if exists {
		var cnt int64
		if err := q.QueryRow(ctx, `SELECT COUNT(*) FROM `+pgx.Identifier{name}.Sanitize()).Scan(&cnt); err != nil {
			return err
		}
		if cnt > 0 {
			return fmt.Errorf("ensure partition: %s exists as a non-attached table with %d rows; refusing to drop", name, cnt)
		}
		if _, err := q.Exec(ctx, fmt.Sprintf("DROP TABLE IF EXISTS %s", pgx.Identifier{name}.Sanitize())); err != nil {
			return err
		}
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
		var nowAttached bool
		if checkErr := q.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM pg_inherits i JOIN pg_class p ON p.oid = i.inhparent JOIN pg_class c ON c.oid = i.inhrelid WHERE p.oid = to_regclass($2) AND c.relname = $1)`,
			name, table).Scan(&nowAttached); checkErr == nil && nowAttached {
			return nil
		}
		var nowExists bool
		if checkErr := q.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&nowExists); checkErr == nil && nowExists {
			return nil
		}
		return err
	}
	return nil
}

func quoteTraderPartitionBound(t time.Time) string {
	return "'" + t.UTC().Format("2006-01-02 15:04:05+00") + "'"
}

// weekStartUTC returns the Monday 00:00 UTC beginning the ISO week containing t.
func weekStartUTC(t time.Time) time.Time {
	t = t.UTC()
	days := (int(t.Weekday()) + 6) % 7
	start := t.AddDate(0, 0, -days)
	return time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC)
}

// weekKey returns the ISO-week key YYYYwWW for t (Monday-based, UTC).
func weekKey(t time.Time) string {
	t = t.UTC()
	year, week := t.ISOWeek()
	return fmt.Sprintf("%dw%02d", year, week)
}

// ensureTraderWeeklyPartition makes sure the weekly partition covering t exists.
// It is a no-op for an absent or non-partitioned table. Falls back to the
// monthly ensure path if the table is still monthly-partitioned (mixed deploy).
func (r *Repository) ensureTraderWeeklyPartition(ctx context.Context, table string, t time.Time) error {
	return r.ensureTraderWeeklyPartitionWith(ctx, r.pool, table, t)
}

func (r *Repository) ensureTraderWeeklyPartitionWith(ctx context.Context, q sqlQueryer, table string, t time.Time) error {
	if table != "trader_fill_buffer" {
		return fmt.Errorf("ensure weekly partition: unsupported table %q", table)
	}
	t = t.UTC()
	start := weekStartUTC(t)
	name := table + "_" + weekKey(t)

	// attachment check
	var attached bool
	if err := q.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_inherits i JOIN pg_class p ON p.oid = i.inhparent JOIN pg_class c ON c.oid = i.inhrelid WHERE p.oid = to_regclass($2) AND c.relname = $1)`,
		name, table).Scan(&attached); err != nil {
		return err
	}
	if attached {
		return nil
	}

	// skip when parent isn't partitioned
	var kind string
	err := q.QueryRow(ctx, `SELECT relkind FROM pg_class WHERE oid = to_regclass($1)`, table).Scan(&kind)
	if err == pgx.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if kind != "p" {
		return nil
	}

	// detached/non-attached existing table?
	var exists bool
	if err := q.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists); err != nil {
		return err
	}
	if exists {
		var cnt int64
		if err := q.QueryRow(ctx, `SELECT COUNT(*) FROM `+pgx.Identifier{name}.Sanitize()).Scan(&cnt); err != nil {
			return err
		}
		if cnt > 0 {
			return fmt.Errorf("ensure weekly partition: %s exists as a non-attached table with %d rows; refusing to drop", name, cnt)
		}
		if _, err := q.Exec(ctx, fmt.Sprintf("DROP TABLE IF EXISTS %s", pgx.Identifier{name}.Sanitize())); err != nil {
			return err
		}
	}

	// monthly fallback
	var monthlyChild bool
	rows, err := q.Query(ctx, `SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid=i.inhrelid JOIN pg_class p ON p.oid=i.inhparent WHERE p.oid=to_regclass($1)`, table)
	if err == nil {
		for rows.Next() {
			var cn string
			if err := rows.Scan(&cn); err == nil {
				suffix := strings.TrimPrefix(cn, table+"_")
				if _, perr := time.ParseInLocation("200601", suffix, time.UTC); perr == nil {
					monthlyChild = true
				}
			}
		}
		rows.Close()
	}
	if monthlyChild {
		return r.ensureTraderPartitionWith(ctx, q, table, t)
	}

	next := start.AddDate(0, 0, 7)
	query := fmt.Sprintf(
		`CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM (%s) TO (%s)`,
		pgx.Identifier{name}.Sanitize(),
		pgx.Identifier{table}.Sanitize(),
		quoteTraderPartitionBound(start),
		quoteTraderPartitionBound(next))
	if _, err := q.Exec(ctx, query); err != nil {
		var nowAttached bool
		if checkErr := q.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM pg_inherits i JOIN pg_class p ON p.oid = i.inhparent JOIN pg_class c ON c.oid = i.inhrelid WHERE p.oid = to_regclass($2) AND c.relname = $1)`,
			name, table).Scan(&nowAttached); checkErr == nil && nowAttached {
			return nil
		}
		var nowExists bool
		if checkErr := q.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&nowExists); checkErr == nil && nowExists {
			return nil
		}
		return err
	}
	return nil
}