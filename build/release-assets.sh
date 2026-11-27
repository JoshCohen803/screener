#!/bin/sh
# Publishes the files in build/out as a GitHub release for the current tag (run by GitHub Actions).
set -e
V=${GITHUB_REF_NAME#v}
set -- build/out/Screener-Setup-$V.exe
for f in build/out/Screener-update-$V.zip build/out/Screener-update-$V.zip.sha256; do
  [ -f "$f" ] && set -- "$@" "$f"
done
NOTES=build/notes/$V.md
[ -f "$NOTES" ] || NOTES=/dev/null
gh release create "$GITHUB_REF_NAME" "$@" --title "Screener $V" --notes-file "$NOTES"
