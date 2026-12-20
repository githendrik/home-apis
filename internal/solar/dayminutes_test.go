package solar

import (
	"context"
	"reflect"
	"strings"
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
