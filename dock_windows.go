//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Docked mode: the window keeper.
//
// "Screener.exe open" starts the browser window, then stays running in the background as the
// window keeper. Twice a second it asks the Screener service for the dock setting. When docked,
// it registers a Windows "app bar" along the top of the screen (the same thing the taskbar uses),
// so Windows reserves that strip: maximised windows and new windows start below it. The Screener
// window is then moved into the strip and kept on top. Undocking removes the app bar and
// maximises the Screener window again. When the Screener window closes, the keeper removes the
// app bar and exits.

var (
	user32  = windows.NewLazySystemDLL("user32.dll")
	shell32 = windows.NewLazySystemDLL("shell32.dll")

	pRegisterClassExW          = user32.NewProc("RegisterClassExW")
	pCreateWindowExW           = user32.NewProc("CreateWindowExW")
	pDestroyWindow             = user32.NewProc("DestroyWindow")
	pDefWindowProcW            = user32.NewProc("DefWindowProcW")
	pPeekMessageW              = user32.NewProc("PeekMessageW")
	pTranslateMessage          = user32.NewProc("TranslateMessage")
	pDispatchMessageW          = user32.NewProc("DispatchMessageW")
	pMsgWaitForMultipleObjects = user32.NewProc("MsgWaitForMultipleObjects")
	pEnumWindows               = user32.NewProc("EnumWindows")
	pGetWindowThreadProcessId  = user32.NewProc("GetWindowThreadProcessId")
	pGetWindowTextW            = user32.NewProc("GetWindowTextW")
	pIsWindowVisible           = user32.NewProc("IsWindowVisible")
	pIsWindow                  = user32.NewProc("IsWindow")
	pIsIconic                  = user32.NewProc("IsIconic")
	pIsZoomed                  = user32.NewProc("IsZoomed")
	pShowWindow                = user32.NewProc("ShowWindow")
	pSetWindowPos              = user32.NewProc("SetWindowPos")
	pGetWindowRect             = user32.NewProc("GetWindowRect")
	pGetWindow                 = user32.NewProc("GetWindow")
	pGetClassNameW             = user32.NewProc("GetClassNameW")
	pMonitorFromWindow         = user32.NewProc("MonitorFromWindow")
	pGetMonitorInfoW           = user32.NewProc("GetMonitorInfoW")
	pGetDpiForWindow           = user32.NewProc("GetDpiForWindow")
	pSetProcessDpiAwarenessCtx = user32.NewProc("SetProcessDpiAwarenessContext")
	pRegisterWindowMessageW    = user32.NewProc("RegisterWindowMessageW")
	pSHAppBarMessage           = shell32.NewProc("SHAppBarMessage")
)

const (
	abmNew        = 0
	abmRemove     = 1
	abmQueryPos   = 2
	abmSetPos     = 3
	abeTop        = 1
	abnPosChanged = 1

	swRestore  = 9
	swMaximize = 3

	swpNoActivate = 0x0010
	swpNoZOrder   = 0x0004

	wsPopup                 = 0x80000000
	wsVisible               = 0x10000000
	wsExToolWindow          = 0x00000080
	wsExNoActivate          = 0x08000000
	gwOwner                 = 4
	qsAllInput              = 0x04FF
	pmRemove                = 1
	monitorDefaultToPrimary = 2
)

var (
	hwndTopmost   = ^uintptr(0)     // HWND_TOPMOST (-1)
	hwndNoTopmost = ^uintptr(0) - 1 // HWND_NOTOPMOST (-2)
)

type rect struct{ Left, Top, Right, Bottom int32 }

type appBarData struct {
	CbSize           uint32
	HWnd             uintptr
	UCallbackMessage uint32
	UEdge            uint32
	Rc               rect
	LParam           uintptr
}

type monitorInfo struct {
	CbSize    uint32
	RcMonitor rect
	RcWork    rect
	DwFlags   uint32
}

type wndClassEx struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type winMsg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      struct{ X, Y int32 }
	Private uint32
}

type windowKeeper struct {
	pid    uint32
	port   int
	proc   windows.Handle // the browser process, to notice when it ends
	byName bool           // the browser handed the window to another of its processes: find it by title
	win    uintptr        // the Screener browser window
	bar    uintptr        // our app bar window (only while docked)
	cbMsg  uint32
	dock   string
	height int // logical pixels (100% scaling)
	mon    rect
}

var keeperSelf *windowKeeper

// startWindowKeeper runs the keeper from a copy of this program in the user's own folder
// (%LocalAppData%\Screener\ScreenerWindow.exe), so it never locks Screener.exe and updates
// can still replace it.
func startWindowKeeper(pid, port int) {
	self, err := os.Executable()
	if err != nil {
		return
	}
	dir := filepath.Join(os.Getenv("LocalAppData"), "Screener")
	_ = os.MkdirAll(dir, 0o755)
	dst := filepath.Join(dir, "ScreenerWindow.exe")
	if b, err := os.ReadFile(self); err == nil {
		tmp := dst + ".new"
		if os.WriteFile(tmp, b, 0o755) == nil {
			if os.Rename(tmp, dst) != nil {
				os.Remove(tmp) // a keeper is running from the old copy: use that
			}
		}
	}
	if !fileExists(dst) {
		return
	}
	c := exec.Command(dst, "keeper", strconv.Itoa(pid), strconv.Itoa(port))
	c.Dir = dir
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	if c.Start() == nil {
		_ = c.Process.Release()
	}
}

func runWindowKeeper(pid, port int) {
	// Only one keeper per signed-in user. A second "open" just opens another window.
	name, _ := windows.UTF16PtrFromString(`Local\ScreenerWindowKeeper`)
	mx, err := windows.CreateMutex(nil, false, name)
	if err != nil {
		if mx != 0 {
			windows.CloseHandle(mx)
		}
		return
	}
	defer windows.CloseHandle(mx)

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if pSetProcessDpiAwarenessCtx.Find() == nil {
		pSetProcessDpiAwarenessCtx.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4)
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	k := &windowKeeper{pid: uint32(pid), port: port, proc: h}
	keeperSelf = k
	cb, _ := windows.UTF16PtrFromString("ScreenerAppBarMessage")
	m, _, _ := pRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(cb)))
	k.cbMsg = uint32(m)
	k.loop()
}

func (k *windowKeeper) loop() {
	defer k.undock(false)
	started := time.Now()
	lost := started
	nextPoll := time.Time{}
	for {
		// Pump our window messages for up to 250 ms.
		pMsgWaitForMultipleObjects.Call(0, 0, 0, 250, qsAllInput)
		var m winMsg
		for {
			r, _, _ := pPeekMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, pmRemove)
			if r == 0 {
				break
			}
			pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
		if time.Now().Before(nextPoll) {
			continue
		}
		nextPoll = time.Now().Add(500 * time.Millisecond)

		// The browser process we started has ended. Sometimes the browser passes the window to
		// another of its own processes and exits, so look for the Screener window by its title
		// from then on, and stop only once no Screener window is left.
		if !k.byName {
			if ev, _ := windows.WaitForSingleObject(k.proc, 0); ev == windows.WAIT_OBJECT_0 {
				k.byName, k.win, lost = true, 0, time.Now()
			}
		}
		if k.win == 0 || !isWindow(k.win) {
			if k.byName {
				k.win = findWindowByTitle(appTitle)
			} else {
				k.win = findMainWindow(k.pid)
			}
			if k.win == 0 {
				if k.bar != 0 {
					k.undock(false)
				}
				if k.byName && time.Since(lost) > 15*time.Second {
					return // the Screener window has closed
				}
				if time.Since(started) > 2*time.Minute {
					return // never found a window
				}
				continue
			}
			lost = time.Now()
		}
		var st struct {
			Dock   string `json:"dock"`
			Height int    `json:"height"`
		}
		if localCall(k.port, "GET", "/api/local/dock", nil, &st) != nil {
			continue // service busy or restarting: keep things as they are
		}
		switch {
		case st.Dock == "" && k.bar != 0:
			k.undock(true)
		case st.Dock != "" && k.bar == 0:
			k.dock, k.height = st.Dock, st.Height
			k.dockNow()
		case st.Dock != "" && st.Dock != k.dock:
			k.dock, k.height = st.Dock, st.Height
			k.place()
		case k.bar != 0:
			k.keepInPlace()
		}
	}
}

func isWindow(h uintptr) bool { r, _, _ := pIsWindow.Call(h); return r != 0 }

// findMainWindow finds the browser's visible top-level app window.
// (One callback for the whole run: Windows callbacks made with NewCallback are never freed.)
var (
	findPID   uint32
	findTitle string
	findBest  int32
	findHit   uintptr
	findCB    uintptr
)

func findEach(h uintptr, _ uintptr) uintptr {
	var p uint32
	pGetWindowThreadProcessId.Call(h, uintptr(unsafe.Pointer(&p)))
	if findTitle != "" {
		t := make([]uint16, 128)
		n, _, _ := pGetWindowTextW.Call(h, uintptr(unsafe.Pointer(&t[0])), 128)
		if windows.UTF16ToString(t[:n]) != findTitle {
			return 1
		}
	} else if p != findPID {
		return 1
	}
	if v, _, _ := pIsWindowVisible.Call(h); v == 0 {
		return 1
	}
	if o, _, _ := pGetWindow.Call(h, gwOwner); o != 0 {
		return 1 // a popup or dialog, not the main window
	}
	buf := make([]uint16, 64)
	pGetClassNameW.Call(h, uintptr(unsafe.Pointer(&buf[0])), 64)
	if windows.UTF16ToString(buf) != "Chrome_WidgetWin_1" {
		return 1
	}
	var r rect
	pGetWindowRect.Call(h, uintptr(unsafe.Pointer(&r)))
	if a := (r.Right - r.Left) * (r.Bottom - r.Top); a > findBest {
		findBest, findHit = a, h
	}
	return 1
}

func findMainWindow(pid uint32) uintptr {
	if findCB == 0 {
		findCB = syscall.NewCallback(findEach)
	}
	findPID, findTitle, findBest, findHit = pid, "", 0, 0
	pEnumWindows.Call(findCB, 0)
	return findHit
}

// findWindowByTitle finds the largest visible browser app window with exactly this title.
func findWindowByTitle(title string) uintptr {
	if findCB == 0 {
		findCB = syscall.NewCallback(findEach)
	}
	findPID, findTitle, findBest, findHit = 0, title, 0, 0
	pEnumWindows.Call(findCB, 0)
	findTitle = ""
	return findHit
}

func barWndProc(h, msg, wp, lp uintptr) uintptr {
	if k := keeperSelf; k != nil && uint32(msg) == k.cbMsg && wp == abnPosChanged && k.bar != 0 {
		k.place()
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(h, msg, wp, lp)
	return r
}

var (
	barClassDone bool
	barProc      uintptr
)

func (k *windowKeeper) dockNow() {
	cls, _ := windows.UTF16PtrFromString("ScreenerDockBar")
	if !barClassDone {
		barProc = syscall.NewCallback(barWndProc)
		wc := wndClassEx{LpfnWndProc: barProc, LpszClassName: cls, HbrBackground: 6} // COLOR_WINDOWFRAME+1
		wc.CbSize = uint32(unsafe.Sizeof(wc))
		if r, _, _ := pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
			return
		}
		barClassDone = true
	}
	title, _ := windows.UTF16PtrFromString("Screener dock")
	bar, _, _ := pCreateWindowExW.Call(wsExToolWindow|wsExNoActivate, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(title)),
		wsPopup|wsVisible, 0, 0, 1, 1, 0, 0, 0, 0)
	if bar == 0 {
		return
	}
	abd := appBarData{HWnd: bar, UCallbackMessage: k.cbMsg}
	abd.CbSize = uint32(unsafe.Sizeof(abd))
	if r, _, _ := pSHAppBarMessage.Call(abmNew, uintptr(unsafe.Pointer(&abd))); r == 0 {
		pDestroyWindow.Call(bar)
		return
	}
	k.bar = bar
	// Dock on the screen the Screener window is on now.
	mon, _, _ := pMonitorFromWindow.Call(k.win, monitorDefaultToPrimary)
	mi := monitorInfo{}
	mi.CbSize = uint32(unsafe.Sizeof(mi))
	pGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi)))
	k.mon = mi.RcMonitor
	k.place()
}

func (k *windowKeeper) pixels() int32 {
	dpi := uintptr(96)
	if pGetDpiForWindow.Find() == nil {
		if d, _, _ := pGetDpiForWindow.Call(k.win); d != 0 {
			dpi = d
		}
	}
	h := k.height
	if h <= 0 {
		h = 260
	}
	return int32(h * int(dpi) / 96)
}

// place reserves the strip and moves the Screener window into it.
func (k *windowKeeper) place() {
	if k.bar == 0 {
		return
	}
	h := k.pixels()
	abd := appBarData{HWnd: k.bar, UEdge: abeTop, Rc: rect{k.mon.Left, k.mon.Top, k.mon.Right, k.mon.Top + h}}
	abd.CbSize = uint32(unsafe.Sizeof(abd))
	pSHAppBarMessage.Call(abmQueryPos, uintptr(unsafe.Pointer(&abd)))
	abd.Rc.Bottom = abd.Rc.Top + h
	pSHAppBarMessage.Call(abmSetPos, uintptr(unsafe.Pointer(&abd)))
	r := abd.Rc
	pSetWindowPos.Call(k.bar, 0, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), swpNoActivate|swpNoZOrder)
	k.moveWindow(r)
}

func (k *windowKeeper) target() rect {
	var r rect
	pGetWindowRect.Call(k.bar, uintptr(unsafe.Pointer(&r)))
	return r
}

func (k *windowKeeper) moveWindow(r rect) {
	if z, _, _ := pIsZoomed.Call(k.win); z != 0 {
		pShowWindow.Call(k.win, swRestore)
	}
	pSetWindowPos.Call(k.win, hwndTopmost, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), swpNoActivate)
}

// keepInPlace puts the window back if it was moved or maximised. A minimised window is left alone.
func (k *windowKeeper) keepInPlace() {
	if i, _, _ := pIsIconic.Call(k.win); i != 0 {
		return
	}
	var cur rect
	pGetWindowRect.Call(k.win, uintptr(unsafe.Pointer(&cur)))
	if t := k.target(); cur != t {
		k.moveWindow(t)
	}
}

// undock removes the app bar. With restore, the Screener window is maximised again.
func (k *windowKeeper) undock(restore bool) {
	if k.bar != 0 {
		abd := appBarData{HWnd: k.bar}
		abd.CbSize = uint32(unsafe.Sizeof(abd))
		pSHAppBarMessage.Call(abmRemove, uintptr(unsafe.Pointer(&abd)))
		pDestroyWindow.Call(k.bar)
		k.bar = 0
	}
	k.dock = ""
	if restore && k.win != 0 && isWindow(k.win) {
		pSetWindowPos.Call(k.win, hwndNoTopmost, 0, 0, 0, 0, swpNoActivate|0x0001|0x0002) // SWP_NOSIZE|SWP_NOMOVE
		pShowWindow.Call(k.win, swMaximize)
	}
}
