package solar

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"
)

// DayMinutes is one day's per-minute production and consumption, keyed by
// local wall-clock minute ("HH:MM"); on fall-back days the repeated hour
// gets a "#2" suffix ("02:30#2"). An absent key is a minute without data —
// never a fabricated zero.
type DayMinutes struct {
	Date string
	PV   map[string]*int
	Load map[string]*int
}

// DayMinutesSource is implemented by sources that can produce per-minute
// data for an arbitrary date (today, or a past day within SEMS+ retention).
type DayMinutesSource interface {
	DayMinutes(ctx context.Context, date string) (*DayMinutes, error)
}

// DayMinutesSink receives the raw per-minute data behind every History
// fetch (implemented by the archive store). A failing sink must never
// break the history itself.
type DayMinutesSink interface {
	UpsertFromDayMinutes(dm *DayMinutes, now time.Time) error
}

// WaitChecker is implemented by sources with cooldown rules (rate limits,
// rejected logins); a backfill walk uses it to wait out an active cooldown
// instead of turning the rest of the window into instant failures.
type WaitChecker interface {
	WaitActive() (until time.Time, active bool)
}

// semsStatsRow is one series of a statisticsAndPreV2 response.
type semsStatsRow struct {
	Item      string `json:"item"`
	PowerData []struct {
		Tp    string `json:"tp"`
		Power any    `json:"power"`
	} `json:"powerData"`
}

// parseDayMinutes converts a statisticsAndPreV2 response into per-minute
// watt maps: kW values become W (rounded half away from zero), points with
// a null power (the end-of-data sentinel) or from another date are skipped,
// and a tp repeated on a fall-back day gets a "#2" suffix.
func parseDayMinutes(date string, loc *time.Location, rows []semsStatsRow) *DayMinutes {
	dm := &DayMinutes{Date: date, PV: map[string]*int{}, Load: map[string]*int{}}
	for _, row := range rows {
		into := dm.PV
		switch row.Item {
		case "pSystem":
		case "pConsum":
			into = dm.Load
		default:
			continue
		}
		for _, p := range row.PowerData {
			kw, ok := semsNumber(map[string]any{"v": p.Power}, "v")
			if !ok {
				continue
			}
			t, err := time.ParseInLocation("2006-01-02 15:04:05", p.Tp, loc)
			if err != nil || t.Format("2006-01-02") != date {
				continue
			}
			w := int(math.Round(kw * 1000))
			key := t.Format("15:04")
			if _, dup := into[key]; dup {
				key += "#2"
				if _, dup := into[key]; dup {
					continue // a third reading for one wall minute: keep the first two
				}
			}
			into[key] = &w
		}
	}
	return dm
}

// MinutePoints expands the per-minute maps into time-stamped points for
// BuildHistory. The "#2" fall-back duplicate resolves to the same instant
// as its base minute — harmless: both wall-clock minutes still count
// toward the energy total, which is what a 25-hour day should do.
func (dm *DayMinutes) MinutePoints(loc *time.Location) (pv, load []MinutePoint) {
	day, err := time.ParseInLocation("2006-01-02", dm.Date, loc)
	if err != nil {
		return nil, nil
	}
	minuteTime := func(key string) time.Time {
		t, err := time.ParseInLocation("15:04", strings.TrimSuffix(key, "#2"), loc)
		if err != nil {
			return time.Time{}
		}
		return time.Date(day.Year(), day.Month(), day.Day(), t.Hour(), t.Minute(), 0, 0, loc)
	}
	add := func(m map[string]*int) []MinutePoint {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var pts []MinutePoint
		for _, k := range keys {
			if m[k] == nil {
				continue
			}
			at := minuteTime(k)
			if at.IsZero() {
				continue
			}
			pts = append(pts, MinutePoint{At: at, W: float64(*m[k])})
		}
		return pts
	}
	return add(dm.PV), add(dm.Load)
}
