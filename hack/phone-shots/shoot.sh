#!/bin/sh
# Take the phone-layout screenshots the remote-access plan asks for:
# the real web app at 390x844 and 768x1024 against the canned answers of
# hack/phone-shots. Chrome's headless --window-size cannot go below 500px
# wide, so the viewport is set through DevTools (hack/phone-shots/cdp.py).
# Run from the repo root:
#
#	sh hack/phone-shots/shoot.sh [out-dir]   # default: /tmp/hcc-shots
set -eu
OUT="${1:-/tmp/hcc-shots}"
PORT=7899
CDP=9333
BASE="http://127.0.0.1:${PORT}"
CHROME="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
[ -x "$CHROME" ] || CHROME="$(command -v chromium || command -v google-chrome)"
mkdir -p "$OUT"

go run ./hack/phone-shots "$PORT" >/dev/null 2>&1 &
SRV=$!
"$CHROME" --headless=new --disable-gpu --no-first-run --no-default-browser-check \
	--remote-debugging-port="$CDP" --user-data-dir="$(mktemp -d)" about:blank >/dev/null 2>&1 &
CH=$!
trap 'kill $SRV $CH 2>/dev/null || true' EXIT
until curl -sf "$BASE/api/session" >/dev/null 2>&1; do sleep 0.3; done
until curl -sf "http://127.0.0.1:${CDP}/json/version" >/dev/null 2>&1; do sleep 0.3; done

# The seed page stores a device token, so the app opens in phone mode.
python3 hack/phone-shots/cdp.py "$CDP" 390 844 "$BASE/seed" "$OUT/seed.png"

shot() { # shot <name> <width> <height> <path>
	python3 hack/phone-shots/cdp.py "$CDP" "$2" "$3" "$BASE$4" "$OUT/$1.png"
}

shot home-390 390 844 /#/
shot agents-390 390 844 /#/agents
shot agent-390 390 844 '/#/agent/review-bot/hcc-dev/j7'
shot devices-390 390 844 /#/devices
shot home-768 768 1024 /#/
shot agents-768 768 1024 /#/agents
shot agent-768 768 1024 '/#/agent/review-bot/hcc-dev/j7'
shot devices-768 768 1024 /#/devices
