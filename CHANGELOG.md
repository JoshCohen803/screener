# Changelog

What's different in each version of Screener, newest first.
Installers and update packages are on the [Releases](../../releases) page.

## 0.3.6 (2026-12-19)

**Changed**
- **Docked mode is much smaller.** Small is one thin row: the toolbar buttons (icons only), the
  lines, then the clock and the dock and power buttons. Medium adds a second row so the lines
  have room for the caller's name, and Large gives the lines more height.
- **No title bar while docked, and always on top.** The window's minimise and close buttons are
  hidden while it's docked, and it always stays on top. If it gets minimised anyway, it comes
  straight back. To close Screener, undock it first with the arrow.

**Fixed**
- **The dock arrow always shows on the Screener PC.** Before, the arrow at the top right was
  hidden unless the window had been opened from the Screener desktop shortcut, with no
  explanation. Now it always shows there. If docking can't work in that window, the arrow is
  dimmed, and clicking it says how to fix it: close every Screener window, then open Screener
  from the desktop shortcut.
- Docking keeps working even when the browser hands the Screener window to another of its own
  processes when it opens.

**Faster**
- **Screens are lighter.** Screener only sends and redraws what changed, so it uses less of the
  PC's power, most of all with several screens open.

## 0.3.5 (2026-12-19)

**Fixed**
- **Failed outgoing calls now say why.** Before, when the SIP provider turned down an outgoing
  call, the line just went back to empty with no message. Now a red message explains what
  happened in plain words (busy, number not found, the SIP provider refused the call, the login
  wasn't accepted, and so on), with the SIP provider's own answer at the end, such as
  "(SIP 403 Forbidden)". The message stays until you close it. The line shows "Call failed" and
  the number for 10 minutes, and Call Details for that line shows the full reason. The call log
  records it as "call failed" with the SIP code.

## 0.3.4 (2026-11-28)

**New**
- **Docked mode.** A small arrow button at the top right (next to the power button) docks the
  Screener window to the top of the screen. Windows then keeps that strip for Screener, the
  same way it keeps space for the taskbar: maximised windows and new windows open below it, and
  Screener stays on top. Pick Small, Medium or Large. While docked, Screener shows a compact
  view: the toolbar and a strip of lines. Click the arrow again to change the size or undock.
  The button only shows on the Screener PC itself, in the window opened from the Screener
  shortcut. Docking is remembered, so the window docks again next time it's opened.

**Changed**
- The Screener shortcut now opens the window with its own browser profile, so you'll need to
  sign in once more after updating.

## 0.3.3 (2026-11-28)

**New**
- **Desk look.** A fourth look in Tools > Admin > *Look and accent colour*. Dark grey, with the
  lines in two columns of wide bars (1-6 down the left, 7-12 down the right). Each line shows the
  caller's name, location and point, with the timer and number on the right. The devices sit
  along the bottom with *Hold* and *Drop* buttons under each one. On the right: Call Details,
  Call Log and Saved Callers as tabs, a big clock, and the chat underneath. Line colours keep
  their meaning (green on Device 1, blue on the Handset, yellow on hold, red ringing).
  Picking Desk arranges the panels for it on that computer; going back to another look puts
  your old arrangement back.

## 0.3.2 (2026-11-28)

**New**
- **Tiles look.** A completely different layout, not just different colours. The buttons move
  to a dark rail down the left side, the clock gets big at the top, and each line becomes a
  large square tile (number top left, caller details top right, line name in big letters,
  Handset and Device 1 buttons along the bottom). Bold black outlines and square corners; held
  and closed lines are striped so they stand out. Pick it in Tools > Admin > *Look and accent
  colour*, alongside Classic and Studio. Works with any accent colour.
- **Station logo.** Tools > Admin > *Station logo* lets you upload your station's logo. It shows
  at the top right of every screen and on the sign-in page. Best size: a PNG with a transparent
  background, about 400 x 120 pixels (it's shown about 40 pixels tall). PNG, JPG or WebP up to
  1 MB. *Remove* takes it off again.

**Changed**
- **Lines button in the toolbar.** Opening and closing lines moved from the buttons above the
  lines to a *Lines* button in the top toolbar. Its menu has *Open all lines*, *Close all lines*
  and a tick box for each SIP account (ticked = open). A red badge on the button shows how many
  lines are closed. Right-click a line to close just that one, as before.

## 0.3.1 (2026-11-28)

**New**
- **Open or close a whole SIP account.** Above the lines there's a button for each account
  (for example *Callers, lines 1-4*). Click it to close or open all of that account's lines at
  once. New callers to a closed account get a busy signal, and calls already on the lines aren't
  touched. Right-click a line for the same choice, or to close just that one line.
- **Studio look.** Tools > Admin > *Look and accent colour* lets you pick between Classic (as
  before) and Studio, a dark console look where lines have a coloured edge instead of a solid
  colour. Applies to every screen, and works with any accent colour.

**Removed**
- *Test calls* in the Admin menu. The *Line test* (the beep check of hold and Device 1) stays.

## 0.3.0 (2026-11-28)

**New: everyone signs in**
- **Login screen.** Nothing shows until someone signs in with their username and password.
- **Built-in admin login.** The username is *admin* and the password is your existing Admin
  password. On a fresh install, the first screen on the Screener PC asks you to choose it.
- **Users** (Tools > Admin > Users). Add people with a username, password and role, change their
  role, set a new password when someone forgets theirs, or remove them. Changing or removing a
  login signs that person out on every screen. Passwords are stored scrambled, never readable.
- **Roles.**
  - *Screener*: lines, call details, chat, Call Log and Saved Callers. Can also put callers on
    Device 1 (you can turn that off in Users).
  - *Host*: everything a Screener can do, plus turning the phones off or restarting them.
  - *Admin*: everything, including Admin settings, with no separate unlock.
- **Your name in chat** is your username. Click your name at the top right to change your
  password or sign out.
- **Screens stay signed in**, even through Screener restarts and updates, until someone signs out.

**Removed**
- The shared Host and Screener passwords and the *Enable Admin* unlock.

## 0.2.5 (2026-11-28)

**New**
- **Accent colour** (Tools > Admin > Accent colour). Pick a colour on the colour wheel, click a
  swatch or type a colour code. Buttons, tabs, highlights and the toolbar change on every screen.
  *Standard blue* puts it back. Line colours (ringing, on air, hold) never change.

**Changed**
- **Device buttons show on every line.** Before, they only appeared while a line had a call.
  On an empty line they're greyed out. When a call is there, click the headset or board icon to
  send it to the Handset or Device 1.

## 0.2.4 (2026-11-28)

**Install this one with Screener-Setup-0.2.4.exe** (not from Admin > Updates). After that,
updates from inside Screener work.

**New**
- **Callers save themselves.** When a call ends and you typed a name in Call Details, Screener
  saves the name, location and point to that number. Next time that number calls, it fills in.
  A caller's flag and block are kept. Turn it off in Tools > Admin > General settings > Screener.
- **Saved Callers.** The Directory tab is now called Saved Callers. In Call Details,
  *Save caller* is the main button (it reads *Update saved caller* for someone already saved),
  and *Flag / block* opens the full entry.

**Fixed**
- **In-app updates rolled back on Windows** even though the new version had started fine. The
  check that the new version is up couldn't reach it on this PC. It now also tries the other
  local address and asks Windows whether the service is running. The old version runs this
  check, which is why 0.2.4 has to be installed with the installer once.

## 0.2.3 (2026-11-28)

**New**
- **Save caller.** In Call Details, type the caller's name, location and a note, then click
  *Save caller*. Next time that number calls, the line shows their name and place right away,
  plus how many times they've called ("3rd call").
- **Device buttons on each line.** Click the headset or board icon on a line to send that caller
  straight to the Handset or Device 1. Clicking the device they're already on puts them on hold.
  Turn the buttons off in Tools if you don't want them.
- **Silent auto-restart.** If the phone engine stops answering, Screener restarts it within about
  a minute. If a SIP account stays signed out for 3 minutes, Screener asks it to sign in again
  (calls aren't touched). No sounds: a note appears on screen and in the status window
  (click the SIP chip).
- **Settings backup** (Admin > Settings backup). Download one file with all settings, SIP accounts
  and the directory (and the call history if you tick it). Add a backup password to include the
  SIP logins. Restoring keeps this PC's Admin, Host and Screener passwords.
- **Go back button** at the top of Admin > Updates: one click back to the version you had before
  the last update, with no download.

## 0.2.2 (2026-11-27)

**New**
- **In-app updates** (Admin > Updates). *Check for updates* lists the versions on GitHub with their
  notes. Install a newer one, or go back to an older one. Settings, SIP accounts, call history,
  directory and logs are kept.
- Screener only contacts GitHub when you click *Check* or *Install*, never in the background.
- Before switching, each update is checked (download checksum, every file, and a test start of the
  new version). If the new version doesn't start, Screener puts the old one back by itself.

**Note:** install 0.2.2 with its installer (0.2.1 has no updater). After that, use Admin > Updates.

## 0.2.1 (2026-11-26)

**New**
- **Line test** (Admin > Line test): rings a test call and checks, in about 20 seconds, that a
  caller hears program on hold, hears the mix-minus on Device 1, and doesn't hear themselves.
- **Power button** (top right): Reconnect (calls stay up), Restart phone system, Phones off.
  Host or Admin can use it.
- **Several callers on Device 1 at once**, with no warning. Drop call on Device 1 drops all of them.
- **Next order:** right-click a waiting line > *Add to Next*. Lines show NEXT 1, NEXT 2. The *Next*
  button sends NEXT 1 to Device 1. A Tools option decides whether the caller already on Device 1
  stays on or goes to hold.
- **Caller flags and block list:** Regular, Prize winner, Alert, Banned, plus *Block* (blocked
  numbers get a busy signal). A returning caller's line shows the flag, name, place and call count.
- **Call Log tab** (filter, Call back) and **Directory tab** (Dial, Edit). Both are plain text files
  in `C:\ProgramData\Screener` (`call-history.txt`, `directory.txt`) that open in Notepad or Excel.

**Changed**
- Call Details shows Name and Location first.

## 0.2.0 (2026-11-26)

**Changed**
- Renamed to **Screener**, with no station names, logos or settings built in, and no instruction
  text. *Phones on / Phones off* replaces the old switch.
- SIP accounts start empty: add each account by name and number of lines, then enter its login.
- **SIP logins are encrypted** in the settings file (Windows DPAPI) and removed from the phone
  engine's files once it has started. The log download contains only `.log` files.
- Audio settings use drop-down lists of the sound channels.
- The installer removes the earlier test build ("Point Screener") completely, including its
  settings, because those held passwords in plain text.

**New**
- Open or close a line (right-click it).
- Host, Screener and Admin logins (Admin > Logins).
- Chat panel, dockable like the other panels.
- **Test calls** (Admin > Test calls): ring fake callers on any account to practise or stress test.
  Each one records what it hears, so you can play back the hold audio, Device 1 and the handset.

## 0.1.1 (2026-11-25)

**Fixed**
- The phone engine didn't start on some PCs (error 0xc0000139): the wrong (ARM64) Microsoft
  runtime files were bundled. The build now checks that every engine file is 64-bit and complete.
- The log download no longer includes the engine settings file.

## 0.1.0 (2026-11-25)

First test build ("Point Screener"): lines, Handset and Device 1, hold with program audio,
make call, drop call, call details, call logging, and switching between it and Phonebox.
