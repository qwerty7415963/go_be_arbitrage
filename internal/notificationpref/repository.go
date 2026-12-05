package notificationpref

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

type Repository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

// Get returns the current preferences, creating the row with all-true defaults
// on first access.
func (r *Repository) Get(ctx context.Context, userID uuid.UUID) (*Preferences, error) {
	if _, err := r.pool.Exec(ctx, `
		INSERT INTO user_notification_preferences (user_id)
		VALUES ($1)
		ON CONFLICT (user_id) DO NOTHING`, userID); err != nil {
		return nil, err
	}
	p := &Preferences{}
	err := r.pool.QueryRow(ctx, `
		SELECT liquidation_warnings, order_algo_fills, deposits_withdrawals, updated_at
		FROM user_notification_preferences WHERE user_id=$1`, userID).Scan(
		&p.LiquidationWarnings, &p.OrderAlgoFills, &p.DepositsWithdrawals, &p.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return p, nil
}

// Update applies a partial patch, upserting the row if absent.
func (r *Repository) Update(ctx context.Context, userID uuid.UUID, patch Patch) (*Preferences, error) {
	if patch.Empty() {
		return nil, domain.NewError(domain.ErrCodeValidation, "at least one preference field is required")
	}
	// Ensure the row exists first (defaults all true).
	if _, err := r.pool.Exec(ctx, `
		INSERT INTO user_notification_preferences (user_id)
		VALUES ($1)
		ON CONFLICT (user_id) DO NOTHING`, userID); err != nil {
		return nil, err
	}
	sets := []string{}
	args := []any{userID}
	if patch.LiquidationWarnings != nil {
		sets = append(sets, fmt.Sprintf("liquidation_warnings=$%d", len(args)+1))
		args = append(args, *patch.LiquidationWarnings)
	}
	if patch.OrderAlgoFills != nil {
		sets = append(sets, fmt.Sprintf("order_algo_fills=$%d", len(args)+1))
		args = append(args, *patch.OrderAlgoFills)
	}
	if patch.DepositsWithdrawals != nil {
		sets = append(sets, fmt.Sprintf("deposits_withdrawals=$%d", len(args)+1))
		args = append(args, *patch.DepositsWithdrawals)
	}
	sets = append(sets, "updated_at=NOW()")
	p := &Preferences{}
	err := r.pool.QueryRow(ctx, `
		UPDATE user_notification_preferences SET `+strings.Join(sets, ", ")+`
		WHERE user_id=$1
		RETURNING liquidation_warnings, order_algo_fills, deposits_withdrawals, updated_at`, args...).Scan(
		&p.LiquidationWarnings, &p.OrderAlgoFills, &p.DepositsWithdrawals, &p.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return p, nil
}
