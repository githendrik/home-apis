package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/githendrik/home-apis/internal/archive"
	"github.com/githendrik/home-apis/internal/calendar"
	"github.com/githendrik/home-apis/internal/config"
	"github.com/githendrik/home-apis/internal/server"
	"github.com/githendrik/home-apis/internal/solar"
)

var version = "dev"

func main() {
	args, dump := stripFlag(os.Args[1:], "--dump-events")
	args, dumpSolarFlag := stripFlag(args, "--dump-solar")
	args, showVersion := stripFlag(args, "--version")
	args, backfillDepth, backfillAsked, bfErr := stripBackfillFlag(args)
	if bfErr != nil {
		fmt.Fprintln(os.Stderr, bfErr)
		os.Exit(2)
	}
	if showVersion {
		fmt.Println(version)
		return
	}
	cfg, err := config.Load(args, os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "config error:", err)
		os.Exit(1)
	}
	if backfillAsked {
		if err := runBackfill(cfg, backfillDepth); err != nil {
			fmt.Fprintln(os.Stderr, "backfill:", err)
			os.Exit(1)
		}
		return
	}
	if dumpSolarFlag {
		slog.SetLogLoggerLevel(slog.LevelDebug)
		if err := dumpSolar(cfg); err != nil {
			fmt.Fprintln(os.Stderr, "dump-solar:", err)
			os.Exit(1)
		}
		return
	}
	if dump {
		slog.SetLogLoggerLevel(slog.LevelDebug)
		if err := dumpEvents(cfg); err != nil {
			fmt.Fprintln(os.Stderr, "dump-events:", err)
			os.Exit(1)
		}
		return
	}
	if err := run(cfg); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(cfg config.Config) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	ttl := time.Duration(cfg.CacheTTLSeconds) * time.Second
	cal := calendar.NewService(
		calendar.NewICloudFetcher(cfg.ICloudUsername, cfg.ICloudAppPassword, cfg.CalendarName),
		ttl, cfg.Timezone, time.Now)
	poller := solar.NewPoller(newSolarSource(cfg),
		time.Duration(cfg.SolarPollSeconds)*time.Second, time.Now)
	go poller.Run(ctx)

	httpSrv := &http.Server{
		Addr:              ":" + strconv.Itoa(cfg.Port),
		Handler:           server.New(cfg, cal, poller, time.Now),
		ReadHeaderTimeout: 5 * time.Second,
	}

	auth := "off"
	if cfg.APIToken != "" {
		auth = "on"
	}
	log.Printf("home-apis %s listening on %s", version, httpSrv.Addr)
	log.Printf("calendar=%q cache_ttl=%s max_events=%d kitchen_max_events=%d auth=%s tz=%s",
		cfg.CalendarName, ttl, cfg.MaxEvents, cfg.KitchenMaxEvents, auth, cfg.Timezone)
	log.Printf("solar source=%s poll=%ds", cfg.SolarSource, cfg.SolarPollSeconds)

	errCh := make(chan error, 1)
	go func() { errCh <- httpSrv.ListenAndServe() }()
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	log.Println("shutting down")
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return httpSrv.Shutdown(shutCtx)
}

func stripFlag(args []string, name string) ([]string, bool) {
	var out []string
	found := false
	for _, a := range args {
		if a == name {
			found = true
			continue
		}
		out = append(out, a)
	}
	return out, found
}

// stripBackfillFlag removes --backfill-archive (window from config) or
// --backfill-archive=N (explicit depth, for the one-time seed) and returns
// the remaining args, the explicit depth (-1 when none), and presence.
// A malformed depth is an error, never a silent fallback.
func stripBackfillFlag(args []string) ([]string, int, bool, error) {
	var out []string
	present, depth := false, -1
	for _, a := range args {
		if a == "--backfill-archive" {
			present = true
			continue
		}
		if v, ok := strings.CutPrefix(a, "--backfill-archive="); ok {
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 {
				return nil, 0, false, fmt.Errorf("--backfill-archive=%q must be a positive day count", v)
			}
			present, depth = true, n
			continue
		}
		out = append(out, a)
	}
	return out, depth, present, nil
}

// runBackfill fetches every missing/incomplete day in the window — or at an
// explicit depth, for the one-time full-retention seed — and exits; the
// server never starts.
func runBackfill(cfg config.Config, depth int) error {
	if cfg.ArchiveDir == "" {
		return errors.New("archive_dir is not configured")
	}
	dms, ok := newSolarSource(cfg).(solar.DayMinutesSource)
	if !ok {
		return fmt.Errorf("solar source %q cannot fetch past days", cfg.SolarSource)
	}
	st := &archive.Store{Dir: cfg.ArchiveDir, Loc: cfg.Timezone}
	window := depth
	if window <= 0 {
		window = cfg.ArchiveWindowDays
	}
	today := time.Now().In(cfg.Timezone).Format("2006-01-02")

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	rep, err := archive.Backfill(ctx, st, dms, window, today)
	if err != nil {
		return fmt.Errorf("backfill stopped: %w (report: %s)", err, rep)
	}
	slog.Info("archive backfill done", "report", rep.String())
	for _, d := range rep.Skipped {
		slog.Info("no data in SEMS+, skipped", "date", d)
	}
	failed := make([]string, 0, len(rep.Failed))
	for d := range rep.Failed {
		failed = append(failed, d)
	}
	sort.Strings(failed)
	for _, d := range failed {
		slog.Warn("backfill failed", "date", d, "err", rep.Failed[d])
	}
	if len(failed) > 0 {
		return fmt.Errorf("%d day(s) failed", len(failed))
	}
	return nil
}

// dumpEvents fetches the calendar once and prints the /events JSON (debug aid).
func dumpEvents(cfg config.Config) error {
	if cfg.ICloudUsername == "" || cfg.ICloudAppPassword == "" {
		return fmt.Errorf("icloud_username and icloud_app_password must be configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	svc := calendar.NewService(
		calendar.NewICloudFetcher(cfg.ICloudUsername, cfg.ICloudAppPassword, cfg.CalendarName),
		time.Duration(cfg.CacheTTLSeconds)*time.Second, cfg.Timezone, time.Now)
	resp, err := svc.Get(ctx, 0, 3)
	if err != nil {
		return err
	}
	return calendar.Encode(os.Stdout, resp)
}

func newSolarSource(cfg config.Config) solar.Source {
	if cfg.SolarSource == "sems" {
		opts := solar.SemsOptions{
			Username: cfg.SemsUsername,
			Password: cfg.SemsPassword,
			Loc:      cfg.Timezone,
		}
		if cfg.ArchiveDir != "" {
			opts.Sink = &archive.Store{Dir: cfg.ArchiveDir, Loc: cfg.Timezone}
		}
		return solar.NewSems(opts)
	}
	return solar.NewFake(time.Now, cfg.Timezone)
}

// dumpSolar reads the configured solar source once and prints the snapshot
// (debug aid).
func dumpSolar(cfg config.Config) error {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	src := newSolarSource(cfg)
	snap, err := src.Read(ctx)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(snap); err != nil {
		return err
	}
	if hs, ok := src.(solar.HistorySource); ok {
		h, err := hs.History(ctx)
		if err != nil {
			return fmt.Errorf("history: %w", err)
		}
		fmt.Printf("history: %s bins=%d pv_wh=%d load_wh=%d\n", h.Date, len(h.PV), h.PVWh, h.LoadWh)
	}
	return nil
}
