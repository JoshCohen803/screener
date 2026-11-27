#!/bin/sh
# Runs Screener on Linux with the fake engine, for testing only.
set -e
D=${1:-/tmp/ps-run}
cd "$(dirname "$0")/.."
mkdir -p "$D/engine"
go build -o "$D/engine/FreeSwitchConsole.exe" ./tools/fakefs
go build -o "$D/Screener" .
pkill -f "Screener console" 2>/dev/null || true
pkill -f "$D/engine/FreeSwitchConsole.exe" 2>/dev/null || true
sleep 0.5
rm -rf "$D/data"
cd "$D" && nohup ./Screener console > app.out 2>&1 &
sleep 1.5
echo "running in $D"
