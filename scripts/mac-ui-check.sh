#!/usr/bin/env bash
# Opens Tornado's Mac windows for real and takes screenshots, for a hands-on check
# without a Mac at hand (runs on GitHub's macOS machines). Screenshots go to
# dist/ui-check/ and, base64-encoded between markers, into the log.
# Usage: scripts/mac-ui-check.sh  (after scripts/build-mac.sh)
set -uo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="$ROOT/dist/ui-check"; mkdir -p "$OUT"
APP="$ROOT/dist/Tornado.app/Contents/MacOS/Tornado"
H=(-H 'X-Tornado-Ext: 1' -H 'Content-Type: application/json')
API=http://127.0.0.1:47321

shot() { # name
  sleep "${2:-2}"
  screencapture -x "$OUT/$1.png" || { echo "screencapture failed for $1"; return; }
  sips -Z 1500 -s format jpeg -s formatOptions 65 "$OUT/$1.png" --out "$OUT/$1.jpg" >/dev/null
  echo "=====SHOT $1 BEGIN"; base64 -i "$OUT/$1.jpg" | fold -w 4000; echo "=====SHOT $1 END"
}

# a slow local file server, so downloads stay running while we look
python3 "$ROOT/scripts/ui-check-server.py" &
SRV=$!

export TORNADO_NO_BROWSER=1
"$APP" > "$OUT/app.log" 2>&1 &
PID=$!
for i in $(seq 1 20); do curl -fsS "${H[@]}" $API/ping >/dev/null 2>&1 && break; sleep 1; done

shot 1-main-window 4
curl -fsS "${H[@]}" -X POST -d '{"url":"http://127.0.0.1:8765/Big%20Installer.dmg","referrer":"http://127.0.0.1:8765/"}' $API/add; echo
shot 2-new-download-from-browser 3
curl -fsS "${H[@]}" -X POST -d '{"urls":["http://127.0.0.1:8765/Movie.mkv"]}' $API/cli; echo
shot 3-download-running 6
curl -fsS "${H[@]}" -X POST -d '{"links":["http://127.0.0.1:8765/a.zip","http://127.0.0.1:8765/b.pdf","http://127.0.0.1:8765/c.mp3"],"pageUrl":"http://127.0.0.1:8765/"}' $API/grab; echo
shot 4-grab-links 3
TOKEN="$(curl -fsS $API/ | sed -n 's/.*const TOKEN = "\([^"]*\)".*/\1/p')"
curl -fsS -H "X-Tornado-Token: $TOKEN" -H 'Content-Type: application/json' -X POST -d '{"view":"settings"}' $API/api/showMain; echo
shot 5-settings 2
curl -fsS "${H[@]}" -X POST -d '{"urls":["http://127.0.0.1:8765/small/Report.pdf"]}' $API/cli; echo
shot 5b-download-complete 5
osascript -e 'tell application "System Events" to tell appearance preferences to set dark mode to true' 2>&1 || echo "no dark mode switch"
curl -fsS "${H[@]}" $API/show >/dev/null
shot 6-dark-mode 3
osascript -e 'tell application "System Events" to tell appearance preferences to set dark mode to false' >/dev/null 2>&1

curl -fsS "${H[@]}" -X POST $API/quit; echo
for i in $(seq 1 10); do kill -0 $PID 2>/dev/null || break; sleep 1; done
kill -0 $PID 2>/dev/null && { echo "app did not quit"; kill -9 $PID; }
kill $SRV 2>/dev/null
echo "----- app log"; cat "$OUT/app.log"
