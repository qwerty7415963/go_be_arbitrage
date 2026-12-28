package trader

import (
	"fmt"
	"strings"
	"time"
)

// appendTimeBounds appends inclusive time-range predicates for col to b, using
// placeholders continuing from len(*args)+1. A leading " AND " is added when b
// already contains content. Zero from/to values produce no clause.
func appendTimeBounds(b *strings.Builder, args *[]any, col string, from, to time.Time) {
	clauses := make([]string, 0, 2)
	if !from.IsZero() {
		n := len(*args) + 1
		clauses = append(clauses, fmt.Sprintf("%s >= $%d", col, n))
		*args = append(*args, from.UTC())
	}
	if !to.IsZero() {
		n := len(*args) + 1
		clauses = append(clauses, fmt.Sprintf("%s <= $%d", col, n))
		*args = append(*args, to.UTC())
	}
	if len(clauses) == 0 {
		return
	}
	if b.Len() > 0 {
		b.WriteString(" AND ")
	}
	b.WriteString(strings.Join(clauses, " AND "))
}
