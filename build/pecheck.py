#!/usr/bin/env python3
"""Build check: every .exe/.dll in the engine folder must be 64-bit Intel/AMD (x64), and every
function it imports from another bundled DLL must exist there. Fails the build otherwise.
Usage: pecheck.py <engine dir>   Needs python pefile."""
import sys, os, glob, pefile
d = sys.argv[1]
files = [f for f in glob.glob(os.path.join(d, "**", "*"), recursive=True) if f.lower().endswith((".dll", ".exe"))]
exports, bad = {}, []
for f in files:
    if os.path.dirname(f) == d.rstrip("/") and f.lower().endswith(".dll"):
        pe = pefile.PE(f)
        exports[os.path.basename(f).lower()] = {s.name.decode() for s in pe.DIRECTORY_ENTRY_EXPORT.symbols if s.name} if hasattr(pe, "DIRECTORY_ENTRY_EXPORT") else set()
for f in files:
    pe = pefile.PE(f)
    if pe.FILE_HEADER.Machine != 0x8664:
        bad.append("%s is not x64 (machine 0x%x)" % (f, pe.FILE_HEADER.Machine))
    for imp in getattr(pe, "DIRECTORY_ENTRY_IMPORT", []):
        dll = imp.dll.decode().lower()
        if dll in exports:
            miss = [i.name.decode() for i in imp.imports if i.name and i.name.decode() not in exports[dll]]
            if miss:
                bad.append("%s needs %s from %s, which isn't there" % (f, ", ".join(miss), dll))
if bad:
    print("ENGINE FILE CHECK FAILED:\n  " + "\n  ".join(bad))
    sys.exit(1)
print("engine file check: %d files, all x64, all imports found" % len(files))
