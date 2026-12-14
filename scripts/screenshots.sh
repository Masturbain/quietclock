#!/bin/sh
# Regenerate docs/screenshots from the running daemon (or a saved status file).
# Usage: scripts/screenshots.sh [status.json]
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
if [ $# -gt 0 ]; then
	cp "$1" "$tmp/status.json"
else
	quietclock status --json >"$tmp/status.json"
fi
(cd "$root" && QUIETCLOCK_STATUS="$tmp/status.json" QUIETCLOCK_SHOTS="$tmp" go test -count=1 -run TestRenderScreenshots ./internal/tui)
mkdir -p "$root/docs/screenshots"
for name in dashboard fan-curve; do
	python3 "$root/scripts/ansi2svg.py" "$tmp/$name.ans" >"$root/docs/screenshots/$name.svg"
done
