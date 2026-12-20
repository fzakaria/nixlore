#!/bin/sh
# Configure and start nixlore on a machine from the bundle at /opt/nixlore:
#
#   setup.sh <public url>
#
# Anubis listens on port 8000, in front of the site and of public-inbox,
# which listen on loopback ports. Safe to run again after a new
# bundle is uploaded: the inbox and everything else in /var/lib/nixlore
# is kept, and the server restarts on the new bundle.
set -eu

if [ "$#" -ne 1 ]; then
  echo "usage: setup.sh <public url>" >&2
  exit 2
fi
PUBLIC_URL=$1
BUNDLE=/opt/nixlore
STATE=/var/lib/nixlore

# Internal HTTP listen address behind the HTTPS reverse proxy.
# On exe.dev: `ssh exe.dev share port <vm> 8000`.
LISTEN=0.0.0.0:8000

# public-inbox is reached only through the site.
LORE_LISTEN=127.0.0.1:8001

# The site is reached only through Anubis.
SITE_LISTEN=127.0.0.1:8002

# The service runs as its own user, which owns the state directory.
if ! id nixlore > /dev/null 2>&1; then
  useradd --system --home-dir "$STATE" --shell /usr/sbin/nologin nixlore
fi
install -d -o nixlore -g nixlore "$STATE"
mkdir -p /etc/nixlore

cat > /etc/nixlore/env << ENV_END
PUBLIC_URL=$PUBLIC_URL
LISTEN=$LISTEN
LORE_LISTEN=$LORE_LISTEN
SITE_LISTEN=$SITE_LISTEN
ENV_END

# Create the inbox, or point an existing one at the new bundle's files.
runuser -u nixlore -- "$BUNDLE/bin/nixlore-inbox" setup "$STATE" "$PUBLIC_URL"

for unit in nixlore-httpd.service nixlore-web.service nixlore-guard.service nixlore-sync.service nixlore-sync.timer nixlore-backfill.service nixlore-mirror.service nixlore-mirror.timer nixlore-watch.service nixlore-watch.timer nixlore-probe.service nixlore-probe.timer nixlore-revive.service; do
  install -m 644 "$BUNDLE/deploy/$unit" "/etc/systemd/system/$unit"
done
systemctl daemon-reload
systemctl enable nixlore-httpd.service nixlore-web.service nixlore-guard.service
systemctl restart nixlore-httpd.service nixlore-web.service nixlore-guard.service

# The probe restarts public-inbox when public-inbox stops answering.
systemctl enable --now nixlore-probe.timer

# The sync and the mirroring need a GitHub token, which is not part of
# the bundle. Without the token file both timers stay off, the archive
# stays as it is, and clones are served from this machine.
if [ -f /etc/nixlore/github.env ]; then
  systemctl enable --now nixlore-sync.timer nixlore-mirror.timer
  echo "nixlore: sync and mirror timers are on"
else
  systemctl disable --now nixlore-sync.timer nixlore-mirror.timer > /dev/null 2>&1 || true
  echo "nixlore: no /etc/nixlore/github.env, so the sync and mirror timers are off"
fi

# The watcher mails the owner when the archive stops keeping up. The
# address is not part of the bundle: /etc/nixlore/alert.env is managed by
# hand and holds NIXLORE_ALERT_TO=... Without the file nobody is mailed.
if [ -f /etc/nixlore/alert.env ]; then
  systemctl enable --now nixlore-watch.timer
  echo "nixlore: watch timer is on"
else
  systemctl disable --now nixlore-watch.timer > /dev/null 2>&1 || true
  echo "nixlore: no /etc/nixlore/alert.env, so nobody is mailed about a failure"
fi

echo "nixlore serving $PUBLIC_URL on port ${LISTEN##*:}"
