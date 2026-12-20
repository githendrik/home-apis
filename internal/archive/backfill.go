package archive

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/githendrik/home-apis/internal/solar"
)

// Report summarizes one backfill run.
type Report struct {
	Fetched []string          // days stored (newest first)
	Skipped []string          // days the source has no data for (e.g. before the plant existed)
	Failed  map[string]string // day → error
}

// sleepUntil is the wait seam; tests replace it to avoid real sleeping.
var sleepUntil = func(ctx context.Context, until time.Time) error {
	t := time.NewTimer(time.Until(until))
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// waitOf reports the source's active cooldown, when it exposes one.
func waitOf(src solar.DayMinutesSource) (time.Time, bool) {
	wc, ok := src.(solar.WaitChecker)
	if !ok {
		return time.Time{}, false
	}
	return wc.WaitActive()
}

// Backfill fetches every target day (see Store.BackfillTargets) newest
// first and upserts it. One failing day never stops the walk: no retries
// are added beyond the source's own rules. When the source reports an
// active cooldown, the walk waits it out once and retries that day; a
// failure that survives the cooldown means session-level trouble, and the
// walk stops cleanly (its report still describes what happened). A
// cancelled context stops the run and is returned as the error.
func Backfill(ctx context.Context, st *Store, src solar.DayMinutesSource, window int, today string) (Report, error) {
	rep := Report{Failed: map[string]string{}}
	for _, date := range st.BackfillTargets(window, today) {
		if ctx.Err() != nil {
			return rep, ctx.Err()
		}
		dm, err := src.DayMinutes(ctx, date)
		waited := false
		if err != nil {
			if until, active := waitOf(src); active {
				waited = true
				if werr := sleepUntil(ctx, until); werr != nil {
					return rep, werr
				}
				dm, err = src.DayMinutes(ctx, date)
			}
		}
		if err != nil {
			switch {
			case errors.Is(err, solar.ErrNoData):
				rep.Skipped = append(rep.Skipped, date)
			default:
				rep.Failed[date] = err.Error()
			}
			if waited && !errors.Is(err, solar.ErrNoData) {
				return rep, fmt.Errorf("source still failing after its cooldown (last error: %v)", err)
			}
			continue
		}
		if err := st.UpsertFromDayMinutes(dm, time.Now()); err != nil {
			rep.Failed[date] = err.Error()
			continue
		}
		rep.Fetched = append(rep.Fetched, date)
	}
	return rep, nil
}

// String renders the report for one log line.
func (r Report) String() string {
	return fmt.Sprintf("fetched=%d skipped=%d failed=%d", len(r.Fetched), len(r.Skipped), len(r.Failed))
}
