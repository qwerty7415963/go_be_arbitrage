package trader

import (
	"context"
	"log"
	"time"

	"github.com/google/uuid"

	"golang.org/x/sync/singleflight"
)

// BucketProjector precomputes the bucket read model.
type BucketProjector struct {
	repo    *Repository
	svc     *Service
	logf    func(format string, args ...any)
	sf      singleflight.Group
	Enabled bool
}

func NewBucketProjector(repo *Repository, svc *Service) *BucketProjector {
	return &BucketProjector{repo: repo, svc: svc, logf: log.Printf, Enabled: true}
}

func (p *BucketProjector) Refresh(ctx context.Context, venueID uuid.UUID) {
	if p == nil || !p.Enabled {
		return
	}
	_, _, _ = p.sf.Do(venueID.String(), func() (interface{}, error) {
		p.refreshOnce(ctx, venueID)
		return nil, nil
	})
}

// RefreshActive refreshes the primary venue plus every active venue that has
// trader data. Startup warm-up and the periodic ticker use this so the venue
// actually served by the API has its bucket read model projected before the
// first cold request.
func (p *BucketProjector) RefreshActive(ctx context.Context, primary uuid.UUID) {
	if p == nil || !p.Enabled {
		return
	}
	seen := map[uuid.UUID]bool{}
	if primary != uuid.Nil {
		seen[primary] = true
		p.Refresh(ctx, primary)
	}
	rows, err := p.repo.pool.Query(ctx, `
		SELECT v.id
		FROM venues v
		WHERE v.status = 'ACTIVE'
		  AND EXISTS (SELECT 1 FROM trader_period_metrics pm WHERE pm.venue_id = v.id)
		ORDER BY v.code`)
	if err != nil {
		return
	}
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		p.Refresh(ctx, id)
	}
}

const (
	projectorLockSQL   = `SELECT pg_try_advisory_lock(hashtext('trader_bucket_projector:' || $1::text))`
	projectorUnlockSQL = `SELECT pg_advisory_unlock(hashtext('trader_bucket_projector:' || $1::text))`
)

// acquireProjectorLock takes the session-level advisory lock on a dedicated
// connection (no transaction spans the rebuild). It returns a release closure
// that unlocks and returns the connection; ok is false when another session
// already holds the lock.
func (p *BucketProjector) acquireProjectorLock(ctx context.Context, venueID uuid.UUID) (release func(), ok bool, err error) {
	conn, err := p.repo.pool.Acquire(ctx)
	if err != nil {
		return nil, false, err
	}
	var locked bool
	if err := conn.QueryRow(ctx, projectorLockSQL, venueID).Scan(&locked); err != nil {
		conn.Release()
		return nil, false, err
	}
	if !locked {
		conn.Release()
		return nil, false, nil
	}
	release = func() {
		_ = conn.QueryRow(context.Background(), projectorUnlockSQL, venueID).Scan(new(bool))
		conn.Release()
	}
	return release, true, nil
}

func (p *BucketProjector) refreshOnce(ctx context.Context, venueID uuid.UUID) {
	start := time.Now().UTC()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	release, ok, err := p.acquireProjectorLock(ctx, venueID)
	if err != nil {
		p.logf("projector: lock: %v", err)
		return
	}
	if !ok {
		return
	}
	defer release()

	// watermark check (autocommit; no transaction held across the rebuild)
	var watermark time.Time
	row := p.repo.pool.QueryRow(ctx, `
		SELECT GREATEST(
			COALESCE((SELECT MAX(updated_at) FROM trader_period_metrics WHERE venue_id = $1), '1970-01-01'::timestamptz),
			COALESCE((SELECT MAX(updated_at) FROM trader_equity_daily WHERE venue_id = $1), '1970-01-01'::timestamptz),
			COALESCE((SELECT MAX(updated_at) FROM trader_daily_stats WHERE venue_id = $1), '1970-01-01'::timestamptz),
			COALESCE((SELECT MAX(updated_at) FROM trader_positions WHERE venue_id = $1), '1970-01-01'::timestamptz),
			COALESCE((SELECT MAX(updated_at) FROM trader_trades WHERE venue_id = $1), '1970-01-01'::timestamptz),
			COALESCE((SELECT MAX(updated_at) FROM trader_registry WHERE venue_id = $1), '1970-01-01'::timestamptz)
		)`, venueID)
	if err := row.Scan(&watermark); err != nil {
		p.logf("projector: watermark: %v", err)
		return
	}

	state, err := p.repo.GetProjectorState(ctx, venueID)
	if err != nil {
		p.logf("projector: state: %v", err)
	}
	if state != nil && state.RefreshStatus == "ready" && !watermark.After(state.LastSourceWatermark) {
		// skip rebuild
		return
	}

	// update status running
	runningState := &BucketProjectorState{
		VenueID:             venueID,
		LastSourceWatermark: watermark,
		LastRefreshedAt:     time.Now().UTC(),
		RefreshStatus:       "running",
	}
	_ = p.repo.UpsertProjectorState(ctx, runningState)

	venueCode, err := p.repo.VenueCodeByID(ctx, venueID)
	if err != nil || venueCode == "" {
		venueCode = DefaultVenue
	}

	kinds := []string{"pnl", "account"}
	periods := []string{"1D", "7D", "30D", "ALL"}
	bucketIDs := map[string][]string{
		"pnl":     {"extremely_profitable", "very_profitable", "profitable", "unprofitable", "very_unprofitable", "rekt"},
		"account": {"apex", "whale", "large", "medium", "small"},
	}

	rebuildErr := func() error {
		for _, kind := range kinds {
			for _, bucketID := range bucketIDs[kind] {
				for _, period := range periods {
					// wallets
					wallets, err := p.repo.BucketWalletAddresses(ctx, venueID, kind, bucketID, period)
					if err != nil {
						return err
					}
					if len(wallets) == 0 {
						continue
					}
					// detail (default range 30D)
					detail, err := p.svc.computeBucketDetail(ctx, venueCode, kind, bucketID, period, "30D")
					if err != nil {
						return err
					}
					if err := p.repo.UpsertBucketDetail(ctx, venueID, kind, bucketID, period, "30D", detail, time.Now().UTC()); err != nil {
						return err
					}
					// members (full list via repo, page all)
					memberRows, _, err := p.repo.BucketWallets(ctx, venueID, kind, bucketID, period, periodRangeStart(period, time.Now().UTC()), "equity", "desc", 1, 1000)
					if err != nil {
						return err
					}
					// convert
					rm := make([]repoBucketWallet, 0, len(memberRows))
					for _, r := range memberRows {
						rm = append(rm, r)
					}
					if err := p.repo.UpsertBucketMembers(ctx, venueID, kind, bucketID, period, rm); err != nil {
						return err
					}
					// markets
					rangeStart := time.Now().UTC().AddDate(0, 0, -30+1).Truncate(24 * time.Hour)
					markets, _, _, err := p.repo.BucketMarkets(ctx, venueID, wallets, rangeStart, "", "notional", "desc", 1, 1000)
					if err != nil {
						return err
					}
					mr := make([]BucketMarketRow, len(markets))
					copy(mr, markets)
					p.svc.enrichBucketMarkets(ctx, venueID, mr)
					if err := p.repo.UpsertBucketMarkets(ctx, venueID, kind, bucketID, period, "30D", mr); err != nil {
						return err
					}
					// counts
					posCount, tradeCount, _ := p.repo.BucketCoverage(ctx, venueID, wallets)
					_ = posCount
					_ = tradeCount
					if err := p.repo.UpsertBucketCounts(ctx, venueID, kind, bucketID, period, len(wallets), len(markets)); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}()

	duration := int(time.Since(start).Milliseconds())
	if rebuildErr != nil {
		p.logf("projector: rebuild failed: %v", rebuildErr)
		errState := &BucketProjectorState{
			VenueID:             venueID,
			LastSourceWatermark: stateWatermark(state),
			LastRefreshedAt:     time.Now().UTC(),
			RefreshDurationMs:   duration,
			RefreshStatus:       "error",
		}
		msg := rebuildErr.Error()
		errState.LastError = &msg
		_ = p.repo.UpsertProjectorState(ctx, errState)
		return
	}

	readyState := &BucketProjectorState{
		VenueID:             venueID,
		LastSourceWatermark: watermark,
		LastRefreshedAt:     time.Now().UTC(),
		RefreshDurationMs:   duration,
		RefreshStatus:       "ready",
	}
	_ = p.repo.UpsertProjectorState(ctx, readyState)
}

func stateWatermark(s *BucketProjectorState) time.Time {
	if s == nil {
		return time.Unix(0, 0).UTC()
	}
	return s.LastSourceWatermark
}

var _ = singleflight.Group{}
