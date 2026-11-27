#!/bin/sh
# Builds the Windows installer. Needs: go, makensis (NSIS), and the official FreeSWITCH MSI
# (FreeSWITCH-1.10.12-Release-x64.msi from files.freeswitch.org) unpacked with msiextract into $FSX.
set -e
cd "$(dirname "$0")/.."
VERSION=$(grep -o 'Version = "[^"]*"' paths.go | cut -d'"' -f2)
FSX=${FSX:-/tmp/claude-0/fs/x/FreeSWITCH}
MSI=${MSI:-/tmp/claude-0/fs/FreeSWITCH-1.10.12-Release-x64.msi}
ST=build/stage
rm -rf "$ST" && mkdir -p "$ST/engine/mod" "$ST/licenses"
UPDATE_REPO=${UPDATE_REPO:-JoshCohen803/screener}
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -H=windowsgui -X main.UpdateRepo=$UPDATE_REPO" -o "$ST/Screener.exe" .
for f in FreeSwitchConsole.exe FreeSwitch.dll libapr.dll libpng16.dll libsndfile-1.dll libspandsp.dll libteletone.dll pcre.dll pthread.dll zlib.dll; do
  cp "$FSX/$f" "$ST/engine/"
done
# Microsoft runtime: the x64 copies, picked from the MSI by name (the flat extract may hold ARM64 ones).
python3 build/vcruntime.py "$MSI" "$ST/engine"
for m in mod_sofia mod_event_socket mod_commands mod_dptools mod_dialplan_xml mod_conference mod_loopback mod_PortAudio mod_logfile mod_sndfile mod_tone_stream; do
  cp "$FSX/mod/$m.dll" "$ST/engine/mod/"
done
python3 build/pecheck.py "$ST/engine"
cp build/FreeSWITCH-LICENSE.txt "$ST/licenses/FreeSWITCH-LICENSE.txt"
cp build/README.txt "$ST/README.txt"
mkdir -p build/out
makensis -V2 -DVERSION="$VERSION" build/installer.nsi
python3 build/make_update.py "$ST" "$VERSION" build/out $UPDATE_FLAGS
echo "built build/out/Screener-Setup-$VERSION.exe"
