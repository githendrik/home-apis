# Architecture

## Overview

`home-apis` is a small Go service that serves JSON for e-ink panels: iCloud
calendar events (port of the Deno `icloud-calendar-api`) and solar data.

## Components

- `cmd/home-apis` – entry point; loads config (tzdata embedded for minimal containers).
- `internal/config` – config loading (JSON file + env overrides).
- `internal/server` – HTTP handler (`/health`, `/events`, `/solar`, `/kitchen`).
- `internal/archive` – per-minute JSON day-files (see *Archive & publishing*).

## Endpoints

### `/events` contract

Produced by `calendar.Build` + `calendar.Encode` (2-space indented JSON, no
trailing newline, `&` etc. not HTML-escaped). `today` is today + shift (shift
is applied by the caller, e.g. for the late-evening kitchen panel); labels stay
`"Today"` / `"Tomorrow"`. Per day: all-day events first, then by start, then
truncated to `max_events`. An all-day event appears on every day in
`[start, end)` (end exclusive); a timed event only on its start day. Timed
`start`/`end` are local wall time `YYYY-MM-DDTHH:MM:SS` (no zone); all-day are
`YYYY-MM-DD`. `fetched_at` is UTC with milliseconds. Empty days give `[]`.

```json
{
  "today": {
    "label": "Today",
    "date": "2026-06-05",
    "events": [
      {
        "summary": "Dentist",
        "start": "2026-06-05T14:00:00",
        "end": "2026-06-05T15:00:00",
        "allDay": false
      }
    ]
  },
  "tomorrow": {
    "label": "Tomorrow",
    "date": "2026-06-06",
    "events": [
      {
        "summary": "Hochzeitstag",
        "start": "2026-06-06",
        "end": "2026-06-07",
        "allDay": true
      }
    ]
  },
  "fetched_at": "2026-06-05T08:00:00.000Z"
}
```

### HTTP endpoints (`internal/server`)

All routes except `/health` require `Authorization: Bearer <api_token>` when
`api_token` is set (constant-time compare). The check runs before routing, so
unknown paths also give `401 {"error":"Unauthorized"}`. Unknown route with a
valid token: `404`, `text/plain`, body `Not Found`. Non-GET/HEAD on a known
route: `405`. JSON bodies are 2-space indented, no HTML escaping, no trailing
newline (`/health` and `/kitchen` are compact). Errors: `{"error":"<message>"}`.

**`GET /health`** (public) – `status` is always first; the status objects show
the last successful fetch/poll (UTC RFC3339, empty if none yet) and last error.
`history` is the solar history fetch (see Solar → Poller).

```json
{"status":"ok","calendar":{"last_success":"2026-11-10T21:00:00Z","last_error":""},"solar":{"last_success":"2026-11-10T21:04:12Z","last_error":""},"history":{"last_success":"2026-11-10T21:00:00Z","last_error":""}}
```

**`GET /events`** – the `/events` contract above, with `max_events`, shift 0.
Calendar failure with no cache: `502 {"error":"<message>"}`.

**`GET /solar`** – the latest `Snapshot`; `503 {"error":"no solar data yet"}`
until the first successful poll.

```json
{
  "pv_w": 1000,
  "load_w": 500,
  "grid_w": -500,
  "battery_soc": 50,
  "battery_w": 0,
  "updated_at": "2026-11-10T06:39:12Z",
  "source": "fake",
  "stale": false
}
```

**`GET /kitchen[?shift=0|1]`** – one call for the battery-powered kitchen panel.
Sent **compact** (no indentation): the panel keeps the last body in 4000 bytes
of RTC memory for offline re-renders, and a realistic busy day (5 + 5 events
with 60-character titles, a full day of history) is about 3.4 KB
(`TestKitchenRealisticBodyFitsPanel`). Keys in order:
- `calendar`: same structure as `/events`, using `kitchen_max_events`.
  `shift=1` moves "Today" to tomorrow for late evenings; anything but 0/1 → `400`.
- `solar`: the Snapshot, or `null` before the first poll.
- `history`: only for `shift=0` and only when the poller's last history is for
  today in the configured timezone. Otherwise the key is absent.
- `server_time`: now in the configured timezone, RFC3339 with offset.

A calendar error gives `502` so the panel keeps its last screen. Shown
indented here for reading:

```json
{
  "calendar": {
    "today": {
      "label": "Today",
      "date": "2026-11-10",
      "events": []
    },
    "tomorrow": {
      "label": "Tomorrow",
      "date": "2026-11-11",
      "events": []
    },
    "fetched_at": "2026-11-10T14:22:03.721Z"
  },
  "solar": {
    "pv_w": 1000,
    "load_w": 500,
    "grid_w": -500,
    "battery_soc": 50,
    "battery_w": 0,
    "updated_at": "2026-11-10T06:39:12Z",
    "source": "fake",
    "stale": false
  },
  "history": {
    "date": "2026-11-10", "start": "06:00", "step_min": 5, "unit_w": 100,
    "pv": [0, 0, 1, 3, null, 7], "load": [4, 4, 5, 16, null, 9],
    "pv_wh": 40460, "load_wh": 11800, "updated_at": "2026-11-10T19:30:00Z"
  },
  "server_time": "2026-11-10T22:05:00+01:00"
}
```

**History fields:**
- `pv` / `load`: one value per complete 5-minute bin from 06:00 local, up to 192 bins (22:00). Each value is the bin's mean power in units of `unit_w` (100 W), rounded half away from zero; `null` means the bin had no data. Both arrays have the same length.
- `pv_wh` / `load_wh`: energy since local midnight, from the per-minute data.
- `updated_at`: when the backend built the history (UTC).

## Config

JSON file via `--config`/`-c`; environment variables override file values.
Absent or `null` keys use the default.

| JSON key | Env var | Default |
|---|---|---|
| `icloud_username` | `ICLOUD_USERNAME` | required |
| `icloud_app_password` | `ICLOUD_APP_PASSWORD` | required |
| `calendar_name` | `CALENDAR_NAME` | `Family` |
| `port` | `PORT` | `3000` |
| `max_events` | `MAX_EVENTS` | `3` |
| `kitchen_max_events` | `KITCHEN_MAX_EVENTS` | `5` |
| `cache_ttl_seconds` | `CACHE_TTL_SECONDS` | `300` |
| `api_token` | `API_TOKEN` | empty (auth disabled) |
| `timezone` | `TIMEZONE` | `Europe/Zurich` |
| `solar_source` | `SOLAR_SOURCE` | `fake` (`fake` or `sems`) |
| `solar_poll_seconds` | `SOLAR_POLL_SECONDS` | `60` (use `300` with `sems`) |
| `sems_username` | `SEMS_USERNAME` | required for `sems` (read-only visitor account) |
| `sems_password` | `SEMS_PASSWORD` | required for `sems` |
| `archive_dir` | `ARCHIVE_DIR` | empty (archiving off) |
| `archive_window_days` | `ARCHIVE_WINDOW_DAYS` | `30` (recurring backfill window) |
| `site_repo_dir` | `SITE_REPO_DIR` | empty (publisher wiring note; paths live in the systemd unit) |

## Calendar expansion

`internal/calendar.Expand` turns parsed iCalendar objects (`emersion/go-ical`)
into concrete occurrences overlapping a window `[from, to)`, all in the
configured timezone. Supported: `DTSTART`/`DTEND`/`DURATION` with `TZID`, UTC
(`Z`) and floating times (read in the configured zone), all-day (`VALUE=DATE`,
exclusive end), and the full `RRULE` feature set of `rrule-go` plus `EXDATE`,
and `RDATE` only alongside an `RRULE` (RDATE-only events without an `RRULE` are
not expanded). Per-instance changes (`RECURRENCE-ID` overrides with the same `UID`)
replace the generated instance. `STATUS:CANCELLED` events are skipped; missing
`SUMMARY` becomes `Untitled`. Not supported: `RANGE=THISANDFUTURE` overrides,
custom `VTIMEZONE` definitions (only IANA `TZID`s). Day grouping is done by
`calendar.Build` (see `/events` contract). A malformed event (unknown `TZID`,
unparsable `DTSTART`/`RRULE`) is skipped with a `slog` warning (UID + reason);
it never fails the whole calendar.

## Calendar data flow and caching

`calendar.Service` sits between the HTTP handlers and a `Fetcher`:

1. `Get(shift, max)` serves from the cache whenever one exists. The cache is
   *stale* if older than `cache_ttl_seconds` or fetched for a previous day
   (the window moves at local midnight; the old window still covers today..+2,
   so `Build` keeps working).
2. **Cold cache** (never fetched successfully): `Get` fetches synchronously,
   single-flight (concurrent callers wait on one fetch); a failure is returned
   (handlers map it to `502`).
3. **Warm but stale cache:** `Get` returns the cached data immediately and
   starts exactly ONE background refresh (own 30 s timeout context, not the
   request's). `/kitchen` therefore never waits on iCloud once warmed.
   The refresh fetches `[today 00:00, today+3d)` in the configured timezone
   and runs it through `Expand`.
4. **Stale on error / backoff:** if a background refresh fails the stale data
   keeps being served, `Status().LastError` is set, and no new attempt is made
   for 60 s. `Status().LastSuccess` is the last successful refresh.
5. `shift`/`max_events` are applied per request by `Build`, so all callers
   (`/events`, kitchen panel) share one cache.

`NewICloudFetcher` speaks CalDAV (`emersion/go-webdav`) to `caldav.icloud.com`
with basic auth (app-specific password): principal -> calendar-home-set ->
calendar lookup by trimmed, case-insensitive display name -> `calendar-query`
for `VEVENT` in the window. Discovery is cached after the first success. iCloud
answers the home-set with an absolute URL on a shard host
(`pNN-caldav.icloud.com`); go-webdav drops the host, so the raw PROPFIND
response is inspected and a new client is created for that host.

The `calendar-query` REPORT itself is sent by our own code (`reportCalendar`),
not by go-webdav: go-webdav always requests *partial* calendar data
(`<c:calendar-data><c:comp …>`), and iCloud answers that with empty
`BEGIN:VCALENDAR/END:VCALENDAR` shells (or VEVENTs without properties). We ask
for plain `<c:calendar-data/>`, like the old Deno service, and parse the
multistatus response ourselves.

`home-apis --dump-events` (hidden debug flag) fetches once with debug logging
(query window, objects returned, occurrences per UID) and prints the `/events`
JSON. Run it in the container:
`/opt/home-apis/home-apis -c /opt/home-apis/config.json --dump-events`.

## Solar

`internal/solar` defines `Source` (`Name()`, `Read(ctx) (Snapshot, error)`),
a `Poller`, a deterministic fake source and the GoodWe SEMS+ cloud source.

**Snapshot / sign conventions** (JSON keys in this order): `pv_w`, `load_w`,
`grid_w` (positive = import, negative = export), `battery_soc` (0-100),
`battery_w` (positive = charging, negative = discharging), `updated_at` (UTC
RFC3339, seconds precision), `source`, `stale`. Balance:
`pv_w - load_w - battery_w + grid_w == 0`.

**Fake source** (`solar_source: "fake"`, `Name()` = `fake`) is a pure function
of the clock in the configured timezone:
- PV = peak * sin(pi * (t - sunrise) / (sunset - sunrise)) between sunrise and
  sunset, else 0. A seasonal factor (cosine over day-of-year, 1 at June 21)
  moves sunrise 05:30 -> 08:10, sunset 21:20 -> 16:45 and peak 6.5 kW -> 2.5 kW.
- Load = 350 W base + 900 W Gaussian bumps (sigma 45 min) at 07:00 and 18:30.
- SoC: 20 % at 06:00, linear to 95 % at 15:00, linear down to 20 % at 06:00.
- Battery absorbs surplus up to 3 kW while SoC < 100; covers deficit up to
  3 kW while SoC > 20; the grid takes the remainder (so evenings import/discharge
  and early mornings at the 20 % floor import, exercising the panel warnings).
- PV, load and battery are rounded to 10 W; grid is derived.

**SEMS+ source** (`solar_source: "sems"`, `Name()` = `sems`, `sems.go`) reads
the GoodWe cloud the way the SEMS+ web app (`eu-semsplus.goodwe.com`) does. The
API is undocumented; shapes were checked against the live EU account on
2026-11-26 and follow the `goodwe-sems-home-assistant` integration.
- **Login:** `POST https://eu-semsplus.goodwe.com/web/sems/sems-user/api/v1/auth/cross-login`
  with `{account, pwd, agreement:1, isChinese:false, isLocal:false}`, where
  `pwd` = base64 of the lower-case hex MD5 of the password, plus the web
  client's `Token`/`Origin`/`Referer` headers. Code `00000` returns `data`
  (`uid`, `token`, `api`, ...). `api` is the regional gateway
  (`https://eu-gateway.semsportal.com/web/sems`); all further calls go there.
  An account registered in the EU region is rejected (`100005`) by the
  global `semsplus.goodwe.com` login.
- **Every request** carries `token: <login data JSON, verbatim>` and
  `X-Signature: base64(hex(sha256("<ms>@<uid>@<token>")) + "@" + <ms>)`
  (`<ms>` = Unix milliseconds; the login itself is signed with empty uid/token).
- **Station:** `POST {api}/sems-plant/api/portal/stations/page`
  `{"current":1,"size":100}` once; the first `dataList[].id` is used.
- **Each poll:** `GET {api}/sems-plant/api/stations/flow?stationId=<id>`.
  Values are kW: `pSystem` (PV; falls back to `pAc`), `pConsum` (load),
  `pGrid` (positive = **export**), `pBat` (positive = **discharge**, not yet
  confirmed on this battery), `soc` (%), `refreshTime` (local wall time,
  updates on 5-minute marks). Converted to watts (rounded), grid and battery
  sign-flipped to our convention; `updated_at` = `refreshTime` in the
  configured timezone (now if missing). Numbers may also arrive as strings. A
  flow with none of PV/load/grid is an error.
- **Errors:** HTTP 401 or codes `C0602`/`C0607`/`100002` = token expired: log in
  again and retry once. A rejected login waits 15 min before the next login
  attempt (avoids locking the account); HTTP 429 or code `GY0429` waits 5 min.
  While waiting `Read` fails fast and the poller keeps the last snapshot.
  Error texts contain only GoodWe codes/descriptions, never credentials or
  tokens.
- **History:** `POST {api}/sems-plant/api/v1/hems/power/statisticsAndPreV2`
  `{stationId, items:["pSystem","pConsum"], timeScale:1, timeZone:1,
  startTime:"YYYY-MM-DD 00:00:00", endTime:"YYYY-MM-DD 23:59:59", needDispatchLimit:true}`
  (local date) returns `dataList[{item, unit:"kW", powerData[{tp, power}]}]`.
  There's one point per minute from 00:00 up to now (`tp` local
  `YYYY-MM-DD HH:MM:SS`) plus a trailing `power: null` sentinel; nulls are
  skipped. `pSystem` → PV, `pConsum` → load, then `BuildHistory` (5-min bins
  from 06:00 + Wh since midnight). Shares the session, re-login and wait rules
  with the flow call (`withSession`). A rate limit or rejected login from
  either call pauses both.

`home-apis --dump-solar` (hidden debug flag) reads the configured solar source
once with debug logging and prints the snapshot JSON, plus a line
`history: <date> bins=<n> pv_wh=<n> load_wh=<n>` if the source has history:
`/opt/home-apis/home-apis -c /opt/home-apis/config.json --dump-solar`.

**Poller:** `Run` polls immediately, then every `solar_poll_seconds`. Failures
keep the last good snapshot and set `Status()` last error. `Latest()` returns
`ok=false` until the first success and sets `stale` at read time when
`now - lastSuccess > 3 * every`; `updated_at` stays the source's timestamp.

**History in the poller:**
- After each snapshot read, if the source implements `HistorySource` (`fake`, `sems`) and at least `HistoryEvery` (5 min) has passed since the last attempt, the poller fetches the history. The interval doesn't depend on `solar_poll_seconds`.
- On success, the stored history is replaced. On failure, the old history is kept and `HistoryStatus()` shows the error. The snapshot isn't affected.
- `LatestHistory()` returns whatever date was fetched last; `/kitchen` only sends it when that date is today. A history left over from yesterday therefore disappears at midnight without extra code.
- **Fake history** uses the same PV and load formulas as the fake snapshot, one point per minute from midnight.

## Deployment

Single static Go binary (`CGO_ENABLED=0`, linux/amd64, tzdata embedded), run by
systemd in a Debian LXC under `/opt/home-apis` (binary, `config.json`, `VERSION`).
The unit is `deploy/home-apis.service` (hardened: `NoNewPrivileges`,
`ProtectSystem=strict`, `ProtectHome`, `PrivateTmp`, `ReadWritePaths=/opt/home-apis`).
`main` wires `calendar.Service` (iCloud fetcher), a `solar.Poller` goroutine and
`server.New` into an `http.Server` (`ReadHeaderTimeout` 5s) and shuts down
gracefully on SIGTERM/SIGINT. Startup logs the version, calendar, TTL, max
events, auth on/off and solar source. `--version` prints the build version.

Releases: pushing a tag `v*` runs `.github/workflows/release.yml` (vet, test,
static build with `-X main.version=<tag>`) and publishes `home-apis`,
`home-apis.sha256`, `install.sh` and `solar-publish.sh` as GitHub release assets.

## Archive & publishing (solar.richert.li)

When `archive_dir` is set, the SEMS source archives every history fetch as a
per-minute JSON day-file and a systemd timer syncs them to the private
`solar-site` repo, from which Vercel builds and serves solar.richert.li.

**Day-file format** (`$archive_dir/YYYY-MM-DD.json`, mode 0600, written
atomically via temp file + rename):

```json
{
  "date": "2026-12-20",
  "complete": false,
  "pv_w":   {"06:12": 310, "06:13": 342},
  "load_w": {"06:12": 280},
  "pv_wh": 8200, "load_wh": 6100,
  "fetched_at": "2026-12-20T11:35:02Z"
}
```

- Minute keys are local wall clock (`HH:MM`) in the configured timezone.
- **DST fall-back:** the repeated 02:00–03:00 hour gets a `#2` suffix
  (`"02:30#2"`), so nothing is silently lost; spring-forward's missing hour
  is just absent. An absent key is a minute without data — never a
  fabricated zero; a measured 0 W is stored as 0.
- `complete` is true only for days strictly before the local fetch date —
  today can still grow. A past day fetched later is complete by definition.
- Each fetch **replaces** the whole file (the latest SEMS+ curve is the
  freshest view). `pv_wh`/`load_wh` are summed from the minutes (W·min/60).

**History + archive in one fetch:** `sems.History` fetches the day curve
once (`statisticsAndPreV2`, `timeScale: 1`), hands the raw minutes to the
optional archive sink, then bins them for `/kitchen`. The poller and the
`/kitchen` contract are unchanged. `sems.DayMinutes(ctx, date)` reads the
same endpoint for an arbitrary date — that is what makes backfill possible
(the endpoint accepts dates at least as far back as SEMS+ retention goes).

**Backfill** (`internal/archive.Backfill`, CLI `--backfill-archive[=N]`):
walks the last `archive_window_days` (or `=N` days for the one-time seed —
**N includes today**, so `=N` fetches N−1 past days) ending today, skipping
today itself, newest first; fetches every missing or incomplete day; one
failing day never stops the walk; days the cloud has no data for are
reported as skipped, real errors as failed. When the source reports an
active cooldown (rate limit, rejected login), the walk waits it out once
and retries that day; a failure that survives the cooldown stops the walk
cleanly (session-level trouble is not something to crawl through one
cooldown per day). Days without data are HTTP 200 with an empty
`dataList` (SEMS+ shape confirmed by the Task-1 probe on 2026-12-20) —
classified as skipped, never failed. The CLI runs once and exits (it never
starts the server): exit 0 clean, 1 with failures. Wait rules are the
source's own (rejected login 15 min, `GY0429` 5 min).

**Self-healing trigger:** `solar-backfill.timer` runs `--backfill-archive`
daily at 05:00 local (`Persistent=true`) — that is what completes
yesterday's file after midnight and heals outage holes, ahead of the
morning publish. The installer enables it when `archive_dir` is set.

**Publisher** (`deploy/solar-publish.sh`, units `solar-publish.{service,timer}`):
a oneshot service hourly at :30 from 06:30 through 21:30 CT-local time
(`OnCalendar=*-*-* 06..21:30:00`, 16 fires/day — the CT must run on
Europe/Zurich; there is no `Timezone=` key in `[Timer]`; the evening
slots publish near-zero winter data but keep the anchors of the old
4×/day schedule; summer can extend the window later),
`Persistent=true`) that, in the `/opt/solar-site` checkout: drops any
uncommitted leftovers from a killed run, `git pull --rebase`, copies
day-files whose **content** changed into `archive/`, commits (inline git
identity — a fresh root clone has none) and pushes them with the
repo-scoped deploy key (`/opt/home-apis/.ssh/deploy_key_solar`) against
pinned GitHub host keys (`StrictHostKeyChecking=yes`,
`UserKnownHostsFile=/opt/home-apis/.ssh/known_hosts`). Read-only on the
archive; no SEMS credentials involved. The timer is only enabled when the
checkout exists.

**Public side:** the private `githendrik/solar-site` repo keeps `archive/`
as a permanent off-site backup (production *and* consumption — never
served). Vercel runs `node build.mjs` with output directory `dist`: the
build copies `site/index.html` and assembles `dist/data.json` (30-day
window, daily `pv_wh`, `missing`/`partial` flags, today's 5-min bins).
Only `dist/` is ever served.

## Operations

- **Install / upgrade:** on the LXC as root,
  `curl -fsSL https://github.com/githendrik/home-apis/releases/latest/download/install.sh | sh`.
  It downloads the latest binary, writes `/opt/home-apis/VERSION`, creates
  `config.json` only if missing (never overwrites), installs the unit and
  enables + restarts the service. Edit `config.json` after the first install.
- **Logs:** `journalctl -u home-apis -f`.
- **Status:** `systemctl status home-apis`; `curl localhost:3000/health`.
- **Version:** `/opt/home-apis/home-apis --version` or `cat /opt/home-apis/VERSION`.
- **Rollback:** download the older binary
  (`https://github.com/githendrik/home-apis/releases/download/<tag>/home-apis`)
  to `/opt/home-apis/home-apis`, write the tag to `VERSION`, and
  `systemctl restart home-apis`.
- **Config validation:** `port`, `max_events`, `kitchen_max_events`,
  `cache_ttl_seconds`, `solar_poll_seconds` and `archive_window_days` must
  be > 0, else startup fails.
- **Backfill / one-time seed:** with `archive_dir` configured,
  `--backfill-archive` re-fetches missing/incomplete days of the configured
  window; `--backfill-archive=N` fetches a deeper window (the first seed
  uses the full SEMS+ retention depth). The service keeps running normally
  alongside; the flag runs a one-shot process instead of the server.
- **Publisher:** `systemctl status solar-publish.timer` /
  `journalctl -u solar-publish`; a manual run is
  `systemctl start solar-publish.service`. A no-op run exits 0 without
  committing.
