# Screener

A call screener for radio talk shows, for Windows. It runs as a Windows service with a
browser screen on port 8080, and uses a bundled copy of the FreeSWITCH phone engine
(official Windows build, MPL 1.1) for SIP calls and sound-card audio.

## What's new

See [CHANGELOG.md](CHANGELOG.md) for what changed in each version.
See [ROADMAP.md](ROADMAP.md) for what's planned.

## Install

Download `Screener-Setup-X.Y.Z.exe` from [Releases](../../releases) and run it.
From 0.2.2 on, later versions can be installed from inside Screener:
Tools > Admin > Updates > Check for updates. Settings, SIP accounts, call history,
directory and logs are kept. Screener only contacts GitHub when you click Check.

## Release files

- `Screener-Setup-X.Y.Z.exe`: full installer (program and phone engine).
- `Screener-update-X.Y.Z.zip` and `.sha256`: small in-app update package (Screener.exe plus a
  manifest with the SHA-256 of every program file). Screener checks the download against the
  published checksum, checks every file, and tests-runs the new version before it switches over,
  keeping the old files so it can go back automatically if the new version doesn't start.

## Building

Releases are built by GitHub Actions (`.github/workflows/release.yml`): when `main` holds a
`Version` (in `paths.go`) that has no release yet, it builds and publishes release `vX.Y.Z`
with the notes from `build/notes/X.Y.Z.md`. Every release also gets an entry at the top of
`CHANGELOG.md`. The build downloads the official FreeSWITCH
1.10.12 MSI (checked by SHA-256), takes only the files Screener needs, and checks every engine
file is 64-bit with all its imports present (`build/pecheck.py`).

Local test run on Linux with a simulated engine: `tools/run-local.sh`, then `python3 tools/flowtest.py`.
