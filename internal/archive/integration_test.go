// Integration seam: the real sems client against the real Store — the
// "file appears on disk after a fetch" path that the in-package fakes
// can't cover (they live in package solar, which would cycle with archive).
package archive_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/githendrik/home-apis/internal/archive"
	"github.com/githendrik/home-apis/internal/solar"
)

func writeEnv(w http.ResponseWriter, code string, data any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"code": code, "description": "desc " + code, "data": data})
}

func newSemsHarness(t *testing.T) solar.DayMinutesSource {
	t.Helper()
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("POST /web/sems/sems-user/api/v1/auth/cross-login", func(w http.ResponseWriter, r *http.Request) {
		writeEnv(w, "00000", map[string]any{"uid": "u1", "token": "t1", "api": srv.URL + "/gw"})
	})
	mux.HandleFunc("POST /gw/sems-plant/api/portal/stations/page", func(w http.ResponseWriter, r *http.Request) {
		writeEnv(w, "00000", map[string]any{"dataList": []any{map[string]any{"id": "st1"}}})
	})
	mux.HandleFunc("POST /gw/sems-plant/api/v1/hems/power/statisticsAndPreV2", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			StartTime string `json:"startTime"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		day := body.StartTime[:10]
		writeEnv(w, "00000", map[string]any{"dataList": []any{
			map[string]any{"item": "pSystem", "powerData": []any{
				map[string]any{"tp": day + " 12:00:00", "power": 1.5},
			}},
			map[string]any{"item": "pConsum", "powerData": []any{
				map[string]any{"tp": day + " 12:00:00", "power": 0.5},
			}},
		}})
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	loc, err := time.LoadLocation("Europe/Zurich")
	if err != nil {
		t.Fatal(err)
	}
	src := solar.NewSems(solar.SemsOptions{
		Username: "u", Password: "p",
		LoginURL: srv.URL + "/web/sems/sems-user/api/v1/auth/cross-login",
		HTTP:     srv.Client(),
		Now:      func() time.Time { return time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC) },
		Loc:      loc,
	})
	dms, ok := src.(solar.DayMinutesSource)
	if !ok {
		t.Fatal("sems source does not implement DayMinutesSource")
	}
	return dms
}

func TestBackfillEndToEndWritesDayFiles(t *testing.T) {
	src := newSemsHarness(t)
	dir := t.TempDir()
	st := &archive.Store{Dir: dir, Loc: mustLoc(t, "Europe/Zurich")}

	rep, err := archive.Backfill(context.Background(), st, src, 4, "2026-12-10")
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Fetched) != 3 {
		t.Fatalf("report %+v", rep)
	}
	for _, date := range []string{"2026-12-09", "2026-12-08", "2026-12-07"} {
		raw, err := os.ReadFile(filepath.Join(dir, date+".json"))
		if err != nil {
			t.Fatalf("%s: %v", date, err)
		}
		if fi, err := os.Stat(filepath.Join(dir, date+".json")); err != nil || fi.Mode() != 0o600 {
			t.Fatalf("%s: mode %v", date, fi.Mode())
		}
		var df map[string]any
		if err := json.Unmarshal(raw, &df); err != nil {
			t.Fatal(err)
		}
		if df["pv_wh"] != float64(25) || df["load_wh"] != float64(8) {
			t.Fatalf("%s: %s", date, raw)
		}
	}
}

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}
