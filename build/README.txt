Screener
========

Call screener. Runs on this PC as a Windows service named "Screener".

Shortcuts (desktop and Start menu)
  Screener ................... opens the screen in its own window
  Screener - Phones on ....... starts Screener's phone system
                               (close any other phone software using the same accounts first)
  Screener - Phones off ...... stops Screener's phone system, so other phone software can take the lines
  Uninstall Screener (everything) ... removes everything Screener added

The screen
  On this PC: http://localhost:8080
  From another computer on the same network: http://<this PC's address>:8080

Where things are
  Program and phone engine:  C:\Program Files\Screener
  Settings (admins only):    C:\ProgramData\Screener\settings.json  (SIP logins are encrypted)
  Settings backups:          C:\ProgramData\Screener\backups
  Test call recordings:      C:\ProgramData\Screener\test-recordings (last 40 kept)
  Log files (kept 90 days):  C:\ProgramData\Screener\logs
  Phone engine log:          C:\ProgramData\Screener\logs\engine

Outside connections
  Only SIP sign-in, calls and call audio with your SIP provider (plus the DNS lookup for its
  server). No usage reporting and no automatic updates. Updates come as a new installer.

Phone engine
  FreeSWITCH 1.10.12 (official Windows build from files.freeswitch.org), only the parts
  Screener needs. FreeSWITCH is open source under the Mozilla Public License 1.1;
  see licenses\FreeSWITCH-LICENSE.txt. Source: https://github.com/signalwire/freeswitch
