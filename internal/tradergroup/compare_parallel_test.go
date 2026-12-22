package tradergroup

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

func TestRunCompareGroupWork_BoundedConcurrencyAndOrder(t *testing.T) {
	ids := make([]uuid.UUID, 10)
	indexByID := make(map[uuid.UUID]int, len(ids))
	for i := range ids {
		ids[i] = uuid.New()
		indexByID[ids[i]] = i
	}

	entered := make(chan int, len(ids))
	release := make(chan struct{})
	done := make(chan struct{})
	var groups []CompareGroup
	var series []CompareSeries
	var err error

	go func() {
		defer close(done)
		groups, series, err = runCompareGroupWork(context.Background(), ids, func(ctx context.Context, gid uuid.UUID) (CompareGroup, CompareSeries, error) {
			idx := indexByID[gid]
			entered <- idx
			<-release
			return CompareGroup{ID: gid, MemberCount: idx}, CompareSeries{GroupID: gid, Points: []ComparePoint{}}, nil
		})
	}()

	for i := 0; i < compareGroupConcurrency; i++ {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("expected 4 groups to start concurrently")
		}
	}
	select {
	case idx := <-entered:
		t.Fatalf("group %d started while 4 groups were already in flight", idx)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runCompareGroupWork did not finish")
	}
	if err != nil {
		t.Fatalf("runCompareGroupWork: %v", err)
	}
	if len(groups) != len(ids) || len(series) != len(ids) {
		t.Fatalf("result lengths: groups=%d series=%d want %d", len(groups), len(series), len(ids))
	}
	for i, id := range ids {
		if groups[i].ID != id || groups[i].MemberCount != i {
			t.Errorf("group[%d] = %+v want id=%s member_count=%d", i, groups[i], id, i)
		}
		if series[i].GroupID != id {
			t.Errorf("series[%d] group=%s want %s", i, series[i].GroupID, id)
		}
	}
}

func TestRunCompareGroupWork_DeterministicErrorPrecedence(t *testing.T) {
	ids := make([]uuid.UUID, 6)
	indexByID := make(map[uuid.UUID]int, len(ids))
	for i := range ids {
		ids[i] = uuid.New()
		indexByID[ids[i]] = i
	}
	lowIdxErr := errors.New("index 1 failed")
	highIdxErr := errors.New("index 4 failed")
	var completed atomic.Int32

	groups, series, err := runCompareGroupWork(context.Background(), ids, func(ctx context.Context, gid uuid.UUID) (CompareGroup, CompareSeries, error) {
		defer completed.Add(1)
		idx := indexByID[gid]
		if idx == 4 {
			time.Sleep(15 * time.Millisecond)
			return CompareGroup{}, CompareSeries{}, highIdxErr
		}
		if idx == 1 {
			return CompareGroup{}, CompareSeries{}, lowIdxErr
		}
		return CompareGroup{ID: gid}, CompareSeries{GroupID: gid}, nil
	})
	if !errors.Is(err, lowIdxErr) {
		t.Fatalf("error = %v want lowest failed request index error %v", err, lowIdxErr)
	}
	if groups != nil || series != nil {
		t.Fatalf("must not return partial results on error: groups=%v series=%v", groups, series)
	}
	if got := completed.Load(); got != int32(len(ids)) {
		t.Fatalf("completed work=%d want %d (all in-flight work must finish)", got, len(ids))
	}
}

func TestRepo_Compare_Validation(t *testing.T) {
	repo := &Repository{}
	ctx := context.Background()
	uid := uuid.New()

	_, err := repo.Compare(ctx, uid, []uuid.UUID{uuid.New()}, "30D")
	assertDomainCode(t, err, domain.ErrCodeCompareTooFew)

	tooMany := make([]uuid.UUID, 11)
	for i := range tooMany {
		tooMany[i] = uuid.New()
	}
	_, err = repo.Compare(ctx, uid, tooMany, "30D")
	assertDomainCode(t, err, domain.ErrCodeCompareTooMany)
}

func assertDomainCode(t *testing.T, err error, want domain.ErrorCode) {
	t.Helper()
	var appErr *domain.AppError
	if !errors.As(err, &appErr) {
		t.Fatalf("expected AppError, got %T (%v)", err, err)
	}
	if appErr.Code != want {
		t.Fatalf("error code=%s want %s", appErr.Code, want)
	}
}
