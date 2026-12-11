package copytrade

import (
	"context"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const riskDayLayout = "2006-01-02"

type riskEvaluation struct {
	Reason         string
	PausedBy       string
	DayStartEquity float64
	DayKey         string
	PeakEquity     float64
}

// evaluateOpenRisk applies contract D8 in order: day rollover, existing pause,
// daily loss, drawdown, exposure, per-coin notional and position count.
func evaluateOpenRisk(a *accountRecord, equity float64, positions []*PaperPosition, marks map[string]float64,
	coin, side string, addNotional float64, now time.Time) riskEvaluation {
	ev := riskEvaluation{}
	if a == nil || !a.RiskEnabled {
		return ev
	}
	today := now.UTC().Format(riskDayLayout)
	dayStart := equity
	dayKey := today
	newDay := true
	if a.DayKey != nil && *a.DayKey == today && a.DayStartEquity != nil {
		dayStart = *a.DayStartEquity
		newDay = false
	}
	peak := equity
	if a.PeakEquity != nil && *a.PeakEquity > peak {
		peak = *a.PeakEquity
	}
	ev.DayStartEquity = dayStart
	ev.DayKey = dayKey
	ev.PeakEquity = peak

	paused := ""
	if a.PausedBy != nil {
		paused = *a.PausedBy
	}
	if paused == "daily_loss" && newDay {
		paused = ""
	}
	ev.PausedBy = paused
	if paused != "" {
		ev.Reason = reasonForPause(paused)
		return ev
	}

	if a.DailyLossPct != nil && *a.DailyLossPct > 0 && dayStart > 0 {
		lossPct := (dayStart - equity) / dayStart * 100
		if lossPct >= *a.DailyLossPct-epsilon {
			ev.PausedBy = "daily_loss"
			ev.Reason = ReasonRiskDailyLoss
			return ev
		}
	}
	if a.DrawdownPct != nil && *a.DrawdownPct > 0 && peak > 0 {
		ddPct := (peak - equity) / peak * 100
		if ddPct >= *a.DrawdownPct-epsilon {
			ev.PausedBy = "drawdown"
			ev.Reason = ReasonRiskDrawdown
			return ev
		}
	}

	if a.MaxExposurePct != nil && *a.MaxExposurePct > 0 {
		limit := equity * *a.MaxExposurePct / 100
		total := addNotional
		for _, p := range positions {
			if p == nil || p.Status != PositionOpen {
				continue
			}
			total += positionMarkNotional(p, marks)
		}
		if total > limit+epsilon {
			ev.Reason = ReasonRiskExposure
			return ev
		}
	}
	if a.MaxCoinNotionalPct != nil && *a.MaxCoinNotionalPct > 0 {
		limit := equity * *a.MaxCoinNotionalPct / 100
		total := addNotional
		for _, p := range positions {
			if p == nil || p.Status != PositionOpen || p.Coin != coin {
				continue
			}
			total += positionMarkNotional(p, marks)
		}
		if total > limit+epsilon {
			ev.Reason = ReasonRiskCoinNotional
			return ev
		}
	}
	if a.MaxOpenPositions != nil && *a.MaxOpenPositions > 0 {
		count := 0
		same := false
		for _, p := range positions {
			if p == nil || p.Status != PositionOpen {
				continue
			}
			count++
			if p.Coin == coin && p.Side == side {
				same = true
			}
		}
		projected := count
		if !same {
			projected++
		}
		if projected > *a.MaxOpenPositions {
			ev.Reason = ReasonRiskMaxPositions
			return ev
		}
	}
	return ev
}

func positionMarkNotional(p *PaperPosition, marks map[string]float64) float64 {
	mark := p.EntryPrice
	if m, ok := marks[p.Coin]; ok && m > 0 {
		mark = m
	}
	return math.Abs(p.Size * mark)
}

func reasonForPause(paused string) string {
	switch paused {
	case "daily_loss":
		return ReasonRiskDailyLoss
	case "drawdown":
		return ReasonRiskDrawdown
	default:
		return ReasonRiskPaused
	}
}

// persistRiskEvaluation writes the day/peak baseline and pause state. It is a
// no-op for accounts with risk disabled.
func persistRiskEvaluation(ctx context.Context, tx pgx.Tx, accountID uuid.UUID, a *accountRecord, ev riskEvaluation) error {
	if a == nil || !a.RiskEnabled {
		return nil
	}
	_, err := tx.Exec(ctx, `
		UPDATE paper_accounts
		SET day_start_equity=$2, day_key=$3, peak_equity=$4,
		    paused_by=NULLIF($5::text,''),
		    paused_at=CASE
		        WHEN NULLIF($5::text,'') IS NULL THEN NULL
		        WHEN paused_by IS DISTINCT FROM NULLIF($5::text,'') THEN NOW()
		        ELSE paused_at
		    END,
		    updated_at=NOW()
		WHERE id=$1`,
		accountID, ev.DayStartEquity, ev.DayKey, ev.PeakEquity, ev.PausedBy)
	return err
}
