#!/bin/bash
# Runs the macOS app against the local test stands (make rustfs-up, make
# ftp-up) with a debug backend and a config directory of its own,
# build/macos/dev: its first run creates a connection to each stand that
# answers (RustFS as admin, ProFTPD with explicit TLS). Throwaway test
# credentials of deploy/, kept in a file keyring there.
#
#   macos/scripts/dev-stands.sh [extra env for the app, e.g. OCTOBUCKET_SNAPSHOT=/tmp/a.png]
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
go=${GO:-go}
dev=$root/build/macos/dev
octod=$root/build/bin/octod
(cd "$root/backend" && $go build -trimpath -o "$octod" ./cmd/octod)
(cd "$root/macos" && swift build --product Octobucket >/dev/null)

export OCTOD_PATH=$octod OCTOD_DEBUG_API=1 OCTOD_CONFIG_DIR=$dev/config OCTOD_KEYRING=file:$dev/keyring.json

if [[ ! -f $dev/config/connections.json ]]; then
  mkdir -p "$dev/config"
  python3 - "$root" >"$dev/setup.ndjson" <<'EOF'
import json, sys, urllib.request
root = sys.argv[1]
def up(url):
    try:
        urllib.request.urlopen(url, timeout=2)
        return True
    except Exception:
        return False
reqs = [{"method": "hello", "params": {"client": "dev-stands", "protocolVersion": 1}}]
if up("http://127.0.0.1:19000/health"):
    reqs.append({"method": "connection.create", "params": {
        "name": "rustfs-local", "provider": "rustfs",
        "settings": {"endpoint": "http://127.0.0.1:19000", "accessKeyId": "admin", "pathStyle": True},
        "secrets": {"secretAccessKey": "admin-secret-0001"}}})
try:
    ca = open(f"{root}/deploy/ftp/certs/public.crt").read()
    reqs.append({"method": "connection.create", "params": {
        "name": "ftp-proftpd", "provider": "ftpserver",
        "settings": {"host": "127.0.0.1", "port": 19021, "tls": "explicit", "user": "octo", "caCert": ca},
        "secrets": {"password": "octo-ftp-secret-0001"}}})
except OSError:
    pass
for i, r in enumerate(reqs, 1):
    print(json.dumps({"jsonrpc": "2.0", "id": i, **r}))
EOF
  (cat "$dev/setup.ndjson"; sleep 3) | "$octod" 2>/dev/null | grep -o '"name":"[^"]*"' || true
fi

exec env "$@" "$root/macos/.build/debug/Octobucket"
