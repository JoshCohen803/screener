//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

const serviceName = "Screener"

var (
	jobOnce   sync.Once
	jobHandle windows.Handle
)

// The engine runs in a Windows "job" so it always ends when Screener ends (no stray engine holding port 5060).
func engineJob() windows.Handle {
	jobOnce.Do(func() {
		h, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			return
		}
		info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		if _, err := windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
			windows.CloseHandle(h)
			return
		}
		jobHandle = h
	})
	return jobHandle
}

func startEngineProcess(exe string, p Paths) (*exec.Cmd, error) {
	for _, d := range []string{p.EngineConf, p.EngineLogs, p.EngineDB} {
		_ = os.MkdirAll(d, 0o755)
	}
	killStrayEngines(exe)
	cmd := exec.Command(exe, "-nonat", "-nonatmap", "-nc", "-conf", p.EngineConf, "-log", p.EngineLogs, "-db", p.EngineDB)
	cmd.Dir = filepath.Dir(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW | windows.HIGH_PRIORITY_CLASS,
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	if job := engineJob(); job != 0 {
		if ph, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid)); err == nil {
			_ = windows.AssignProcessToJobObject(job, ph)
			windows.CloseHandle(ph)
		}
	}
	return cmd, nil
}

func killProcess(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// killStrayEngines ends an engine left over from a crash. Only our own copy (same path) is touched.
func killStrayEngines(exe string) {
	for _, p := range listProcesses() {
		if strings.EqualFold(p.path, exe) {
			if h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, p.pid); err == nil {
				_ = windows.TerminateProcess(h, 1)
				windows.CloseHandle(h)
			}
		}
	}
}

type procInfo struct {
	pid  uint32
	name string
	path string
}

func listProcesses() []procInfo {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var out []procInfo
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		pi := procInfo{pid: pe.ProcessID, name: windows.UTF16ToString(pe.ExeFile[:])}
		if h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pe.ProcessID); err == nil {
			buf := make([]uint16, windows.MAX_PATH*2)
			n := uint32(len(buf))
			if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) == nil {
				pi.path = windows.UTF16ToString(buf[:n])
			}
			windows.CloseHandle(h)
		}
		out = append(out, pi)
	}
	return out
}

// ensureFirewall opens the screen's port to the local network only.
func ensureFirewall(port int, p Paths, lg *Logger) {
	run := func(args ...string) error {
		c := exec.Command("netsh", args...)
		c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
		out, err := c.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	_ = run("advfirewall", "firewall", "delete", "rule", "name=Screener screen")
	if err := run("advfirewall", "firewall", "add", "rule", "name=Screener screen", "dir=in", "action=allow",
		"protocol=TCP", fmt.Sprintf("localport=%d", port), "remoteip=localsubnet", "profile=any"); err != nil {
		lg.Error("Could not add the Windows Firewall rule for the screen (port %d): %v", port, err)
	} else {
		lg.System("Windows Firewall: screen port %d open to the local network only", port)
	}
}

// ---------- Windows service ----------

type svcHandler struct{}

func (svcHandler) Execute(args []string, req <-chan svc.ChangeRequest, st chan<- svc.Status) (bool, uint32) {
	st <- svc.Status{State: svc.StartPending}
	app, err := NewApp(false)
	if err != nil {
		return true, 1
	}
	go app.Run()
	st <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for c := range req {
		switch c.Cmd {
		case svc.Interrogate:
			st <- c.CurrentStatus
		case svc.Stop, svc.Shutdown:
			st <- svc.Status{State: svc.StopPending, WaitHint: 30000}
			app.Stop()
			return false, 0
		}
	}
	return false, 0
}

func runService() error {
	isSvc, err := svc.IsWindowsService()
	if err != nil {
		return err
	}
	if !isSvc {
		return fmt.Errorf("run this from the Windows service manager")
	}
	return svc.Run(serviceName, svcHandler{})
}

// ---------- desktop helpers ----------

func messageBox(text, title string, flags uint32) int32 {
	t, _ := windows.UTF16PtrFromString(text)
	c, _ := windows.UTF16PtrFromString(title)
	r, _ := windows.MessageBox(0, t, c, flags|windows.MB_SETFOREGROUND|windows.MB_TOPMOST)
	return r
}

const (
	mbOK       = windows.MB_OK
	mbYesNo    = windows.MB_YESNO
	mbIconInfo = windows.MB_ICONINFORMATION
	mbIconWarn = windows.MB_ICONWARNING
	mbIconErr  = windows.MB_ICONERROR
	idYes      = 6
)

func launch(path string, args ...string) error {
	c := exec.Command(path, args...)
	c.Dir = filepath.Dir(path)
	return c.Start()
}

// openURLWindow opens the screen as an app window (no address bar). Edge or Chrome gets its own
// profile folder so the window belongs to a browser process of its own; the window keeper
// (docked mode) uses that process to find the window. Returns that process id, or 0.
func openURLWindow(url string) int {
	profile := filepath.Join(os.Getenv("LocalAppData"), "Screener", "Browser")
	_ = os.MkdirAll(profile, 0o755)
	cands := []string{
		filepath.Join(os.Getenv("ProgramFiles(x86)"), `Microsoft\Edge\Application\msedge.exe`),
		filepath.Join(os.Getenv("ProgramFiles"), `Microsoft\Edge\Application\msedge.exe`),
		filepath.Join(os.Getenv("ProgramFiles"), `Google\Chrome\Application\chrome.exe`),
		filepath.Join(os.Getenv("ProgramFiles(x86)"), `Google\Chrome\Application\chrome.exe`),
		filepath.Join(os.Getenv("LocalAppData"), `Google\Chrome\Application\chrome.exe`),
	}
	for _, b := range cands {
		if fileExists(b) {
			c := exec.Command(b, "--app="+url, "--start-maximized", "--user-data-dir="+profile,
				"--no-first-run", "--no-default-browser-check")
			c.Dir = filepath.Dir(b)
			if c.Start() == nil {
				pid := c.Process.Pid
				_ = c.Process.Release()
				return pid
			}
		}
	}
	_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	return 0
}
