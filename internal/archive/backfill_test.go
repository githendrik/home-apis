package archive

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/githendrik/home-apis/internal/solar"
)

// stubSource answers DayMinutes from a map, recording the fetch order.
type stubSource struct {
	fetches []string
	errs    map[string]error
}

func (s *stubSource) DayMinutes(_ context.Context, date string) (*solar.DayMinutes, error) {
	s.fetches = append(s.fetches, date)
	if err, ok := s.errs[date]; ok {
		return nil, err
	}
	return &solar.DayMinutes{
		Date: date,
		PV:   map[string]*int{"12:00": ptr(1000)},
		Load: map[string]*int{"12:00": ptr(500)},
	}, nil
}

// With an empty store and window 5 ending 2026-12-10, the targets are
// 12-09 … 12-06, all missing, newest first.
func TestBackfillContinuesAfterSourceError(t *testing.T) {
	st := testStore(t)
	src := &stubSource{errs: map[string]error{"2026-12-08": fmt.Errorf("HTTP 503")}}

	rep, err := Backfill(context.Background(), st, src, 5, "2026-12-10")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"2026-12-09", "2026-12-07", "2026-12-06"}; !reflect.DeepEqual(rep.Fetched, want) {
		t.Fatalf("fetched\n got %v\nwant %v", rep.Fetched, want)
	}
	if !strings.Contains(rep.Failed["2026-12-08"], "503") {
		t.Fatalf("failed map %+v", rep.Failed)
	}
	if want := []string{"2026-12-09", "2026-12-08", "2026-12-07", "2026-12-06"}; !reflect.DeepEqual(src.fetches, want) {
		t.Fatalf("fetches %v — the walk must continue past a failure", src.fetches)
	}
}

func TestBackfillSkipsCompleteDays(t *testing.T) {
	st := testStore(t)
	if err := st.Save(&DayFile{Date: "2026-12-09", Complete: true, PV: map[string]*int{}, Load: map[string]*int{}}); err != nil {
		t.Fatal(err)
	}
	src := &stubSource{}

	rep, err := Backfill(context.Background(), st, src, 5, "2026-12-10")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range src.fetches {
		if d == "2026-12-09" {
			t.Fatal("fetched a complete day")
		}
	}
	if len(rep.Fetched) != 3 || len(rep.Failed) != 0 || len(rep.Skipped) != 0 {
		t.Fatalf("report %+v", rep)
	}
}

func TestBackfillWindowOrder(t *testing.T) {
	st := testStore(t)
	src := &stubSource{}

	if _, err := Backfill(context.Background(), st, src, 4, "2026-12-10"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"2026-12-09", "2026-12-08", "2026-12-07"}; !reflect.DeepEqual(src.fetches, want) {
		t.Fatalf("fetches %v, want newest first %v", src.fetches, want)
	}
}

func TestBackfillClassifiesNoDataAsSkipped(t *testing.T) {
	st := testStore(t)
	src := &stubSource{errs: map[string]error{
		"2026-12-08": fmt.Errorf("sems day minutes: %w for 2026-12-08", solar.ErrNoData),
	}}

	rep, err := Backfill(context.Background(), st, src, 5, "2026-12-10")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"2026-12-08"}; !reflect.DeepEqual(rep.Skipped, want) {
		t.Fatalf("skipped %v, want %v", rep.Skipped, want)
	}
	if len(rep.Failed) != 0 {
		t.Fatalf("no-data must not be a failure: %+v", rep.Failed)
	}
	if len(rep.Fetched) != 3 {
		t.Fatalf("fetched %v", rep.Fetched)
	}
}

func TestBackfillHonoursCancelledContext(t *testing.T) {
	st := testStore(t)
	src := &stubSource{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	rep, err := Backfill(ctx, st, src, 5, "2026-12-10")
	if err == nil {
		t.Fatal("expected the context error")
	}
	if len(src.fetches) != 0 || len(rep.Fetched) != 0 {
		t.Fatalf("fetches after cancel: %v", src.fetches)
	}
}
