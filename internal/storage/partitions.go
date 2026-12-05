package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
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
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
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
		for _, month := range []time.Time{first, first.AddDate(0, 1, 0)} {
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
func (s *RetentionService) DropTraderPartitionsOlderThan(ctx context.Context, table, timeCol string, cutoff time.Time) (int64, error) {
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
	var dropped int64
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
	month, err := time.ParseInLocation("200601", suffix, time.UTC)
	if err != nil {
		return time.Time{}, false
	}
	return month.AddDate(0, 1, 0), true
}
