#!/usr/bin/env python3
"""Copies the x64 (amd64) Microsoft runtime DLLs out of the FreeSWITCH MSI.
The MSI holds both x64 and ARM64 copies under the same names, so a flat extract
(msiextract) can leave the ARM64 ones. Here they are picked by their File-table key.
Usage: vcruntime.py <FreeSWITCH.msi> <dest dir>   Needs msitools (msiinfo) and python cabarchive."""
import subprocess, sys, os, cabarchive
msi, dest = sys.argv[1], sys.argv[2]
cab = subprocess.run(["msiinfo", "extract", msi, "media1.cab"], check=True, capture_output=True).stdout
arc = cabarchive.CabArchive(cab)
want = ["vcruntime140.dll", "vcruntime140_1.dll", "msvcp140.dll"]
for w in want:
    keys = [k for k in arc if k.startswith(w + "_amd64.")]
    if len(keys) != 1:
        sys.exit("vcruntime.py: expected one amd64 copy of %s, found %s" % (w, keys))
    with open(os.path.join(dest, w), "wb") as f:
        f.write(arc[keys[0]].buf)
    print("x64 runtime:", w, "from", keys[0])
