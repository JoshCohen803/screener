//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// On Linux (development and tests only) "the service" is a "Screener console" process.

func hideWindow(c *exec.Cmd) {}

func startDetached(exe string, args ...string) error {
	c := exec.Command(exe, args...)
	c.Dir = filepath.Dir(exe)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return c.Start()
}

func stopScreener(pid int) error {
	if pid <= 0 {
		_ = exec.Command("pkill", "-f", "Screener console").Run()
		time.Sleep(2 * time.Second)
		return nil
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return nil
	}
	_ = p.Signal(syscall.SIGTERM)
	for i := 0; i < 60; i++ {
		if p.Signal(syscall.Signal(0)) != nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	_ = p.Kill()
	return nil
}

func startScreener(installDir string) error {
	exe := filepath.Join(installDir, exeName)
	out, _ := os.OpenFile(filepath.Join(installDir, "app.out"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	c := exec.Command(exe, "console")
	c.Dir = installDir
	c.Stdout, c.Stderr = out, out
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return c.Start()
}

func setInstalledVersion(string) {}

func screenerRunning() bool { return true }
