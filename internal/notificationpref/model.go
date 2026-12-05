package notificationpref

import "time"

// Preferences is the global per-type notification toggle set for one user.
type Preferences struct {
	LiquidationWarnings bool      `json:"liquidation_warnings"`
	OrderAlgoFills      bool      `json:"order_algo_fills"`
	DepositsWithdrawals bool      `json:"deposits_withdrawals"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// Patch is a partial update; nil fields are left unchanged.
type Patch struct {
	LiquidationWarnings *bool `json:"liquidation_warnings"`
	OrderAlgoFills      *bool `json:"order_algo_fills"`
	DepositsWithdrawals *bool `json:"deposits_withdrawals"`
}

func (p Patch) Empty() bool {
	return p.LiquidationWarnings == nil && p.OrderAlgoFills == nil && p.DepositsWithdrawals == nil
}
