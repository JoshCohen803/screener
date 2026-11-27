#!/bin/sh
# Publishes the files in build/out as GitHub release vX.Y.Z (run by GitHub Actions; V is the version).
set -e
set -- build/out/Screener-Setup-$V.exe
for f in build/out/Screener-update-$V.zip build/out/Screener-update-$V.zip.sha256; do
  [ -f "$f" ] && set -- "$@" "$f"
done
NOTES=build/notes/$V.md
[ -f "$NOTES" ] || NOTES=/dev/null
gh release create "v$V" "$@" --target "$GITHUB_SHA" --title "Screener $V" --notes-file "$NOTES"
