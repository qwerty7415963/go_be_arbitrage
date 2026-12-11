package copytrade

import (
	"context"
	"strings"

	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

const (
	PersistentWatchSlots = 7
	ViewerWatchSlots     = 2
	ReserveWatchSlots    = 1
)

const watchSlotLockKey = int64(726432)

type WatchSlotGroup struct {
	Used  int `json:"used"`
	Total int `json:"total"`
}

type WatchSlotsReport struct {
	Persistent WatchSlotGroup `json:"persistent"`
	Viewer     WatchSlotGroup `json:"viewer"`
	Reserve    WatchSlotGroup `json:"reserve"`
}

// ReservePersistentSlot atomically claims the shared copy+notify subscription
// slot for a wallet. An already-active wallet slot is reused; a full group
// returns COPY_CAPACITY_REACHED.
func (r *Repository) ReservePersistentSlot(ctx context.Context, wallet string) error {
	wallet = strings.ToLower(strings.TrimSpace(wallet))
	if wallet == "" {
		return domain.NewError(domain.ErrCodeValidation, "wallet is required")
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, watchSlotLockKey); err != nil {
		return err
	}
	var active bool
	err = tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM copy_watch_slots
			WHERE scope_type='global' AND scope_key='global' AND wallet=$1 AND state='active'
		)`, wallet).Scan(&active)
	if err != nil {
		return err
	}
	if active {
		return tx.Commit(ctx)
	}
	var used int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*)::int FROM copy_watch_slots
		WHERE scope_type='global' AND scope_key='global' AND slot_group='persistent' AND state='active'`,
	).Scan(&used); err != nil {
		return err
	}
	if used >= PersistentWatchSlots {
		return domain.NewError(domain.ErrCodeCopyCapacityReached, "copy capacity reached").
			WithDetails(map[string]any{"used": used, "total": PersistentWatchSlots})
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO copy_watch_slots (scope_type, scope_key, wallet, slot_group, state)
		VALUES ('global','global',$1,'persistent','active')
		ON CONFLICT (scope_type, scope_key, wallet) DO UPDATE
		SET slot_group='persistent', state='active', released_at=NULL, created_at=NOW()`,
		wallet); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ReconcileWalletSlots releases the slot when no enabled config and no open
// contribution remain; otherwise it keeps the slot and marks disabled configs
// winding_down while their positions are still open.
func (r *Repository) ReconcileWalletSlots(ctx context.Context, wallet string) error {
	wallet = strings.ToLower(strings.TrimSpace(wallet))
	if wallet == "" {
		return nil
	}
	var enabled, openContribs int
	if err := r.pool.QueryRow(ctx, `
		SELECT COUNT(*)::int FROM copy_configs
		WHERE wallet_address=$1 AND enabled=TRUE AND deleted_at IS NULL`, wallet).Scan(&enabled); err != nil {
		return err
	}
	if err := r.pool.QueryRow(ctx, `
		SELECT COUNT(*)::int
		FROM position_contributions pc
		JOIN copy_configs c ON c.id=pc.config_id
		WHERE c.wallet_address=$1 AND pc.closed_at IS NULL AND pc.size > 0`, wallet).Scan(&openContribs); err != nil {
		return err
	}
	if enabled == 0 && openContribs == 0 {
		_, err := r.pool.Exec(ctx, `
			UPDATE copy_watch_slots SET state='released', released_at=NOW()
			WHERE scope_type='global' AND scope_key='global' AND wallet=$1 AND state='active'`, wallet)
		return err
	}
	if enabled == 0 {
		_, err := r.pool.Exec(ctx, `
			UPDATE copy_configs SET winding_down=TRUE, updated_at=NOW()
			WHERE wallet_address=$1 AND enabled=FALSE AND deleted_at IS NULL`, wallet)
		return err
	}
	_, err := r.pool.Exec(ctx, `
		UPDATE copy_configs SET winding_down=FALSE, updated_at=NOW()
		WHERE wallet_address=$1 AND deleted_at IS NULL`, wallet)
	return err
}

func (r *Repository) WatchSlotsReport(ctx context.Context) (*WatchSlotsReport, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT slot_group, COUNT(*)::int FROM copy_watch_slots
		WHERE scope_type='global' AND scope_key='global' AND state='active'
		GROUP BY slot_group`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	report := &WatchSlotsReport{
		Persistent: WatchSlotGroup{Total: PersistentWatchSlots},
		Viewer:     WatchSlotGroup{Total: ViewerWatchSlots},
		Reserve:    WatchSlotGroup{Total: ReserveWatchSlots},
	}
	for rows.Next() {
		var group string
		var used int
		if err := rows.Scan(&group, &used); err != nil {
			return nil, err
		}
		switch group {
		case "persistent":
			report.Persistent.Used = used
		case "viewer":
			report.Viewer.Used = used
		case "reserve":
			report.Reserve.Used = used
		}
	}
	return report, rows.Err()
}
