//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

func hideWindow(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

// startDetached starts a process that keeps running after the service stops.
func startDetached(exe string, args ...string) error {
	c := exec.Command(exe, args...)
	c.Dir = filepath.Dir(exe)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true,
		CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_BREAKAWAY_FROM_JOB}
	if err := c.Start(); err != nil {
		// Breaking away from a job isn't always allowed; try without it.
		c = exec.Command(exe, args...)
		c.Dir = filepath.Dir(exe)
		c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP}
		return c.Start()
	}
	return nil
}

func withService(f func(*mgr.Service) error) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName)
	if err != nil {
		return err
	}
	defer s.Close()
	return f(s)
}

// stopScreener stops the Screener service and waits until it (and the phone engine) have stopped.
func stopScreener(int) error {
	err := withService(func(s *mgr.Service) error {
		st, err := s.Query()
		if err != nil {
			return err
		}
		if st.State != svc.Stopped {
			if _, err := s.Control(svc.Stop); err != nil {
				return err
			}
		}
		for i := 0; i < 90; i++ {
			if st, err = s.Query(); err == nil && st.State == svc.Stopped {
				return nil
			}
			time.Sleep(time.Second)
		}
		return fmt.Errorf("the service didn't stop within 90 seconds")
	})
	if err != nil {
		return err
	}
	// Make sure the phone engine is gone so its files can be replaced.
	c := exec.Command("taskkill", "/F", "/IM", "FreeSwitchConsole.exe")
	hideWindow(c)
	_ = c.Run()
	time.Sleep(time.Second)
	return nil
}

// screenerRunning reports whether the Windows service says it is running.
func screenerRunning() bool {
	return withService(func(s *mgr.Service) error {
		st, err := s.Query()
		if err != nil {
			return err
		}
		if st.State != svc.Running {
			return fmt.Errorf("state %d", st.State)
		}
		return nil
	}) == nil
}

func startScreener(string) error {
	return withService(func(s *mgr.Service) error { return s.Start() })
}

// setInstalledVersion keeps the version shown in Windows "Installed apps" right.
func setInstalledVersion(v string) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `Software\Microsoft\Windows\CurrentVersion\Uninstall\Screener`, registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return
	}
	defer k.Close()
	_ = k.SetStringValue("DisplayVersion", v)
}
