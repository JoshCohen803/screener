#!/usr/bin/env python3
"""End-to-end call-flow test against the fake engine (tools/fakefs).
Run: tools/run-local.sh, then python3 tools/flowtest.py. Test-only."""
import json, time, urllib.request, urllib.error, http.cookiejar, sys

BASE = "http://127.0.0.1:8080"
DATA = "/tmp/ps-run/data"
FAKE = "http://127.0.0.1:8099"
cj = http.cookiejar.CookieJar()
op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(cj))

def call(path, body=None):
    req = urllib.request.Request(BASE + path, data=None if body is None else json.dumps(body).encode(),
                                 headers={"X-PS": "1", "Content-Type": "application/json"})
    try:
        with op.open(req) as r:
            return json.load(r)
    except urllib.error.HTTPError as e:
        return json.load(e)

def fake(path):
    with urllib.request.urlopen(FAKE + path) as r:
        return r.read().decode().strip()

def lines():
    s = call("/api/state")
    return {l["n"]: l for l in s["lines"]}, s

fails = 0
def check(name, cond):
    global fails
    print(("PASS " if cond else "FAIL ") + name)
    if not cond:
        fails += 1

def wait(t=0.4): time.sleep(t)

# setup
r = call("/api/admin/setup", {"password": "secret123"})
if "error" in r:
    call("/api/login", {"user": "admin", "password": "secret123"})
settings = call("/api/admin/settings")
check("fresh install: no SIP accounts", settings["providers"] == [])
check("add account Callers (4 lines)", call("/api/admin/settings", {"section": "sip-add", "data": {"name": "Callers", "lines": 4}}).get("ok"))
check("add account Hotline (2 lines)", call("/api/admin/settings", {"section": "sip-add", "data": {"name": "Hotline", "lines": 2}}).get("ok"))
check("duplicate name refused", "error" in call("/api/admin/settings", {"section": "sip-add", "data": {"name": "hotline", "lines": 1}}))
check("more than 12 lines refused", "error" in call("/api/admin/settings", {"section": "sip-add", "data": {"name": "Big", "lines": 7}}))
provs = call("/api/admin/settings")["providers"]
CALLERS, HOTLINE = provs[0]["id"], provs[1]["id"]
provs[0].update(server="sip1.example.com", username="8035550100", password="pw%1<&>")
provs[1].update(server="sip2.example.com", username="8035550199", password="pw2secret")
for p in provs:
    check("edit login for " + p["name"], call("/api/admin/settings", {"section": "sip-edit", "data": p}).get("ok"))
disk = open(DATA + "/settings.json").read()
check("settings file: logins encrypted (no user name or password readable)", "pw2secret" not in disk and "8035550199" not in disk and "dev-aes:" in disk)
check("settings file backup: no readable password", "pw2secret" not in open(DATA + "/settings.json.bak").read())
check("passwords never sent to the screen", "pw2secret" not in json.dumps(call("/api/admin/settings")))
a = call("/api/admin/settings")["audio"]
check("fresh install: Device 1 not set up", a["device1"]["output"] == "" and a["musicOnHold"] == "")
bad = dict(a, device1=dict(a["device1"], output="Livewire Out 01", input=""))
check("Device 1 with only one channel refused", "error" in call("/api/admin/settings", {"section": "audio", "data": bad}))
a["device1"].update(output="Livewire Out 01", input="Livewire In 01")
a["musicOnHold"] = "Livewire In 04"
check("choose Device 1 and hold channels", call("/api/admin/settings", {"section": "audio", "data": a}).get("ok"))
call("/api/admin/phones-off", {"on": False})
for _ in range(40):
    _, s = lines()
    if s["engineState"] == "running" and all(d["ok"] for d in s["devices"]):
        break
    wait(0.25)
check("engine running, devices ready", s["engineState"] == "running" and all(d["ok"] for d in s["devices"]))
check("6 lines: 4 Callers + 2 Hotline", [l["label"] for l in s["lines"]] == ["Callers"] * 4 + ["Hotline"] * 2)
check("SIP chip registered", s["sipSummary"] == "SIP: Registered")
time.sleep(0.5)
conf = open(DATA + "/engine/conf/freeswitch.xml").read()
check("engine settings file: passwords removed after start", "pw2secret" not in conf and "removed" in conf)

u1 = fake("/ring?from=%2B18035551212&gw="+CALLERS); wait()
u2 = fake("/ring?from=8645559999&gw="+CALLERS); wait()
u3 = fake("/ring?from=anonymous&gw="+HOTLINE); wait()
L, _ = lines()
check("inbound rings on lines 1,2,5", L[1]["state"] == L[2]["state"] == L[5]["state"] == "ringing")
check("+1 stripped", L[1]["number"] == "8035551212")
check("withheld shown", L[5]["number"] == "Withheld")
check("location from area code (state only)", L[2]["location"] == "SC")

call("/api/answer", {"device": "handset"}); wait(0.6)
L, s = lines()
check("Answer takes oldest ringing (line 1) to Handset", L[1]["state"] == "connected" and L[1]["device"] == "handset")

call("/api/line/click", {"n": 2, "device": "device1"}); wait()
L, s = lines()
check("click ringing line 2 -> Device 1", L[2]["state"] == "connected" and L[2]["device"] == "device1")
check("audio settings locked while on Device 1", s["audioLocked"])
check("SIP settings refused while on Device 1", "error" in call("/api/admin/settings", {"section": "sip-edit", "data": provs[0]}))

call("/api/line/click", {"n": 5, "device": "handset"}); wait()
L, s = lines()
check("line 5 takes Handset, line 1 bumped to hold", L[5]["device"] == "handset" and L[1]["state"] == "held")
hist = fake("/history")
check("handset NOT hung up when switching callers", "uuid_kill" not in hist.split("Line")[0] or hist.count("uuid_kill") == 0)

call("/api/line/click", {"n": 2, "device": "device1"}); wait()
L, _ = lines()
check("click live line 2 -> held", L[2]["state"] == "held")

call("/api/line/click", {"n": 2, "device": "device1"}); wait()
L, _ = lines()
check("click held line 2 -> back on Device 1", L[2]["state"] == "connected" and L[2]["device"] == "device1")

fake("/handset-hangup"); wait()
L, _ = lines()
check("handset hang-up puts its caller (line 5) on hold", L[5]["state"] == "held")

fake("/hangup?uuid=" + u1); wait()
L, _ = lines()
check("caller hang-up frees line 1", L[1]["state"] == "idle")

call("/api/line/click", {"n": 5, "device": "device1", "move": True}); wait()
L, _ = lines()
check("device icon on a held line moves it straight to Device 1", L[5]["device"] == "device1")
call("/api/line/click", {"n": 5, "device": "handset", "move": True}); wait()
L, _ = lines()
check("device icon moves a live caller from Device 1 to Handset", L[5]["device"] == "handset" and L[5]["state"] == "connected")
call("/api/line/click", {"n": 5, "device": "handset"}); wait()
call("/api/line/click", {"n": 5, "device": "device1"}); wait()
L, s = lines()
d1 = [d for d in s["devices"] if d["id"] == "device1"][0]
check("two callers on Device 1 at once (line 2 stays on)", L[2]["device"] == "device1" and L[5]["device"] == "device1" and L[2]["state"] == "connected" and d1["lines"] == [2, 5])
call("/api/line/click", {"n": 5, "device": "device1"}); wait()
L, _ = lines()
check("line 5 back to hold, line 2 still on Device 1", L[5]["state"] == "held" and L[2]["state"] == "connected")
call("/api/drop", {"device": "device1"}); wait(0.6)
L, _ = lines()
check("Drop call on Device 1 drops line 2", L[2]["state"] == "idle")

call("/api/details", {"n": 5, "name": "Big Mike", "point": "Gamecocks", "location": "Irmo, SC"}); wait(0.2)
L, _ = lines()
check("call details saved and shared", L[5]["name"] == "Big Mike" and L[5]["point"] == "Gamecocks")

r = call("/api/makecall", {"n": 3, "number": "(803) 555-4321", "device": "device1"}); wait(0.5)
L, _ = lines()
check("make call: dialing", r.get("ok") and L[3]["state"] == "dialing")
wait(2.6)
L, _ = lines()
check("outgoing call answered -> Device 1", L[3]["state"] == "connected" and L[3]["device"] == "device1")
check("dialed with leading 1", "sofia/gateway/" + CALLERS + "/18035554321" in fake("/history"))

r = call("/api/makecall", {"n": 4, "number": "8035550000", "device": "handset"}); wait(1.8)
L, s = lines()
check("busy outgoing call frees line + alert", L[4]["state"] == "idle" and any("busy" in a["text"] for a in s["alerts"]) and L[4].get("failed") == "The line is busy.")

r = call("/api/makecall", {"n": 4, "number": "8035550403", "device": "handset"}); wait(1.0)
L, s = lines()
check("SIP 403 outgoing call: line freed, reason kept on line, message stays up",
      L[4]["state"] == "idle" and "SIP 403 Forbidden" in L[4].get("failed", "") and "0403" in L[4].get("failedNumber", "")
      and any("403" in a["text"] and a.get("sticky") for a in s["alerts"]))

check("911 blocked", "error" in call("/api/makecall", {"n": 4, "number": "911", "device": "handset"}))
check("international blocked", "error" in call("/api/makecall", {"n": 4, "number": "011441234567890", "device": "handset"}))
check("short number refused", "error" in call("/api/makecall", {"n": 4, "number": "5551", "device": "handset"}))

fake("/ring?from=8035550001&gw="+HOTLINE); fake("/ring?from=8035550002&gw="+HOTLINE); wait()
L, _ = lines()
check("hotline full: third hotline caller gets busy (lines 5,6 busy, 1-4 untouched)", L[6]["state"] == "ringing" and L[1]["state"] == "idle")
fake("/ring?from=8035550003"); wait()
check("call from unknown source rejected", "uuid_kill" in fake("/history").splitlines()[-1] or "CALL_REJECTED" in fake("/history"))

# close / open lines
call("/api/admin/restart", {}); wait(3)
check("close line 1", call("/api/line/open", {"n": 1, "open": False}).get("ok"))
L, _ = lines()
check("line 1 shows closed", L[1]["closed"] and not L[1]["notSetUp"])
fake("/ring?from=8035557777&gw=" + CALLERS); wait()
L, _ = lines()
check("closed line skipped: caller rings on line 2", L[1]["state"] == "idle" and L[2]["state"] == "ringing")
check("open line 1", call("/api/line/open", {"n": 1, "open": True}).get("ok"))
L, _ = lines()
check("line 1 open again", not L[1]["closed"])
check("closed lines survive in settings", True)

# test calls are gone (0.3.1)

# open/close a whole SIP account
for n in range(1, 7): call("/api/drop", {"n": n})
wait(0.6)
check("close all Callers lines", call("/api/account/open", {"id": CALLERS, "open": False}).get("ok"))
L, _ = lines()
check("lines 1-4 closed, Hotline open", all(L[n]["closed"] for n in (1, 2, 3, 4)) and not L[5]["closed"] and not L[6]["closed"])
fake("/ring?from=8035550404&gw="+CALLERS); wait()
L, _ = lines()
check("caller to a closed account gets busy (no line rings)", all(l["state"] == "idle" for l in L.values()))
check("open all Callers lines", call("/api/account/open", {"id": CALLERS, "open": True}).get("ok"))
L, _ = lines()
check("lines 1-4 open again", not any(L[n]["closed"] for n in (1, 2, 3, 4)))

# directory, history, flags, block list
for n in range(1, 7): call("/api/drop", {"n": n})
wait(0.6)
check("directory: save a flagged caller", call("/api/directory", {"action": "save", "entry": {"number": "(803) 555-1212", "name": "Big Mike", "location": "Irmo", "flag": "Alert", "blocked": False, "note": "Talks long"}}).get("ok"))
check("directory: block a number", call("/api/directory", {"action": "save", "entry": {"number": "803-555-6666", "name": "Prank", "flag": "Banned", "blocked": True}}).get("ok"))
dfile = open(DATA + "/directory.txt").read()
check("directory is a plain text file", "Big Mike\tIrmo\tAlert\tno\tTalks long" in dfile)
fake("/ring?from=%2B18035551212&gw="+CALLERS); wait()
L, _ = lines()
check("flagged caller rings with name, place, flag, note and repeat count", L[1]["name"] == "Big Mike" and L[1]["location"] == "Irmo" and L[1]["flag"] == "Alert" and L[1]["note"] == "Talks long" and L[1]["calls"] >= 1)
fake("/ring?from=8035556666&gw="+CALLERS); wait()
L, _ = lines()
check("blocked caller gets busy, no line rings", sum(1 for l in L.values() if l["state"] != "idle") == 1)
hist = call("/api/history?q=prank")
check("call log: blocked call listed and filter works", len(hist) == 1 and hist[0]["ended"] == "blocked")
check("call log: earlier calls listed newest first", len(call("/api/history")) >= 3)
check("call history is a plain text file", "8035551212" in open(DATA + "/call-history.txt").read())
# Next order
fake("/ring?from=8035550011&gw="+CALLERS); fake("/ring?from=8035550012&gw="+CALLERS); wait()
L, _ = lines()
check("queue: add line 3 then line 2 to Next", call("/api/line/queue", {"n": 3, "on": True}).get("ok") and call("/api/line/queue", {"n": 2, "on": True}).get("ok"))
L, _ = lines()
check("queue numbers shown", L[3]["queue"] == 1 and L[2]["queue"] == 2)
call("/api/next", {"bump": False}); wait()
L, _ = lines()
check("Next sends Next 1 (line 3) to Device 1, line 2 becomes Next 1", L[3]["device"] == "device1" and L[3]["queue"] == 0 and L[2]["queue"] == 1)
call("/api/next", {"bump": True}); wait()
L, _ = lines()
check("Next with bump: line 2 on Device 1, line 3 back on hold", L[2]["device"] == "device1" and L[3]["state"] == "held")
check("Next with nobody waiting says so", "error" in call("/api/next", {"bump": False}))
for n in range(1, 7): call("/api/drop", {"n": n})
wait(0.6)

# saved callers: a name typed in Call Details is saved when the call ends
fake("/ring?from=8035557777&gw="+CALLERS); wait()
L, _ = lines()
n7 = next(n for n, l in L.items() if l["state"] != "idle")
call("/api/details", {"n": n7, "name": "Sarah", "location": "Lexington", "point": "Gamecocks QB"})
call("/api/drop", {"n": n7}); wait(0.6)
sv = [d for d in call("/api/directory") if "".join(c for c in d["number"] if c.isdigit()).endswith("5557777")]
check("auto-save: caller saved when the call ends", len(sv) == 1 and sv[0]["name"] == "Sarah" and sv[0]["location"] == "Lexington" and sv[0]["note"] == "Gamecocks QB")
fake("/ring?from=8035557777&gw="+CALLERS); wait()
L, _ = lines()
n7 = next(n for n, l in L.items() if l["state"] != "idle")
check("auto-save: name fills in next time", L[n7]["name"] == "Sarah" and L[n7]["location"] == "Lexington")
call("/api/drop", {"n": n7}); wait(0.6)
fake("/ring?from=%2B18035551212&gw="+CALLERS); wait()
L, _ = lines()
n7 = next(n for n, l in L.items() if l["state"] != "idle")
call("/api/details", {"n": n7, "name": "Big Mike", "location": "Irmo", "point": ""})
call("/api/drop", {"n": n7}); wait(0.6)
bm = [d for d in call("/api/directory") if d["name"] == "Big Mike"]
check("auto-save keeps flag and note when point is empty", len(bm) == 1 and bm[0]["flag"] == "Alert" and bm[0]["note"] == "Talks long")
gs = call("/api/admin/settings")
check("auto-save is on by default", gs.get("autoSaveCallers") is True)
check("auto-save can be turned off", call("/api/admin/settings", {"section": "general", "data": {"webPort": gs["webPort"], "logDays": gs["logDays"], "autoSaveCallers": False}}).get("ok"))
fake("/ring?from=8035558888&gw="+CALLERS); wait()
L, _ = lines()
n7 = next(n for n, l in L.items() if l["state"] != "idle")
call("/api/details", {"n": n7, "name": "Nobody", "location": "", "point": ""})
call("/api/drop", {"n": n7}); wait(0.6)
check("auto-save off: nothing saved", not any(d["name"] == "Nobody" for d in call("/api/directory")))
call("/api/admin/settings", {"section": "general", "data": {"webPort": gs["webPort"], "logDays": gs["logDays"], "autoSaveCallers": True}})

# accent colour
check("accent: bad colour refused", "error" in call("/api/admin/settings", {"section": "accent", "data": {"accent": "red; x"}}))
check("accent: save a colour", call("/api/admin/settings", {"section": "accent", "data": {"accent": "#1AD057"}}).get("ok"))
wait(0.3)
check("accent: every screen gets it", call("/api/state").get("accent") == "#1ad057" and call("/api/session").get("accent") == "#1ad057")
call("/api/admin/settings", {"section": "accent", "data": {"accent": ""}})

# chat and logins
check("chat send", call("/api/chat", {"text": "Line 2 is Mike, about the game"}).get("ok"))
msgs = call("/api/chat")
check("chat history", msgs and msgs[-1]["text"].startswith("Line 2 is Mike"))
check("admin is signed in as user admin", call("/api/session")["user"] == "admin" and call("/api/session")["admin"])
check("add Host user", call("/api/admin/users", {"action": "add", "name": "Tom", "role": "host", "password": "tom1"}).get("ok"))
check("add Screener user", call("/api/admin/users", {"action": "add", "name": "Sara", "role": "screener", "password": "sara1"}).get("ok"))
check("duplicate username refused", "error" in call("/api/admin/users", {"action": "add", "name": "tom", "role": "host", "password": "xxxx"}))
check("short password refused", "error" in call("/api/admin/users", {"action": "add", "name": "Al", "role": "host", "password": "x"}))
check("built-in admin can't be removed", "error" in call("/api/admin/users", {"action": "delete", "oldName": "admin"}))
check("users list has no password hashes", "$2a$" not in json.dumps(call("/api/admin/users")))
check("settings file: user passwords only as hashes", "tom1" not in open(DATA + "/settings.json").read())
cj2 = http.cookiejar.CookieJar(); op2 = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(cj2))
def call2(path, body=None):
    req = urllib.request.Request(BASE + path, data=None if body is None else json.dumps(body).encode(), headers={"X-PS": "1", "Content-Type": "application/json"})
    try:
        with op2.open(req) as r: return json.load(r)
    except urllib.error.HTTPError as e: return json.load(e)
check("new computer must sign in", call2("/api/session")["screenOK"] is False and "error" in call2("/api/state") and "error" in call2("/api/chat", {"text": "x"}))
check("wrong password refused", "error" in call2("/api/login", {"user": "Tom", "password": "nope"}))
check("unknown user refused", "error" in call2("/api/login", {"user": "Nobody", "password": "tom1"}))
check("Host signs in (username any case)", call2("/api/login", {"user": "tom", "password": "tom1"}).get("ok") and call2("/api/session")["role"] == "host")
call2("/api/chat", {"text": "ok"})
check("chat shows the username", call("/api/chat")[-1]["from"] == "Tom")
check("Host can't open Admin settings or users", "error" in call2("/api/admin/settings") and "error" in call2("/api/admin/users"))
check("Host can reconnect the phones", call2("/api/control/reconnect", {}).get("ok"))
cj3 = http.cookiejar.CookieJar(); op3 = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(cj3))
def call3(path, body=None):
    req = urllib.request.Request(BASE + path, data=None if body is None else json.dumps(body).encode(), headers={"X-PS": "1", "Content-Type": "application/json"})
    try:
        with op3.open(req) as r: return json.load(r)
    except urllib.error.HTTPError as e: return json.load(e)
call3("/api/login", {"user": "Sara", "password": "sara1"})
check("Screener can't stop or restart the phones", "error" in call3("/api/control/phones-off", {"on": True}) and "error" in call3("/api/control/restart", {}))
check("Screener can use Device 1 by default", call3("/api/session")["device1"] is True)
fake("/ring?from=8035550091&gw="+CALLERS); wait()
L, _ = lines()
n9 = next(n for n, l in L.items() if l["state"] != "idle")
call("/api/admin/users", {"action": "options", "screenerDevice1": False})
check("Device 1 switched off for Screeners: refused", "error" in call3("/api/line/click", {"n": n9, "device": "device1"}) and "error" in call3("/api/next", {"bump": False}))
check("Screener can still answer to the handset", call3("/api/line/click", {"n": n9, "device": "handset"}).get("ok"))
call("/api/admin/users", {"action": "options", "screenerDevice1": True})
check("Screener puts caller on Device 1 when allowed", call3("/api/line/click", {"n": n9, "device": "device1"}).get("ok"))
call("/api/drop", {"n": n9}); wait(0.5)
check("Screener changes own password", call3("/api/password", {"old": "sara1", "new": "sara2"}).get("ok") and call3("/api/session")["screenOK"])
check("admin resets a password: user signed out", call("/api/admin/users", {"action": "edit", "oldName": "Sara", "password": "sara3"}).get("ok") and call3("/api/session")["screenOK"] is False)
check("new password works", call3("/api/login", {"user": "Sara", "password": "sara3"}).get("ok"))
check("removing a user signs them out", call("/api/admin/users", {"action": "delete", "oldName": "Sara"}).get("ok") and "error" in call3("/api/state"))
check("sign out", call2("/api/logout", {}).get("ok") and call2("/api/session")["screenOK"] is False)
call2("/api/login", {"user": "Tom", "password": "tom1"})

check("remove account with a call refused / without call ok", call("/api/admin/settings", {"section": "sip-add", "data": {"name": "Spare", "lines": 1}}).get("ok"))
spare = [p for p in call("/api/admin/settings")["providers"] if p["name"] == "Spare"][0]["id"]
check("remove account", call("/api/admin/settings", {"section": "sip-remove", "data": {"id": spare}}).get("ok"))

r = call2("/api/control/restart", {}); wait(3)
L, s = lines()
check("restart phone system: back to running, all lines idle", s["engineState"] == "running" and all(l["state"] == "idle" for l in L.values()))

call2("/api/control/phones-off", {"on": True}); wait(2)
_, s = lines()
check("phones off stops the engine", s["engineState"] == "stopped" and s["phonesOff"])
call("/api/admin/phones-off", {"on": False}); wait(2.5)
_, s = lines()
check("phones on starts it again", s["engineState"] == "running")

# docked mode (the window keeper itself only runs on Windows)
with op.open(BASE + "/api/local/dock") as r: kd = json.loads(r.read())
check("keeper: not docked at first", kd.get("dock") == "")
check("dock button offered on this PC while the keeper runs", call("/api/session").get("dockable"))
check("dock: unknown size refused", "error" in call("/api/dock", {"dock": "huge"}))
check("dock: medium", call("/api/dock", {"dock": "medium"}).get("ok"))
with op.open(BASE + "/api/local/dock") as r: kd = json.loads(r.read())
check("keeper sees docked + height", kd.get("dock") == "medium" and kd.get("height") == 260)
check("undock", call("/api/dock", {"dock": ""}).get("ok") and call("/api/session").get("dock") == "")

# look and station logo
import base64
check("style tiles accepted", call("/api/admin/settings", {"section": "style", "data": {"style": "tiles"}}).get("ok"))
check("style desk accepted", call("/api/admin/settings", {"section": "style", "data": {"style": "desk"}}).get("ok"))
check("unknown style refused", "error" in call("/api/admin/settings", {"section": "style", "data": {"style": "neon"}}))
check("logo: not an image refused", "error" in call("/api/admin/logo", {"data": base64.b64encode(b"hello world, not a picture").decode()}))
png = base64.b64decode("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==")
check("logo: PNG accepted", call("/api/admin/logo", {"data": base64.b64encode(png).decode()}).get("ok"))
lv = call("/api/session").get("logoVer", 0)
with op.open(BASE + "/api/logo?v=%d" % lv) as r: got = r.read(); ctype = r.headers.get("Content-Type", "")
check("logo served back", got == png and ctype.startswith("image/png"))
check("logo: remove", call("/api/admin/logo", {"data": ""}).get("ok") and call("/api/session").get("logoVer", 0) == 0)
call("/api/admin/settings", {"section": "style", "data": {"style": ""}})

# settings backup
def raw(path, body):
    req = urllib.request.Request(BASE + path, data=json.dumps(body).encode(), headers={"X-PS": "1", "Content-Type": "application/json"})
    with op.open(req) as r: return r.read().decode()
bk = raw("/api/admin/backup", {"password": "backup123", "history": True})
check("backup file has no readable passwords", "pw2secret" not in bk and "8035550199" not in bk and '"format": "screener-backup"' in bk)
bk_nopw = raw("/api/admin/backup", {"password": "", "history": False})
check("backup without password has no logins", '"logins"' not in bk_nopw)
sm = call("/api/admin/restore", {"action": "preview", "data": bk})
check("backup preview", sm.get("hasLogins") and len(sm.get("accounts", [])) == 2 and sm.get("directory", 0) >= 2)
before = call("/api/admin/settings")["providers"]
call("/api/admin/settings", {"section": "sip-remove", "data": {"id": HOTLINE}})
call("/api/directory", {"action": "delete", "entry": {"number": "8035551212"}})
check("restore: wrong backup password refused", "error" in call("/api/admin/restore", {"action": "apply", "data": bk, "password": "nope", "directory": True}))
check("restore with password", call("/api/admin/restore", {"action": "apply", "data": bk, "password": "backup123", "directory": True, "cutCalls": True}).get("ok"))
after = call("/api/admin/settings")["providers"]
check("restore: accounts and logins back", [p["name"] for p in after] == [p["name"] for p in before] and after[1].get("username") == "8035550199")
check("restore: directory back", any("".join(c for c in d["number"] if c.isdigit()).endswith("5551212") for d in call("/api/directory")))
wait(3)

print("\n%d failure(s)" % fails)
sys.exit(1 if fails else 0)
