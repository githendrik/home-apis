package solar

import (
	"context"
	"math"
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
