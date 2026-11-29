#!/bin/sh
# Installs the watcher. Opens no ports and does not touch other services.
set -eu
cd "$(dirname "$0")/.."
[ "$(id -u)" = 0 ] || { echo "run with sudo"; exit 1; }
BIN=issue-radar
if [ ! -x "$BIN" ] || ! ./"$BIN" -h >/dev/null 2>&1; then
  [ "$(uname -m)" = x86_64 ] && [ -f dist/issue-radar-amd64 ] && BIN=dist/issue-radar-amd64 ||
    { echo "no binary for $(uname -m); run ./deploy/build.sh first"; exit 1; }
fi
install -m 755 "$BIN" /usr/local/bin/issue-radar
install -d -m 755 /etc/issue-radar
[ -f /etc/issue-radar/config.json ] || install -m 644 config.json /etc/issue-radar/config.json
if [ ! -f /etc/issue-radar/env ]; then
  (umask 077; printf 'GITHUB_TOKEN=\nNTFY_TOPIC=\n' > /etc/issue-radar/env)
fi
install -m 644 deploy/issue-radar.service /etc/systemd/system/
systemctl daemon-reload
echo "Installed. Now edit /etc/issue-radar/env, then: sudo systemctl enable --now issue-radar"
