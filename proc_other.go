//go:build !windows

package main

import (
	"os"
	"os/exec"
	"syscall"
)

// On Linux/macOS (development only) a "FreeSwitchConsole.exe" may be a script that runs a test engine.
func startEngineProcess(exe string, p Paths) (*exec.Cmd, error) {
	for _, d := range []string{p.EngineConf, p.EngineLogs, p.EngineDB} {
		_ = os.MkdirAll(d, 0o755)
	}
	cmd := exec.Command(exe, "-nonat", "-nonatmap", "-nc", "-conf", p.EngineConf, "-log", p.EngineLogs, "-db", p.EngineDB)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}

func killProcess(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Process.Kill()
	}
}
