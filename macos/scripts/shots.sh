#!/bin/bash
# Pictures of the macOS app for the comparison with the design canvas.
# Needs the local S3 stand (make rustfs-up). Seeds buckets shot-plain,
# shot-versioned and shot-locked with its throwaway test account (admin,
# deploy/rustfs) through octod, in a config directory of its own
# (build/macos/shots/config, wiped on every run; never the user's config), then
# runs the app once per scene and theme with OCTOBUCKET_SNAPSHOT.
#
#   macos/scripts/shots.sh <output dir> [scene ...]
#
# No scene names: all. Files: <dir>/<scene>-light.png and -dark.png (+ .txt).
# The window draws itself (cacheDisplay): no screen recording permission, but
# the sidebar and the inspector (glass panes) come out empty.
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
out=${1:?usage: shots.sh <output dir> [scene ...]}
shift || true
go=${GO:-$(command -v go >/dev/null 2>&1 && echo go || echo "mise exec -- go")}
work=$root/build/macos/shots
octod=$root/build/bin/octod
endpoint=http://127.0.0.1:19000

if ! curl -fs -o /dev/null "$endpoint/health"; then
  echo "S3 stand is down: make rustfs-up" >&2
  exit 1
fi
(cd "$root/backend" && $go build -trimpath -o "$octod" ./cmd/octod)
(cd "$root/macos" && swift build --product Octobucket >/dev/null)

mkdir -p "$out"
rm -rf "$work"
mkdir -p "$work/config" "$work/empty" "$work/files/docs" "$work/files/photos" "$work/job-dest"
export OCTOD_PATH=$octod OCTOD_DEBUG_API=1 OCTOD_CONFIG_DIR=$work/config \
  OCTOD_KEYRING=file:$work/keyring.json

echo "== seed"
head -c 5242880 /dev/urandom >"$work/files/archive.zip"
for f in docs/spec.pdf docs/notes.md docs/budget.csv photos/cat.jpg photos/dog.jpg readme.txt; do
  head -c $((RANDOM * 8 + 4096)) /dev/urandom >"$work/files/$f"
done
mkdir -p "$work/files/tmp"
echo scratch >"$work/files/tmp/cache.bin"

export RCLONE_CONFIG_M_TYPE=s3 RCLONE_CONFIG_M_PROVIDER=Other RCLONE_CONFIG_M_ENDPOINT=$endpoint \
  RCLONE_CONFIG_M_ACCESS_KEY_ID=admin RCLONE_CONFIG_M_SECRET_ACCESS_KEY=admin-secret-0001 \
  RCLONE_CONFIG_M_FORCE_PATH_STYLE=true

python3 -I - "$octod" "$work" <<'EOF'
import base64, json, os, subprocess, sys, time

octod, work = sys.argv[1:3]
p = subprocess.Popen([octod], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                     stderr=subprocess.DEVNULL, text=True)
n = 0
def call(method, params=None, ok=False):
    global n
    n += 1
    p.stdin.write(json.dumps({"jsonrpc": "2.0", "id": n, "method": method, "params": params or {}}) + "\n")
    p.stdin.flush()
    while True:
        line = p.stdout.readline()
        if not line:
            raise SystemExit("octod exited")
        m = json.loads(line)
        if m.get("id") == n:
            if "error" in m and not ok:
                raise SystemExit(f"{method}: {m['error']}")
            return m.get("result")

def rclone(*args):
    subprocess.run(["rclone", "--quiet", *args], check=True)

call("hello", {"client": "shots", "protocolVersion": 1})
c = call("connection.create", {
    "name": "rustfs-local", "provider": "rustfs",
    "settings": {"endpoint": "http://127.0.0.1:19000", "accessKeyId": "admin", "pathStyle": True},
    "secrets": {"secretAccessKey": "admin-secret-0001"}})["id"]
call("connection.create", {
    "name": "rustfs-offline", "provider": "rustfs",
    "settings": {"endpoint": "http://127.0.0.1:1", "accessKeyId": "admin", "pathStyle": True},
    "secrets": {"secretAccessKey": "admin-secret-0001"}}, ok=True)

for b in ("shot-plain", "shot-versioned", "shot-locked"):
    call("bucket.delete", {"connectionId": c, "name": b, "force": True}, ok=True)
call("bucket.create", {"connectionId": c, "name": "shot-plain", "objectLock": False})
call("bucket.create", {"connectionId": c, "name": "shot-versioned", "objectLock": False})
call("bucket.create", {"connectionId": c, "name": "shot-locked", "objectLock": True})
call("bucket.setVersioning", {"connectionId": c, "bucket": "shot-versioned", "status": "Enabled"})

rclone("copy", f"{work}/files", "M:shot-plain")
rclone("copy", f"{work}/files/docs", "M:shot-locked/docs")
rclone("copy", f"{work}/files/readme.txt", "M:shot-locked")

# several versions of a file, a deleted one (a delete marker)
for i in range(1, 4):
    open(f"{work}/report.txt", "w").write(f"report, version {i}\n" * i)
    rclone("copyto", f"{work}/report.txt", "M:shot-versioned/report.txt")
for i in range(1, 3):
    open(f"{work}/data.csv", "w").write("a,b\n" + "1,2\n" * i)
    rclone("copyto", f"{work}/data.csv", "M:shot-versioned/docs/data.csv")
open(f"{work}/old.txt", "w").write("old\n")
rclone("copyto", f"{work}/old.txt", "M:shot-versioned/old.txt")
rclone("copyto", f"{work}/old.txt", "M:shot-versioned/docs/gone.txt")
rclone("deletefile", "M:shot-versioned/old.txt")
rclone("deletefile", "M:shot-versioned/docs/gone.txt")

rules = [
    {"id": "expire-tmp", "enabled": True, "prefix": "tmp/", "expirationDays": 30},
    {"id": "old-versions", "enabled": True, "prefix": "", "noncurrentDays": 60, "noncurrentNewerVersions": 3},
]
for b in ("shot-plain", "shot-versioned"):
    rev = call("bucket.getLifecycle", {"connectionId": c, "bucket": b}).get("revision")
    call("bucket.putLifecycle", {"connectionId": c, "bucket": b, "revision": rev,
                                 "rules": rules if b == "shot-versioned" else rules[:1]})
call("bucket.setObjectLockDefault", {"connectionId": c, "bucket": "shot-locked",
                                     "mode": "GOVERNANCE", "days": 1}, ok=True)

for name in ("Backup", "Archive"):
    call("key.import", {"name": name, "key": base64.b64encode(os.urandom(32)).decode()}, ok=True)

def local(path):
    return {"type": "local", "path": path}
def bucket(b, prefix=""):
    return {"type": "connection", "connectionId": c, "bucket": b, "prefix": prefix}
opts = {"transfers": 4, "bwLimitMBps": 0, "retries": 3, "checksum": False, "maxDelete": 0}
j1 = call("job.create", {"name": "Backup docs", "mode": "copy", "source": bucket("shot-plain", "docs/"),
                         "dest": local(f"{work}/job-dest"), "options": opts}, ok=True)
call("job.create", {"name": "Mirror photos", "mode": "sync", "source": local(f"{work}/files/photos"),
                    "dest": bucket("shot-plain", "mirror/"), "options": opts}, ok=True)
call("job.create", {"name": "Move scratch", "mode": "move", "source": local(f"{work}/files/tmp"),
                    "dest": bucket("shot-versioned", "tmp/"), "options": opts}, ok=True)
if j1:
    call("job.run", {"id": j1["id"]}, ok=True)
    time.sleep(3)
p.stdin.close()
p.wait(timeout=10)
EOF

shot() { # shot <scene> <env...>; one process per scene and theme
  local scene=$1 theme
  shift
  if ((${#wanted[@]})) && [[ " ${wanted[*]} " != *" $scene "* ]]; then
    return 0
  fi
  for theme in light dark; do
    local png=$out/$scene-$theme.png pid i
    rm -f "$png"
    env "$@" OCTOBUCKET_SNAPSHOT_THEME=$theme OCTOBUCKET_SNAPSHOT="$png" \
      OCTOBUCKET_SNAPSHOT_DELAY=${DELAY:-5} "$root/macos/.build/debug/Octobucket" &
    pid=$!
    # The app quits by itself after the picture; a sheet sometimes holds it back.
    for ((i = 0; i < 120; i++)); do
      kill -0 $pid 2>/dev/null || break
      if [[ -s $png ]]; then
        sleep 3
        break
      fi
      sleep 0.5
    done
    kill $pid 2>/dev/null || true
    wait $pid 2>/dev/null || true
    [[ -s $png ]] || echo "scene $scene ($theme): no picture" >&2
  done
}
wanted=("$@")
plain=OCTOBUCKET_SNAPSHOT_OPEN=rustfs-local/shot-plain
vers=OCTOBUCKET_SNAPSHOT_OPEN=rustfs-local/shot-versioned
lock=OCTOBUCKET_SNAPSHOT_OPEN=rustfs-local/shot-locked
sheet() { echo "OCTOBUCKET_SNAPSHOT_SHEET=$1"; }
tab() { echo "OCTOBUCKET_SNAPSHOT_TAB=$1"; }
sel() { echo "OCTOBUCKET_SNAPSHOT_SELECT=$1"; }
click() { echo "OCTOBUCKET_SNAPSHOT_CLICK=$1"; }

echo "== scenes"
shot main "$plain"
shot mainFolder "$plain/docs/"
shot inspector "$plain" "$(sel readme.txt)"
shot inspectorFolder "$plain" "$(sel docs)"
shot inspectorMulti "$plain" "$(sel 3)"
shot inspectorPane "$plain" "$(sel readme.txt)" "$(sheet inspectorPane)"
shot inspectorPaneFolder "$plain" "$(sel docs)" "$(sheet inspectorPane)"
shot sidebarPane "$plain" "$(sheet sidebarPane)"
shot versions "$vers" "$(sheet versions)"
shot deleted "$vers" "$(sheet deleted)"
shot connectionNew "$(sheet new)"
shot connectionEdit "$(sheet rustfs-local)"
shot connectionOffline OCTOBUCKET_SNAPSHOT_OPEN=rustfs-offline
shot locked "$plain" "$(sheet locked)"
shot lockedSheet "$plain" "$(sheet lockedSheet)"
shot keys "$(sheet keys)"
shot keyImport "$(sheet keyImport)"
shot keyDefault "$(sheet keyDefault)"
shot keyDelete "$(sheet keyDelete)"
shot keyRename "$(sheet keyRename)"
shot settingsGeneral "$(sheet general)"
shot jobs "$(sheet jobs)"
# A config of its own without jobs (nor connections).
shot jobsEmpty OCTOD_CONFIG_DIR="$work/empty" OCTOD_KEYRING="file:$work/empty/keyring.json" "$(sheet jobs)"
shot jobEditor "$(sheet jobEditor)"
shot bucketLifecycle "$vers" "$(sheet bucketSettings)" "$(tab 0)"
shot lifecycleRule "$vers" "$(sheet lifecycleRule)"
shot bucketObjectLock "$lock" "$(sheet bucketSettings)" "$(tab 1)"
shot bucketPolicy "$vers" "$(sheet bucketSettings)" "$(tab 2)"
shot bucketUploads "$vers" "$(sheet bucketSettings)" "$(tab 3)"
shot newFolder "$plain" "$(sheet folder)"
shot newBucket "$plain" "$(sheet bucket)"
shot deleteBucket "$plain" "$(sheet deleteBucket)"
shot deleteObjects "$plain" "$(sel 'readme.txt|archive.zip')" "$(sheet deleteObjects)"
shot copyTo "$plain" "$(sel 'readme.txt|archive.zip')" "$(sheet copyTo)"
shot scan "$plain" "$(sheet scan)"
shot retention "$lock" "$(sheet retention)"
echo "done: $out"
