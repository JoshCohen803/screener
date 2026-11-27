#!/usr/bin/env python3
"""Makes the in-app update package for a release.
Usage: make_update.py <stage dir> <version> <out dir> [--with-engine]
The package (Screener-update-<version>.zip) holds Screener.exe and manifest.json. The manifest lists
the SHA-256 of every program file (Screener.exe and everything under engine/), so Screener can check
that the engine already installed matches before it updates. --with-engine also packs the engine
files, for releases that change the phone engine."""
import hashlib, json, os, sys, zipfile
stage, version, out = sys.argv[1], sys.argv[2], sys.argv[3]
with_engine = "--with-engine" in sys.argv[4:]
def sha(p):
    h = hashlib.sha256()
    with open(p, "rb") as f:
        for b in iter(lambda: f.read(1 << 20), b""):
            h.update(b)
    return h.hexdigest()
files = {"Screener.exe": sha(os.path.join(stage, "Screener.exe"))}
for root, _, names in os.walk(os.path.join(stage, "engine")):
    for n in names:
        p = os.path.join(root, n)
        files[os.path.relpath(p, stage).replace(os.sep, "/")] = sha(p)
payload = ["Screener.exe"] + (sorted(k for k in files if k.startswith("engine/")) if with_engine else [])
man = {"version": version, "files": files, "payload": payload}
os.makedirs(out, exist_ok=True)
zp = os.path.join(out, "Screener-update-%s.zip" % version)
with zipfile.ZipFile(zp, "w", zipfile.ZIP_DEFLATED) as z:
    z.writestr("manifest.json", json.dumps(man, indent=2, sort_keys=True))
    for f in payload:
        z.write(os.path.join(stage, f.replace("/", os.sep)), f)
with open(zp + ".sha256", "w") as f:
    f.write("%s  %s\n" % (sha(zp), os.path.basename(zp)))
print("update package:", zp, "(%d files listed, %d packed)" % (len(files), len(payload)))
