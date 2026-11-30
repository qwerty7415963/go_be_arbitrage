package trader

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
)

// partialDexFake fails the default (main) dex while a named perp dex succeeds.
type partialDexFake struct {
	defaultState *hyperliquid.ClearinghouseState
	defaultErr   error
	namedErr     error
}

func (f *partialDexFake) FetchPerpDexs(_ context.Context) ([]string, error) {
	return []string{"xyz"}, nil
}

func (f *partialDexFake) FetchClearinghouseState(_ context.Context, _ string, dex ...string) (*hyperliquid.ClearinghouseState, error) {
	if len(dex) == 0 || dex[0] == "" {
		return f.defaultState, f.defaultErr
	}
	if f.namedErr != nil {
		return nil, f.namedErr
	}
	return &hyperliquid.ClearinghouseState{}, nil
}

// The default dex holds account value + primary positions. A named-dex-only
// result must not be presented as a complete "ready" empty wallet.
func TestFetchPositionsForDexes_DefaultDexFailureReturnsError(t *testing.T) {
	fake := &partialDexFake{defaultErr: errors.New("429 rate limited")}
	snap, err := fetchPositionsForDexes(context.Background(), fake, "0xabc", []string{"xyz"})
	if err == nil {
		t.Fatalf("want error when default dex fails, got snapshot %+v", snap)
	}
}

// A named-dex failure is non-fatal as long as the default dex succeeded.
func TestFetchPositionsForDexes_NamedDexFailureNonFatal(t *testing.T) {
	var st hyperliquid.ClearinghouseState
	if err := json.Unmarshal([]byte(`{"marginSummary":{"accountValue":"1000"},"assetPositions":[{"type":"oneWay","position":{"coin":"BTC","szi":"1","entryPx":"100","positionValue":"100"}}]}`), &st); err != nil {
		t.Fatal(err)
	}
	fake := &partialDexFake{defaultState: &st, namedErr: errors.New("boom")}
	snap, err := fetchPositionsForDexes(context.Background(), fake, "0xabc", []string{"xyz"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(snap.Positions) != 1 {
		t.Fatalf("want 1 position from default dex, got %d", len(snap.Positions))
	}
}
