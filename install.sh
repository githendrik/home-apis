#!/bin/sh
# install.sh — install home-apis on a Debian/Ubuntu LXC container
# Usage: curl -fsSL https://github.com/githendrik/home-apis/releases/latest/download/install.sh | sh

set -e

INSTALL_DIR="/opt/home-apis"
SERVICE_NAME="home-apis"
REPO="githendrik/home-apis"
BINARY_NAME="home-apis"

echo "==> Installing ${SERVICE_NAME}..."

# ── Download latest release ────────────────────────────────────────────────
LATEST=$(curl -fsSL "https://api.github.com/repos/${REPO}/releases/latest" \
  | grep '"tag_name"' | sed 's/.*"tag_name": "\(.*\)".*/\1/')

if [ -z "$LATEST" ]; then
  echo "!! Could not determine latest release" >&2
  exit 1
fi

echo "==> Latest release: ${LATEST}"

INSTALLED_VERSION=""
if [ -f "$INSTALL_DIR/VERSION" ]; then
  INSTALLED_VERSION=$(cat "$INSTALL_DIR/VERSION")
  echo "==> Installed version: ${INSTALLED_VERSION}"
fi

URL="https://github.com/${REPO}/releases/download/${LATEST}/${BINARY_NAME}"

mkdir -p "$INSTALL_DIR"

echo "==> Downloading binary..."
curl -fsSL "$URL" -o "$INSTALL_DIR/$BINARY_NAME.new"
chmod +x "$INSTALL_DIR/$BINARY_NAME.new"
mv "$INSTALL_DIR/$BINARY_NAME.new" "$INSTALL_DIR/$BINARY_NAME"

echo "$LATEST" > "$INSTALL_DIR/VERSION"

echo "==> Installed to $INSTALL_DIR"

# ── Create config if not exists ────────────────────────────────────────────
if [ ! -f "$INSTALL_DIR/config.json" ]; then
  cat > "$INSTALL_DIR/config.json" <<'CONF'
{
  "icloud_username": "your@apple.id",
  "icloud_app_password": "xxxx-xxxx-xxxx-xxxx",
  "calendar_name": "Family",
  "port": 3000,
  "max_events": 3,
  "cache_ttl_seconds": 300,
  "api_token": null,
  "timezone": "Europe/Zurich",
  "kitchen_max_events": 5,
  "solar_source": "fake",
  "solar_poll_seconds": 60,
  "archive_dir": "",
  "archive_window_days": 30,
  "site_repo_dir": ""
}
CONF
  chmod 600 "$INSTALL_DIR/config.json"
  echo "==> Created config template at $INSTALL_DIR/config.json"
  echo "    Please edit it with your iCloud credentials before starting."
fi

# ── Install systemd service ────────────────────────────────────────────────
cat > /etc/systemd/system/${SERVICE_NAME}.service <<EOF
[Unit]
Description=home-apis (calendar + solar API)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=${INSTALL_DIR}/${BINARY_NAME} --config ${INSTALL_DIR}/config.json
WorkingDirectory=${INSTALL_DIR}
Restart=on-failure
RestartSec=10

# Hardening
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ReadOnlyPaths=/
ReadWritePaths=${INSTALL_DIR}

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload

if [ -n "$INSTALLED_VERSION" ]; then
  echo "==> Upgrading from ${INSTALLED_VERSION} to ${LATEST}..."
fi

# ── solar publisher + daily backfill ────────────────────────────────────────
echo "==> Installing solar-publish..."
if curl -fsSL "https://github.com/${REPO}/releases/download/${LATEST}/solar-publish.sh" \
  -o "$INSTALL_DIR/solar-publish.sh"; then
  chmod +x "$INSTALL_DIR/solar-publish.sh"
else
  echo "!! solar-publish.sh download failed; publisher NOT installed (binary upgrade already done)" >&2
fi

cat > /etc/systemd/system/solar-publish.service <<'EOF'
[Unit]
Description=solar-publish — sync PV archive day-files to the solar-site repo
After=network-online.target
Wants=network-online.target

[Service]
Type=oneshot
ExecStart=/opt/home-apis/solar-publish.sh
Environment=ARCHIVE_DIR=/opt/home-apis/archive
Environment=SITE_REPO_DIR=/opt/solar-site
Environment=DEPLOY_KEY=/opt/home-apis/.ssh/deploy_key_solar
Environment=KNOWN_HOSTS=/opt/home-apis/.ssh/known_hosts
# OnFailure= is added by a systemd drop-in once the notification channel is
# chosen (see the homelab vault, solar-site pipeline reference).

NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=read-only
PrivateTmp=true
# "-" keeps the unit startable before the solar-site checkout exists.
ReadWritePaths=-/opt/solar-site
EOF

cat > /etc/systemd/system/solar-publish.timer <<'EOF'
[Unit]
Description=publish the PV archive to solar.richert.li hourly, 06:30-21:30 local

[Timer]
# The CT runs on Europe/Zurich local time; OnCalendar evaluates locally.
# Hourly at :30 from 06:30 through 21:30 (16 fires/day). Winter daylight
# runs ~06:30-19:00; the evening slots publish near-zero data but keep the
# anchors of the old 4x/day schedule. OnCalendar syntax verified with
# systemd-analyze calendar on CT 110.
OnCalendar=*-*-* 06..21:30:00
Persistent=true
Unit=solar-publish.service

[Install]
WantedBy=timers.target
EOF

cat > /etc/systemd/system/solar-backfill.service <<'EOF'
[Unit]
Description=solar-backfill — re-fetch missing/incomplete archive day-files
After=network-online.target
Wants=network-online.target

[Service]
Type=oneshot
ExecStart=/opt/home-apis/home-apis --config /opt/home-apis/config.json --backfill-archive
# This is the self-healing trigger: yesterday's file stays incomplete until
# a post-midnight fetch completes it, and outage holes heal here. Runs
# before the first publisher push of the day so healed days go out with
# the morning publish.

NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=read-only
PrivateTmp=true
ReadWritePaths=/opt/home-apis

[Install]
WantedBy=multi-user.target
EOF

cat > /etc/systemd/system/solar-backfill.timer <<'EOF'
[Unit]
Description=heal archive gaps once a day, before the morning publish

[Timer]
OnCalendar=*-*-* 05:00
Persistent=true
Unit=solar-backfill.service

[Install]
WantedBy=timers.target
EOF

systemctl daemon-reload

# archive_dir on => heal gaps daily; the checkout existing => publish hourly 06:30-21:30.
ARCHIVE_ON=$(python3 -c 'import json; print("yes" if json.load(open("/opt/home-apis/config.json")).get("archive_dir") else "")' 2>/dev/null || true)
if [ -n "$ARCHIVE_ON" ]; then
  systemctl enable --now solar-backfill.timer
  echo "==> solar-backfill timer enabled (daily 05:00 local)"
else
  echo "==> archive_dir not configured; solar-backfill timer NOT enabled."
fi

if [ -d "/opt/solar-site/.git" ]; then
  command -v git >/dev/null 2>&1 || { echo "==> Installing git..."; apt-get update -qq; apt-get install -y -qq git; }
  systemctl enable --now solar-publish.timer
  echo "==> solar-publish timer enabled (hourly 06:30-21:30 local, 16x/day)"
else
  echo "==> solar-site repo not checked out; solar-publish timer NOT enabled."
  echo "    To enable: clone git@github.com:githendrik/solar-site.git to /opt/solar-site"
  echo "    (deploy key at /opt/home-apis/.ssh/deploy_key_solar, GitHub host keys pinned"
  echo "    at /opt/home-apis/.ssh/known_hosts), then run:"
  echo "    systemctl enable --now solar-publish.timer"
fi

systemctl enable "$SERVICE_NAME"
echo "==> Restarting service..."
systemctl restart "$SERVICE_NAME"

echo ""
echo "==> ${SERVICE_NAME} is running at http://$(hostname -I | awk '{print $1}'):3000"
echo "==> Config:  $INSTALL_DIR/config.json"
echo "==> Manage:  systemctl {start|stop|restart|status} ${SERVICE_NAME}"
echo "==> Logs:    journalctl -u ${SERVICE_NAME} -f"
