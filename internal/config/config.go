// Package config loads service configuration from a JSON file and environment variables.
package config

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"
)

type Config struct {
	ICloudUsername    string
	ICloudAppPassword string
	CalendarName      string
	Port              int
	MaxEvents         int
	KitchenMaxEvents  int
	CacheTTLSeconds   int
	SolarPollSeconds  int
	APIToken          string // "" = auth disabled
	Timezone          *time.Location
	SolarSource       string
	SemsUsername      string
	SemsPassword      string
	ArchiveDir        string // "" = archiving off
	ArchiveWindowDays int    // recurring backfill window; seed may go deeper
	SiteRepoDir       string // solar-site checkout for the publisher; "" = publisher off
}

// fileConfig uses pointers so that absent and null both mean "use default".
type fileConfig struct {
	ICloudUsername    *string `json:"icloud_username"`
	ICloudAppPassword *string `json:"icloud_app_password"`
	CalendarName      *string `json:"calendar_name"`
	Port              *int    `json:"port"`
	MaxEvents         *int    `json:"max_events"`
	CacheTTLSeconds   *int    `json:"cache_ttl_seconds"`
	APIToken          *string `json:"api_token"`
	Timezone          *string `json:"timezone"`
	KitchenMaxEvents  *int    `json:"kitchen_max_events"`
	SolarSource       *string `json:"solar_source"`
	SolarPollSeconds  *int    `json:"solar_poll_seconds"`
	SemsUsername      *string `json:"sems_username"`
	SemsPassword      *string `json:"sems_password"`
	ArchiveDir        *string `json:"archive_dir"`
	ArchiveWindowDays *int    `json:"archive_window_days"`
	SiteRepoDir       *string `json:"site_repo_dir"`
}

// Load reads config. args excludes the program name. Env vars override the file.
func Load(args []string, getenv func(string) string) (Config, error) {
	fs := flag.NewFlagSet("home-apis", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var path string
	fs.StringVar(&path, "config", "", "path to JSON config file")
	fs.StringVar(&path, "c", "", "path to JSON config file (shorthand)")
	if err := fs.Parse(args); err != nil {
		return Config{}, fmt.Errorf("parsing flags: %w", err)
	}

	var f fileConfig
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return Config{}, fmt.Errorf("reading config file %s: %w", path, err)
		}
		if err := json.Unmarshal(data, &f); err != nil {
			return Config{}, fmt.Errorf("parsing config file %s: %w", path, err)
		}
	}

	str := func(env string, file *string, def string) string {
		if v := getenv(env); v != "" {
			return v
		}
		if file != nil && *file != "" {
			return *file
		}
		return def
	}
	var firstErr error
	num := func(env string, file *int, def int) int {
		if v := getenv(env); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil && firstErr == nil {
				firstErr = fmt.Errorf("%s must be an integer, got %q", env, v)
			}
			return n
		}
		if file != nil {
			return *file
		}
		return def
	}

	c := Config{
		ICloudUsername:    str("ICLOUD_USERNAME", f.ICloudUsername, ""),
		ICloudAppPassword: str("ICLOUD_APP_PASSWORD", f.ICloudAppPassword, ""),
		CalendarName:      str("CALENDAR_NAME", f.CalendarName, "Family"),
		Port:              num("PORT", f.Port, 3000),
		MaxEvents:         num("MAX_EVENTS", f.MaxEvents, 3),
		KitchenMaxEvents:  num("KITCHEN_MAX_EVENTS", f.KitchenMaxEvents, 5),
		CacheTTLSeconds:   num("CACHE_TTL_SECONDS", f.CacheTTLSeconds, 300),
		SolarPollSeconds:  num("SOLAR_POLL_SECONDS", f.SolarPollSeconds, 60),
		APIToken:          str("API_TOKEN", f.APIToken, ""),
		SolarSource:       str("SOLAR_SOURCE", f.SolarSource, "fake"),
		SemsUsername:      str("SEMS_USERNAME", f.SemsUsername, ""),
		SemsPassword:      str("SEMS_PASSWORD", f.SemsPassword, ""),
		ArchiveDir:        str("ARCHIVE_DIR", f.ArchiveDir, ""),
		ArchiveWindowDays: num("ARCHIVE_WINDOW_DAYS", f.ArchiveWindowDays, 30),
		SiteRepoDir:       str("SITE_REPO_DIR", f.SiteRepoDir, ""),
	}
	if firstErr != nil {
		return Config{}, firstErr
	}
	if c.ICloudUsername == "" {
		return Config{}, fmt.Errorf("icloud_username is required (ICLOUD_USERNAME env var or config file)")
	}
	if c.ICloudAppPassword == "" {
		return Config{}, fmt.Errorf("icloud_app_password is required (ICLOUD_APP_PASSWORD env var or config file)")
	}
	for _, p := range []struct {
		name string
		v    int
	}{
		{"port", c.Port}, {"max_events", c.MaxEvents}, {"kitchen_max_events", c.KitchenMaxEvents},
		{"cache_ttl_seconds", c.CacheTTLSeconds}, {"solar_poll_seconds", c.SolarPollSeconds},
		{"archive_window_days", c.ArchiveWindowDays},
	} {
		if p.v <= 0 {
			return Config{}, fmt.Errorf("%s must be > 0, got %d", p.name, p.v)
		}
	}
	switch c.SolarSource {
	case "fake":
	case "sems":
		if c.SemsUsername == "" {
			return Config{}, fmt.Errorf("sems_username is required for solar_source sems (SEMS_USERNAME env var or config file)")
		}
		if c.SemsPassword == "" {
			return Config{}, fmt.Errorf("sems_password is required for solar_source sems (SEMS_PASSWORD env var or config file)")
		}
	default:
		return Config{}, fmt.Errorf("unknown solar_source %q (supported: fake, sems)", c.SolarSource)
	}
	tz := str("TIMEZONE", f.Timezone, "Europe/Zurich")
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return Config{}, fmt.Errorf("invalid timezone %q: %w", tz, err)
	}
	c.Timezone = loc
	return c, nil
}
