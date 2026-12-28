package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// traderPartitionSpec maps the three time-series trader tables to their
// monthly RANGE partition key. This is a fixed internal allowlist: callers
// must never pass arbitrary identifiers into the partition helpers.
type traderPartitionSpec struct {
	table   string
	timeCol string
}

var traderPartitionSpecs = []traderPartitionSpec{
	{table: "trader_fill_buffer", timeCol: "filled_at"},
	{table: "trader_trades", timeCol: "closed_at"},
	{table: "trader_wallet_event", timeCol: "occurred_at"},
}

func lookupTraderPartitionSpec(table, timeCol string) (traderPartitionSpec, bool) {
	for _, spec := range traderPartitionSpecs {
		if spec.table == table && spec.timeCol == timeCol {
			return spec, true
		}
	}
	return traderPartitionSpec{}, false
}

// EnsureTraderPartitions creates the current and next monthly partitions for
// each partitioned trader table when missing. It is a no-op for a table that
// is absent or not partitioned (pre-000054), so cleanup stays safe in mixed
// deployments.
func (s *RetentionService) EnsureTraderPartitions(ctx context.Context, now time.Time) error {
	now = now.UTC()
	var errs []error
	for _, spec := range traderPartitionSpecs {
		partitioned, err := s.isPartitionedTable(ctx, spec.table)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", spec.table, err))
			continue
		}
		if !partitioned {
			continue
		}
		if spec.table == "trader_fill_buffer" && s.isWeeklyPartitionedTable(ctx, spec.table) {
			start := weekStartUTC(now)
			for i := 0; i < 5; i++ {
				ws := start.AddDate(0, 0, 7*i)
				if err := s.createWeeklyPartition(ctx, spec, ws); err != nil {
					errs = append(errs, fmt.Errorf("%s %s: %w", spec.table, weekKey(ws), err))
				}
			}
			continue
		}
		first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		for i := 0; i < 3; i++ {
			month := first.AddDate(0, i, 0)
			if err := s.createTraderPartition(ctx, spec, month); err != nil {
				errs = append(errs, fmt.Errorf("%s %s: %w", spec.table, month.Format("2006-01"), err))
			}
		}
	}
	return errors.Join(errs...)
}

// DropTraderPartitionsOlderThan detaches and drops every monthly partition of
// table whose upper bound is <= cutoff. Rows are only removed at whole-month
// granularity; a partition straddling the cutoff is left for the existing
// row-level cleanup (D7 boundary fallback). Returns the number of partitions
// dropped.
func (s *RetentionService) DropTraderPartitionsOlderThan(ctx context.Context, table, timeCol string, cutoff time.Time) (int, error) {
	spec, ok := lookupTraderPartitionSpec(table, timeCol)
	if !ok {
		return 0, fmt.Errorf("drop partitions: unsupported table/column %q/%q", table, timeCol)
	}
	partitioned, err := s.isPartitionedTable(ctx, spec.table)
	if err != nil {
		return 0, err
	}
	if !partitioned {
		return 0, nil
	}

	rows, err := s.db.Query(ctx, `
		SELECT c.relname
		FROM pg_inherits i
		JOIN pg_class c ON c.oid = i.inhrelid
		JOIN pg_class p ON p.oid = i.inhparent
		WHERE p.oid = to_regclass($1)`, spec.table)
	if err != nil {
		return 0, err
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return 0, err
		}
		names = append(names, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	cutoff = cutoff.UTC()
	var dropped int
	var errs []error
	parent := pgx.Identifier{spec.table}.Sanitize()
	for _, name := range names {
		upper, ok := traderPartitionUpperBound(name, spec.table)
		if !ok || upper.After(cutoff) {
			continue
		}
		child := pgx.Identifier{name}.Sanitize()
		if _, err := s.db.Exec(ctx, fmt.Sprintf("ALTER TABLE %s DETACH PARTITION %s", parent, child)); err != nil {
			errs = append(errs, fmt.Errorf("detach %s: %w", name, err))
			continue
		}
		if _, err := s.db.Exec(ctx, fmt.Sprintf("DROP TABLE IF EXISTS %s", child)); err != nil {
			errs = append(errs, fmt.Errorf("drop %s: %w", name, err))
			continue
		}
		dropped++
	}
	return dropped, errors.Join(errs...)
}

func (s *RetentionService) isPartitionedTable(ctx context.Context, table string) (bool, error) {
	var kind string
	err := s.db.QueryRow(ctx,
		`SELECT relkind FROM pg_class WHERE oid = to_regclass($1)`, table).Scan(&kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return kind == "p", nil
}

func (s *RetentionService) isWeeklyPartitionedTable(ctx context.Context, table string) bool {
	rows, err := s.db.Query(ctx, `
		SELECT c.relname
		FROM pg_inherits i
		JOIN pg_class c ON c.oid = i.inhrelid
		JOIN pg_class p ON p.oid = i.inhparent
		WHERE p.oid = to_regclass($1)`, table)
	if err != nil {
		return false
	}
	defer rows.Close()
	weekly := false
	monthly := false
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			continue
		}
		suffix := strings.TrimPrefix(name, table+"_")
		if _, err := time.Parse("2006w02", suffix); err == nil {
			// not standard parse; check manual below
		}
		// detect weekly: suffix matches YYYYwWW
		if len(suffix) == 7 && suffix[4] == 'w' {
			weekly = true
		}
		if _, err := time.ParseInLocation("200601", suffix, time.UTC); err == nil {
			monthly = true
		}
	}
	if weekly {
		return true
	}
	if monthly {
		return false
	}
	// no children: default weekly for fill buffer in Phase 3
	return true
}

func (s *RetentionService) createTraderPartition(ctx context.Context, spec traderPartitionSpec, month time.Time) error {
	month = time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, time.UTC)
	next := month.AddDate(0, 1, 0)
	name := spec.table + "_" + month.Format("200601")
	query := fmt.Sprintf(
		`CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM (%s) TO (%s)`,
		pgx.Identifier{name}.Sanitize(),
		pgx.Identifier{spec.table}.Sanitize(),
		quotePartitionBound(month),
		quotePartitionBound(next))
	_, err := s.db.Exec(ctx, query)
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42P07" {
		return err
	}
	// Concurrent CREATE: tolerate if the partition is now attached.
	var attached bool
	if qerr := s.db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_inherits i JOIN pg_class p ON p.oid = i.inhparent JOIN pg_class c ON c.oid = i.inhrelid WHERE p.oid = to_regclass($1) AND c.relname = $2)`, spec.table, name).Scan(&attached); qerr == nil && attached {
		return nil
	}
	return err
}

func (s *RetentionService) createWeeklyPartition(ctx context.Context, spec traderPartitionSpec, weekStart time.Time) error {
	weekStart = weekStartUTC(weekStart)
	next := weekStart.AddDate(0, 0, 7)
	name := spec.table + "_" + weekKey(weekStart)
	query := fmt.Sprintf(
		`CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM (%s) TO (%s)`,
		pgx.Identifier{name}.Sanitize(),
		pgx.Identifier{spec.table}.Sanitize(),
		quotePartitionBound(weekStart),
		quotePartitionBound(next))
	_, err := s.db.Exec(ctx, query)
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42P07" {
		return err
	}
	var attached bool
	if qerr := s.db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_inherits i JOIN pg_class p ON p.oid = i.inhparent JOIN pg_class c ON c.oid = i.inhrelid WHERE p.oid = to_regclass($1) AND c.relname = $2)`, spec.table, name).Scan(&attached); qerr == nil && attached {
		return nil
	}
	return err
}

func quotePartitionBound(t time.Time) string {
	return "'" + t.UTC().Format("2006-01-02 15:04:05+00") + "'"
}

// traderPartitionUpperBound derives a monthly partition's exclusive upper
// bound from the canonical `<parent>_YYYYMM` suffix. Unknown names are
// ignored (never dropped) so maintenance cannot remove a foreign table.
func traderPartitionUpperBound(child, parent string) (time.Time, bool) {
	prefix := parent + "_"
	if !strings.HasPrefix(child, prefix) {
		return time.Time{}, false
	}
	suffix := strings.TrimPrefix(child, prefix)
	// Weekly partition: YYYYwWW
	if len(suffix) == 7 && suffix[4] == 'w' {
		yearStr := suffix[:4]
		weekStr := suffix[5:]
		// parse year
		y, err := time.Parse("2006", yearStr)
		if err != nil {
			return time.Time{}, false
		}
		// find Monday of ISO week: use date of first day
		// Go's AddDate with ISOWeek not direct; compute via Jan 4.
		// Use time.Parse with a layout including week? Go supports %V? Not standard.
		// Fallback: parse week number manually.
		wk := 0
		for _, c := range weekStr {
			if c < '0' || c > '9' {
				return time.Time{}, false
			}
			wk = wk*10 + int(c-'0')
		}
		// Monday of ISO week wk in year y.Year()
		// Jan 4 is always in week 1.
		jan4 := time.Date(y.Year(), 1, 4, 0, 0, 0, 0, time.UTC)
		// Monday of week 1
		mondayW1 := jan4.AddDate(0, 0, -(int(jan4.Weekday())+6)%7)
		// Monday of week wk
		monday := mondayW1.AddDate(0, 0, (wk-1)*7)
		return monday.AddDate(0, 0, 7), true
	}
	month, err := time.ParseInLocation("200601", suffix, time.UTC)
	if err != nil {
		return time.Time{}, false
	}
	return month.AddDate(0, 1, 0), true
}

func weekStartUTC(t time.Time) time.Time {
	t = t.UTC()
	days := (int(t.Weekday()) + 6) % 7
	start := t.AddDate(0, 0, -days)
	return time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC)
}

func weekKey(t time.Time) string {
	t = t.UTC()
	year, week := t.ISOWeek()
	return fmt.Sprintf("%dw%02d", year, week)
}
