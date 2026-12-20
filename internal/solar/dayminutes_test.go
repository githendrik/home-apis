package solar

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// statsPayload builds a statisticsAndPreV2 response data payload like the real API's.
func statsPayload(rows ...map[string]any) map[string]any {
	return map[string]any{"dataList": rows}
}

func wattsAt(t *testing.T, m map[string]*int, key string) int {
	t.Helper()
	v, ok := m[key]
	if !ok {
		t.Fatalf("minute %q missing", key)
	}
	return *v
}

func dayMinutesOf(t *testing.T, src Source, date string) (*DayMinutes, error) {
	t.Helper()
	dms, ok := src.(DayMinutesSource)
	if !ok {
		t.Fatal("source does not implement DayMinutesSource")
	}
	return dms.DayMinutes(context.Background(), date)
}

func TestParseDayMinutesKwToWatts(t *testing.T) {
	f := newFakeSems(t)
	src, _ := newTestSems(t, f, semsTestPassword)
	f.statsData = statsPayload(
		map[string]any{
			"item": "pSystem",
			"powerData": []any{
				map[string]any{"tp": "2026-12-18 06:00:00", "power": 0.234},
				map[string]any{"tp": "2026-12-18 06:01:00", "power": "0.512"},           // SEMS+ also sends strings
				map[string]any{"tp": "2026-12-17 23:59:00", "power": 9.999},             // stray point from another date
				map[string]any{"tp": "2026-12-18 06:02:00", "power": nil, "isCE": true}, // end-of-data sentinel
			},
		},
		map[string]any{
			"item":      "pConsum",
			"powerData": []any{map[string]any{"tp": "2026-12-18 06:00:00", "power": 0.808}},
		},
	)

	dm, err := dayMinutesOf(t, src, "2026-12-18")
	if err != nil {
		t.Fatal(err)
	}
	if dm.Date != "2026-12-18" {
		t.Fatalf("date %q", dm.Date)
	}
	if got := wattsAt(t, dm.PV, "06:00"); got != 234 {
		t.Fatalf(`PV["06:00"]=%d, want 234 (kW→W)`, got)
	}
	if got := wattsAt(t, dm.PV, "06:01"); got != 512 {
		t.Fatalf(`PV["06:01"]=%d, want 512 (string kW)`, got)
	}
	if _, ok := dm.PV["06:02"]; ok {
		t.Fatal("null sentinel stored as a minute")
	}
	if _, ok := dm.PV["23:59"]; ok {
		t.Fatal("other-date point stored")
	}
	if got := wattsAt(t, dm.Load, "06:00"); got != 808 {
		t.Fatalf(`Load["06:00"]=%d, want 808`, got)
	}
	if f.statsBody["startTime"] != "2026-12-18 00:00:00" || f.statsBody["endTime"] != "2026-12-18 23:59:59" {
		t.Fatalf("request not for the requested date: %+v", f.statsBody)
	}
	if f.badSignatures != 0 {
		t.Fatalf("%d requests with a bad X-Signature", f.badSignatures)
	}
}

func TestDuplicateTpMapsToHash2(t *testing.T) {
	// 2026-10-25 was a fall-back day in Europe/Zurich: 02:30 happened twice.
	f := newFakeSems(t)
	src, _ := newTestSems(t, f, semsTestPassword)
	f.statsData = statsPayload(map[string]any{
		"item": "pSystem",
		"powerData": []any{
			map[string]any{"tp": "2026-10-25 02:30:00", "power": 0.10},
			map[string]any{"tp": "2026-10-25 02:30:00", "power": 0.20},
			map[string]any{"tp": "2026-10-25 03:30:00", "power": 0.30},
		},
	})

	dm, err := dayMinutesOf(t, src, "2026-10-25")
	if err != nil {
		t.Fatal(err)
	}
	if got := wattsAt(t, dm.PV, "02:30"); got != 100 {
		t.Fatalf(`PV["02:30"]=%d, want 100`, got)
	}
	if got := wattsAt(t, dm.PV, "02:30#2"); got != 200 {
		t.Fatalf(`PV["02:30#2"]=%d, want 200`, got)
	}
	if got := wattsAt(t, dm.PV, "03:30"); got != 300 {
		t.Fatalf(`PV["03:30"]=%d, want 300`, got)
	}
}

func TestEmptyDataListIsNoData(t *testing.T) {
	f := newFakeSems(t)
	src, _ := newTestSems(t, f, semsTestPassword)
	f.statsData = statsPayload()

	_, err := dayMinutesOf(t, src, "2026-11-13")
	if err == nil || !strings.Contains(err.Error(), "no data for 2026-11-13") {
		t.Fatalf("want a no-data error, got %v", err)
	}
}

// A null envelope data (no dataList at all — the shape the Task-1 probe
// confirmed SEMS+ uses for dates before the plant existed) is "no data";
// backfill must treat it as skipped, not failed.
func TestNullEnvelopeDataIsNoData(t *testing.T) {
	f := newFakeSems(t)
	src, _ := newTestSems(t, f, semsTestPassword)
	f.statsCodes = []string{"00000"}

	_, err := dayMinutesOf(t, src, "2026-11-13")
	if err == nil || !errors.Is(err, ErrNoData) {
		t.Fatalf("want ErrNoData, got %v", err)
	}
}

// recordingSink records upserts; implements solar's DayMinutesSink without
// importing archive (which would cycle with the in-package test binary).
type recordingSink struct {
	mu    sync.Mutex
	saved []*DayMinutes
	err   error
}

func (r *recordingSink) UpsertFromDayMinutes(dm *DayMinutes, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return r.err
	}
	r.saved = append(r.saved, dm)
	return nil
}

func newTestSemsSink(t *testing.T, f *fakeSems, password string, sink DayMinutesSink) (Source, *testClock) {
	t.Helper()
	clock := &testClock{t: time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)}
	return NewSems(SemsOptions{
		Username: semsTestUser,
		Password: password,
		LoginURL: f.loginURL(),
		HTTP:     f.srv.Client(),
		Now:      clock.now,
		Loc:      zurich(t),
		Sink:     sink,
	}), clock
}

func TestHistoryArchivesRawMinutes(t *testing.T) {
	f := newFakeSems(t)
	sink := &recordingSink{}
	src, clock := newTestSemsSink(t, f, semsTestPassword, sink)
	setMorning(clock)

	h, err := semsHistory(t, src)
	if err != nil {
		t.Fatal(err)
	}
	// history contract unchanged
	if len(h.PV) != 3 || h.PVWh != 300 {
		t.Fatalf("history changed: %+v", h)
	}
	// raw minutes archived from the same fetch
	if len(sink.saved) != 1 {
		t.Fatalf("sink got %d upserts, want 1", len(sink.saved))
	}
	dm := sink.saved[0]
	if dm.Date != "2026-11-26" || wattsAt(t, dm.PV, "06:00") != 1200 || wattsAt(t, dm.Load, "06:00") != 500 {
		t.Fatalf("archived minutes %+v", dm)
	}
}

func TestHistoryArchivesEvenWhenSinkFails(t *testing.T) {
	f := newFakeSems(t)
	sink := &recordingSink{err: errors.New("disk full")}
	src, clock := newTestSemsSink(t, f, semsTestPassword, sink)
	setMorning(clock)

	h, err := semsHistory(t, src)
	if err != nil {
		t.Fatalf("history must not fail over the archive: %v", err)
	}
	if len(h.PV) != 3 {
		t.Fatalf("history %+v", h)
	}
}

func TestMinutePointsCountBothFallBackDuplicates(t *testing.T) {
	dm := &DayMinutes{
		Date: "2026-10-25", // fall-back day in Europe/Zurich
		PV:   map[string]*int{"02:30": ptrS(100), "02:30#2": ptrS(200)},
		Load: map[string]*int{},
	}
	pv, load := dm.MinutePoints(zurich(t))
	if len(pv) != 2 || len(load) != 0 {
		t.Fatalf("points pv=%d load=%d, want 2/0", len(pv), len(load))
	}
	// energy: both wall-clock minutes count
	h := History{Date: dm.Date}
	day := time.Date(2026, 10, 25, 12, 0, 0, 0, zurich(t))
	h.PV, h.PVWh = BuildHistory(pv, day, zurich(t), day)
	if h.PVWh != 5 { // (100+200) W·min / 60 = 5 Wh
		t.Fatalf("PVWh=%d, want 5", h.PVWh)
	}
}

func ptrS(w int) *int { return &w }

func TestFakeDayMinutesDeterministic(t *testing.T) {
	// 12:00 Zurich.
	clock := &testClock{t: time.Date(2026, 12, 18, 11, 0, 0, 0, time.UTC)}
	src := NewFake(clock.now, zurich(t))

	a, err := dayMinutesOf(t, src, "2026-12-18")
	if err != nil {
		t.Fatal(err)
	}
	b, err := dayMinutesOf(t, src, "2026-12-18")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatal("two calls for the same date differ")
	}
	if _, ok := a.PV["11:59"]; !ok {
		t.Fatal("today's minutes stop short of the clock")
	}
	if _, ok := a.PV["12:00"]; ok {
		t.Fatal("today includes the current minute boundary")
	}

	past, err := dayMinutesOf(t, src, "2026-12-17")
	if err != nil {
		t.Fatal(err)
	}
	if len(past.PV) != 1440 || len(past.Load) != 1440 {
		t.Fatalf("past day has %d/%d minutes, want 1440", len(past.PV), len(past.Load))
	}
	if _, ok := past.PV["23:59"]; !ok {
		t.Fatal("past day is incomplete")
	}

	if _, err := dayMinutesOf(t, src, "2026-12-19"); err == nil {
		t.Fatal("expected an error for a future date")
	}
}
