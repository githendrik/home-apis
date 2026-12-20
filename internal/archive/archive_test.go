package archive

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/githendrik/home-apis/internal/solar"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	return &Store{Dir: t.TempDir(), Loc: zurich(t)}
}

func zurich(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Zurich")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestSaveLoadRoundTrip(t *testing.T) {
	st := testStore(t)
	want := &DayFile{
		Date:      "2026-12-01",
		Complete:  true,
		PV:        map[string]*int{"12:00": ptr(8200), "12:01": ptr(8100)},
		Load:      map[string]*int{"12:00": ptr(350)},
		PVWh:      16350,
		LoadWh:    700,
		FetchedAt: "2026-12-02T00:10:00Z",
	}
	if err := st.Save(want); err != nil {
		t.Fatal(err)
	}
	got, err := st.Load("2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("\n got %+v\nwant %+v", got, want)
	}
	raw, err := os.ReadFile(filepath.Join(st.Dir, "2026-12-01.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{`"date"`, `"complete"`, `"pv_w"`, `"load_w"`, `"pv_wh"`, `"load_wh"`, `"fetched_at"`} {
		if !strings.Contains(string(raw), name) {
			t.Fatalf("field %s missing in\n%s", name, raw)
		}
	}
}

func ptr(w int) *int { return &w }

func TestSaveIsAtomic(t *testing.T) {
	st := testStore(t)
	df := &DayFile{Date: "2026-12-01", PV: map[string]*int{}, Load: map[string]*int{}}
	if err := st.Save(df); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(st.Dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
	info, err := os.Stat(filepath.Join(st.Dir, "2026-12-01.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, want 0600", info.Mode().Perm())
	}
}

func TestTotals(t *testing.T) {
	m := map[string]*int{}
	for i := 0; i < 60; i++ {
		m[fmt.Sprintf("%02d:%02d", i/60, i%60)] = ptr(1000)
	}
	m["12:34"] = nil // a key without a reading contributes nothing
	if got := Totals(m); got != 1000 {
		t.Fatalf("Totals=%d, want 1000", got)
	}
	if got := Totals(nil); got != 0 {
		t.Fatalf("Totals(nil)=%d, want 0", got)
	}
}

func TestLoadMissingIsErrNotExist(t *testing.T) {
	st := testStore(t)
	_, err := st.Load("2026-12-01")
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("want fs.ErrNotExist, got %v", err)
	}
}

func TestUpsertMarksCompleteOnlyForPastDays(t *testing.T) {
	st := testStore(t)
	dm := func(date string) *solar.DayMinutes {
		return &solar.DayMinutes{
			Date: date,
			PV:   map[string]*int{"12:00": ptr(8200)},
			Load: map[string]*int{"12:00": ptr(350)},
		}
	}

	// mid-day fetch of today: not complete
	zurichNoon := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC) // 11:00 Zurich
	if err := st.UpsertFromDayMinutes(dm("2026-12-03"), zurichNoon); err != nil {
		t.Fatal(err)
	}
	if df, _ := st.Load("2026-12-03"); df.Complete {
		t.Fatal("today marked complete")
	}

	// a past day is complete the moment it is fetched
	if err := st.UpsertFromDayMinutes(dm("2026-12-02"), zurichNoon); err != nil {
		t.Fatal(err)
	}
	df, err := st.Load("2026-12-02")
	if err != nil {
		t.Fatal(err)
	}
	if !df.Complete || df.PVWh != 137 { // 8200 W for 1 min = 136.7 Wh
		t.Fatalf("past day %+v", df)
	}

	// 23:30 UTC on Dec 3 is already Dec 4 in Zurich: Dec 3 is the past.
	justAfterMidnight := time.Date(2026, 12, 3, 23, 30, 0, 0, time.UTC)
	if err := st.UpsertFromDayMinutes(dm("2026-12-03"), justAfterMidnight); err != nil {
		t.Fatal(err)
	}
	if df, _ := st.Load("2026-12-03"); !df.Complete {
		t.Fatal("yesterday (Zurich) not marked complete")
	}
	if df, _ := st.Load("2026-12-03"); df.FetchedAt != "2026-12-03T23:30:00Z" {
		t.Fatalf("fetched_at %q", df.FetchedAt)
	}
}

func TestBackfillTargets(t *testing.T) {
	st := testStore(t)
	write := func(date string, complete bool) {
		t.Helper()
		if err := st.Save(&DayFile{Date: date, Complete: complete, PV: map[string]*int{}, Load: map[string]*int{}}); err != nil {
			t.Fatal(err)
		}
	}
	write("2026-12-06", true)  // complete past day → not targeted
	write("2026-12-07", false) // incomplete past day → targeted
	write("2026-12-09", false) // newest incomplete → targeted first
	// 2026-12-08 missing → targeted
	// 2026-12-05 missing but outside the window → not targeted

	got := st.BackfillTargets(5, "2026-12-10")
	want := []string{"2026-12-09", "2026-12-08", "2026-12-07"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("targets\n got %v\nwant %v", got, want)
	}
}
