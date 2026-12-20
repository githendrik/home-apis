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

// Backfill fetches every target day (see Store.BackfillTargets) newest
// first and upserts it. One failing day never stops the walk: the source's
// own wait rules throttle retries, so none are added here. A cancelled
// context stops the run and is returned as the error.
func Backfill(ctx context.Context, st *Store, src solar.DayMinutesSource, window int, today string) (Report, error) {
	rep := Report{Failed: map[string]string{}}
	for _, date := range st.BackfillTargets(window, today) {
		if ctx.Err() != nil {
			return rep, ctx.Err()
		}
		dm, err := src.DayMinutes(ctx, date)
		if err != nil {
			if errors.Is(err, solar.ErrNoData) {
				rep.Skipped = append(rep.Skipped, date)
			} else {
				rep.Failed[date] = err.Error()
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
