#!/bin/bash
# solar-publish.sh — sync archived day-files into the solar-site repo and push.
# Read-only on the archive; this script is the only writer of the repo's
# archive/ directory. Vercel picks every push up as a new deployment.
#
# Env overrides exist for local dry runs; the systemd unit pins the
# production paths. Exit 0 on a no-op, non-zero on any failure (the timer's
# OnFailure= handles alerting).
set -euo pipefail

ARCHIVE_DIR="${ARCHIVE_DIR:-/opt/home-apis/archive}"
SITE_REPO_DIR="${SITE_REPO_DIR:-/opt/solar-site}"
DEPLOY_KEY="${DEPLOY_KEY:-/opt/home-apis/.ssh/deploy_key_solar}"
KNOWN_HOSTS="${KNOWN_HOSTS:-/opt/home-apis/.ssh/known_hosts}"
BRANCH="${BRANCH:-main}"

cd "$SITE_REPO_DIR"

# A previous run killed between copy and commit leaves staged/unstaged
# copies behind, which would make the rebase below refuse; drop them (the
# copies happen again after the pull).
git restore --source=HEAD --staged --worktree -- archive/ 2>/dev/null || true

export GIT_SSH_COMMAND="ssh -i $DEPLOY_KEY -o IdentitiesOnly=yes \
 -o StrictHostKeyChecking=yes -o UserKnownHostsFile=$KNOWN_HOSTS"
git pull --rebase origin "$BRANCH"

# Copy day-files whose content differs (content compare, not mtime: the
# archive rewrites today's file every poll tick even when nothing changed).
mkdir -p archive
changed=0
for src in "$ARCHIVE_DIR"/*.json; do
	[ -e "$src" ] || continue
	dst="archive/$(basename "$src")"
	if [ ! -f "$dst" ] || ! cmp -s "$src" "$dst"; then
		cp "$src" "$dst"
		changed=1
	fi
done

if [ "$changed" -eq 0 ]; then
	echo "archive: no changes"
	exit 0
fi

git add archive/
# Inline identity: a fresh root clone has none, and the commit must not
# depend on CT-local git config.
git -c user.name="solar-publish" -c user.email="solar-publish@$(hostname)" \
	commit -m "archive: sync $(date +%F)"
git push origin "$BRANCH"
