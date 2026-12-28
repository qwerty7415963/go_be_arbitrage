package trader

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type db014Row struct {
	vals []any
	err  error
}

func (r db014Row) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	return db014ScanVals(dest, r.vals)
}

type db014Rows struct {
	data [][]any
	idx  int
	err  error
}

func (r *db014Rows) Next() bool {
	if r.idx < len(r.data) {
		r.idx++
		return true
	}
	return false
}

func (r *db014Rows) Scan(dest ...any) error {
	if r.idx == 0 || r.idx > len(r.data) {
		return fmt.Errorf("scan without next")
	}
	return db014ScanVals(dest, r.data[r.idx-1])
}

func (r *db014Rows) Close()                                      {}
func (r *db014Rows) Err() error                                   { return r.err }
func (r *db014Rows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *db014Rows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *db014Rows) RawValues() [][]byte                          { return nil }
func (r *db014Rows) Values() ([]any, error)                       { return nil, nil }
func (r *db014Rows) Conn() *pgx.Conn                              { return nil }

func db014ScanVals(dest []any, vals []any) error {
	for i := range dest {
		rv := reflect.ValueOf(dest[i])
		if rv.Kind() != reflect.Ptr {
			return fmt.Errorf("dest %d not pointer", i)
		}
		ev := rv.Elem()
		if i >= len(vals) || vals[i] == nil {
			continue
		}
		v := reflect.ValueOf(vals[i])
		if v.Type().AssignableTo(ev.Type()) {
			ev.Set(v)
		} else if v.Type().ConvertibleTo(ev.Type()) {
			ev.Set(v.Convert(ev.Type()))
		} else {
			return fmt.Errorf("cannot assign %v to %v", v.Type(), ev.Type())
		}
	}
	return nil
}

type db014Q struct {
	parentKind      string
	attached        map[string]bool
	existing        map[string]int64 // detached/existing table row counts
	monthlyChildren []string

	drops   int
	creates int
}

func (q *db014Q) Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
	low := strings.ToLower(sql)
	if strings.Contains(low, "drop") {
		q.drops++
		for name := range q.existing {
			if strings.Contains(sql, name) {
				delete(q.existing, name)
			}
		}
		return pgconn.NewCommandTag("DROP TABLE"), nil
	}
	if strings.Contains(low, "create") {
		q.creates++
		return pgconn.NewCommandTag("CREATE TABLE"), nil
	}
	return pgconn.NewCommandTag(""), nil
}

func (q *db014Q) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	r := &db014Rows{}
	for _, c := range q.monthlyChildren {
		r.data = append(r.data, []any{c})
	}
	return r, nil
}

func (q *db014Q) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	low := strings.ToLower(sql)
	// detect child name from args.
	name := db014NameFromArgs(args...)

	if strings.Contains(low, "pg_inherits") {
		if strings.Contains(low, "count(*)") {
			n := 0
			if q.attached[name] {
				n = 1
			}
			return db014Row{vals: []any{n}}
		}
		attached := false
		if name != "" {
			attached = q.attached[name]
		}
		return db014Row{vals: []any{attached}}
	}

	if strings.Contains(low, "to_regclass") {
		if strings.Contains(low, "relkind") {
			pk := q.parentKind
			if pk == "" {
				return db014Row{err: pgx.ErrNoRows}
			}
			return db014Row{vals: []any{pk}}
		}
		// existence of a table with the target name
		exists := false
		if name != "" {
			if _, ok := q.existing[name]; ok {
				exists = true
			}
			if q.attached[name] {
				exists = true
			}
		}
		// fallback: if sql contains a known existing/attached name
		if !exists {
			for n := range q.existing {
				if strings.Contains(sql, n) {
					exists = true
					name = n
				}
			}
			for n := range q.attached {
				if strings.Contains(sql, n) {
					exists = true
				}
			}
		}
		return db014Row{vals: []any{exists}}
	}

	if strings.Contains(low, "relkind") {
		pk := q.parentKind
		if pk == "" {
			return db014Row{err: pgx.ErrNoRows}
		}
		return db014Row{vals: []any{pk}}
	}

	if strings.Contains(low, "count(*)") {
		name = db014ResolveName(name, q, sql)
		cnt := int64(0)
		if v, ok := q.existing[name]; ok {
			cnt = v
		}
		return db014Row{vals: []any{cnt}}
	}

	return db014Row{vals: []any{false}}
}

func db014NameFromArgs(args ...any) string {
	for _, a := range args {
		if s, ok := a.(string); ok {
			if strings.Contains(s, "_") {
				return s
			}
		}
	}
	for _, a := range args {
		if s, ok := a.(string); ok && strings.Contains(s, "_") {
			return s
		}
	}
	return ""
}

func db014ResolveName(name string, q *db014Q, sql string) string {
	if name != "" {
		return name
	}
	for n := range q.existing {
		if strings.Contains(sql, n) {
			return n
		}
	}
	for n := range q.attached {
		if strings.Contains(sql, n) {
			return n
		}
	}
	return name
}

func newDB014Repo() *Repository {
	return &Repository{partitionCache: map[string]struct{}{}}
}

func TestEnsureTraderPartition_DB014_AttachedExists_NoCreate(t *testing.T) {
	q := &db014Q{parentKind: "p", attached: map[string]bool{"trader_wallet_event_202512": true}}
	r := newDB014Repo()
	err := r.ensureTraderPartitionWith(context.Background(), q, "trader_wallet_event", time.Date(2025, 12, 15, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if q.creates != 0 || q.drops != 0 {
		t.Fatalf("expected no create/drop, got creates=%d drops=%d", q.creates, q.drops)
	}
}

func TestEnsureTraderPartition_DB014_DetachedEmpty_DropsAndCreates(t *testing.T) {
	q := &db014Q{
		parentKind: "p",
		attached:   map[string]bool{"trader_wallet_event_202512": false},
		existing:   map[string]int64{"trader_wallet_event_202512": 0},
	}
	r := newDB014Repo()
	err := r.ensureTraderPartitionWith(context.Background(), q, "trader_wallet_event", time.Date(2025, 12, 15, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if q.drops != 1 || q.creates != 1 {
		t.Fatalf("expected drop+create, got drops=%d creates=%d", q.drops, q.creates)
	}
}

func TestEnsureTraderPartition_DB014_DetachedNonEmpty_ReturnsError(t *testing.T) {
	q := &db014Q{
		parentKind: "p",
		attached:   map[string]bool{"trader_wallet_event_202512": false},
		existing:   map[string]int64{"trader_wallet_event_202512": 5},
	}
	r := newDB014Repo()
	err := r.ensureTraderPartitionWith(context.Background(), q, "trader_wallet_event", time.Date(2025, 12, 15, 0, 0, 0, 0, time.UTC))
	if err == nil {
		t.Fatal("expected error for non-empty detached table")
	}
	if q.drops != 0 || q.creates != 0 {
		t.Fatalf("must not drop/create, got drops=%d creates=%d", q.drops, q.creates)
	}
}

func TestEnsureTraderPartition_DB014_NotPartitioned_Skip(t *testing.T) {
	q := &db014Q{
		parentKind: "r",
		attached:   map[string]bool{"trader_wallet_event_202512": false},
		existing:   map[string]int64{"trader_wallet_event_202512": 0},
	}
	r := newDB014Repo()
	err := r.ensureTraderPartitionWith(context.Background(), q, "trader_wallet_event", time.Date(2025, 12, 15, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if q.creates != 0 || q.drops != 0 {
		t.Fatalf("expected skip, got creates=%d drops=%d", q.creates, q.drops)
	}
}

func TestEnsureTraderPartition_DB014_ExternalDrop_Recreates(t *testing.T) {
	q := &db014Q{parentKind: "p", attached: map[string]bool{"trader_wallet_event_202512": true}}
	r := newDB014Repo()
	if err := r.ensureTraderPartitionWith(context.Background(), q, "trader_wallet_event", time.Date(2025, 12, 15, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if q.creates != 0 {
		t.Fatalf("first call should not create, got %d", q.creates)
	}
	// simulate external drop
	q.attached["trader_wallet_event_202512"] = false
	delete(q.existing, "trader_wallet_event_202512")
	if err := r.ensureTraderPartitionWith(context.Background(), q, "trader_wallet_event", time.Date(2025, 12, 15, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if q.creates < 1 {
		t.Fatalf("expected recreate after external drop, got creates=%d", q.creates)
	}
}

// Weekly tests

func TestEnsureTraderWeeklyPartition_DB014_AttachedExists_NoCreate(t *testing.T) {
	q := &db014Q{parentKind: "p", attached: map[string]bool{"trader_fill_buffer_2026w02": true}}
	r := newDB014Repo()
	err := r.ensureTraderWeeklyPartitionWith(context.Background(), q, "trader_fill_buffer", time.Date(2026, 1, 7, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if q.creates != 0 || q.drops != 0 {
		t.Fatalf("expected no create/drop, got creates=%d drops=%d", q.creates, q.drops)
	}
}

func TestEnsureTraderWeeklyPartition_DB014_DetachedEmpty_DropsAndCreates(t *testing.T) {
	q := &db014Q{
		parentKind: "p",
		attached:   map[string]bool{"trader_fill_buffer_2026w02": false},
		existing:   map[string]int64{"trader_fill_buffer_2026w02": 0},
	}
	r := newDB014Repo()
	err := r.ensureTraderWeeklyPartitionWith(context.Background(), q, "trader_fill_buffer", time.Date(2026, 1, 7, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if q.drops != 1 || q.creates != 1 {
		t.Fatalf("expected drop+create, got drops=%d creates=%d", q.drops, q.creates)
	}
}

func TestEnsureTraderWeeklyPartition_DB014_DetachedNonEmpty_ReturnsError(t *testing.T) {
	q := &db014Q{
		parentKind: "p",
		attached:   map[string]bool{"trader_fill_buffer_2026w02": false},
		existing:   map[string]int64{"trader_fill_buffer_2026w02": 3},
	}
	r := newDB014Repo()
	err := r.ensureTraderWeeklyPartitionWith(context.Background(), q, "trader_fill_buffer", time.Date(2026, 1, 7, 0, 0, 0, 0, time.UTC))
	if err == nil {
		t.Fatal("expected error for non-empty detached table")
	}
	if q.drops != 0 || q.creates != 0 {
		t.Fatalf("must not drop/create, got drops=%d creates=%d", q.drops, q.creates)
	}
}

func TestEnsureTraderWeeklyPartition_DB014_NotPartitioned_Skip(t *testing.T) {
	q := &db014Q{
		parentKind: "r",
		attached:   map[string]bool{"trader_fill_buffer_2026w02": false},
		existing:   map[string]int64{"trader_fill_buffer_2026w02": 0},
	}
	r := newDB014Repo()
	err := r.ensureTraderWeeklyPartitionWith(context.Background(), q, "trader_fill_buffer", time.Date(2026, 1, 7, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if q.creates != 0 || q.drops != 0 {
		t.Fatalf("expected skip, got creates=%d drops=%d", q.creates, q.drops)
	}
}

func TestEnsureTraderWeeklyPartition_DB014_ExternalDrop_Recreates(t *testing.T) {
	q := &db014Q{parentKind: "p", attached: map[string]bool{"trader_fill_buffer_2026w02": true}}
	r := newDB014Repo()
	if err := r.ensureTraderWeeklyPartitionWith(context.Background(), q, "trader_fill_buffer", time.Date(2026, 1, 7, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	q.attached["trader_fill_buffer_2026w02"] = false
	delete(q.existing, "trader_fill_buffer_2026w02")
	if err := r.ensureTraderWeeklyPartitionWith(context.Background(), q, "trader_fill_buffer", time.Date(2026, 1, 7, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if q.creates < 1 {
		t.Fatalf("expected recreate after external drop, got creates=%d", q.creates)
	}
}

func TestEnsureTraderWeeklyPartition_DB014_MonthlyChild_Fallback(t *testing.T) {
	q := &db014Q{
		parentKind:      "p",
		attached:        map[string]bool{"trader_fill_buffer_2026w02": false},
		existing:        map[string]int64{},
		monthlyChildren: []string{"trader_fill_buffer_202601"},
	}
	r := newDB014Repo()
	err := r.ensureTraderWeeklyPartitionWith(context.Background(), q, "trader_fill_buffer", time.Date(2026, 1, 7, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if q.creates < 1 {
		t.Fatalf("expected monthly fallback create, got creates=%d", q.creates)
	}
}
