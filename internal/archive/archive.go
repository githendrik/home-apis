// Package archive stores per-minute solar data as one JSON file per day:
// archive/YYYY-MM-DD.json. Files are the private homelab record (kept
// forever) and the source for the public site build; the publisher only
// ever reads them.
package archive

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/githendrik/home-apis/internal/solar"
)

// DayFile is one day's archived data. Minute keys are local wall clock
// ("HH:MM"); on fall-back days the repeated hour is suffixed "#2"
// ("02:30#2"). An absent key is a minute without data — never a fabricated
// zero; a measured 0 W is stored as 0.
type DayFile struct {
	Date      string          `json:"date"`
	Complete  bool            `json:"complete"`
	PV        map[string]*int `json:"pv_w"`
	Load      map[string]*int `json:"load_w"`
	PVWh      int             `json:"pv_wh"`
	LoadWh    int             `json:"load_wh"`
	FetchedAt string          `json:"fetched_at"`
}

// Totals sums per-minute watts into watt-hours (each minute contributes
// W/60), rounded half away from zero. Keys without a reading (nil) and
// missing minutes contribute nothing.
func Totals(minutes map[string]*int) int {
	sum := 0.0
	for _, w := range minutes {
		if w != nil {
			sum += float64(*w) / 60
		}
	}
	return int(math.Round(sum))
}

// Store keeps one JSON file per day under Dir. Loc is the zone "today" is
// judged in (the plant's zone); nil means UTC.
type Store struct {
	Dir string
	Loc *time.Location
}

func (st *Store) path(date string) string { return filepath.Join(st.Dir, date+".json") }

func (st *Store) loc() *time.Location {
	if st.Loc == nil {
		return time.UTC
	}
	return st.Loc
}

// Load reads one day-file; the error wraps fs.ErrNotExist for days that
// were never archived.
func (st *Store) Load(date string) (*DayFile, error) {
	data, err := os.ReadFile(st.path(date))
	if err != nil {
		return nil, err
	}
	var df DayFile
	if err := json.Unmarshal(data, &df); err != nil {
		return nil, fmt.Errorf("archive %s: %w", date, err)
	}
	return &df, nil
}

// Save writes the day-file atomically: temp file + rename, mode 0600.
func (st *Store) Save(df *DayFile) error {
	if err := os.MkdirAll(st.Dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(df, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := filepath.Join(st.Dir, fmt.Sprintf(".tmp-%s-%d.json", df.Date, time.Now().UnixNano()))
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, st.path(df.Date))
}

// Dates lists the archived dates, sorted oldest first. Temp files are
// ignored; a missing directory means no archive yet.
func (st *Store) Dates() ([]string, error) {
	entries, err := os.ReadDir(st.Dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var dates []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, ".tmp-") {
			continue
		}
		dates = append(dates, strings.TrimSuffix(name, ".json"))
	}
	sort.Strings(dates)
	return dates, nil
}

// UpsertFromDayMinutes stores one day's fetched data, replacing any previous
// content for that date — the latest fetch is the freshest view of the day.
// complete is only set for days strictly before the local "today" of the
// fetch: a day is never marked complete while it can still grow.
func (st *Store) UpsertFromDayMinutes(dm *solar.DayMinutes, now time.Time) error {
	today := now.In(st.loc()).Format("2006-01-02")
	df := &DayFile{
		Date:      dm.Date,
		Complete:  dm.Date < today,
		PV:        dm.PV,
		Load:      dm.Load,
		PVWh:      Totals(dm.PV),
		LoadWh:    Totals(dm.Load),
		FetchedAt: now.UTC().Format(time.RFC3339),
	}
	return st.Save(df)
}

// BackfillTargets returns the dates within the last `window` days (the
// window includes today), strictly before today, whose day-file is missing
// or incomplete — newest first, so the site's window heals from its newest
// end. today must be a YYYY-MM-DD local date.
func (st *Store) BackfillTargets(window int, today string) []string {
	t, err := time.ParseInLocation("2006-01-02", today, time.UTC)
	if err != nil {
		return nil
	}
	var targets []string
	for i := 1; i < window; i++ {
		date := t.AddDate(0, 0, -i).Format("2006-01-02")
		df, err := st.Load(date)
		if err != nil || !df.Complete {
			targets = append(targets, date)
		}
	}
	return targets
}
