//go:build !windows

package main

import (
	"fmt"
	"os/exec"
)

func ensureFirewall(port int, p Paths, lg *Logger) {}

func runService() error { return fmt.Errorf("the service only runs on Windows") }

const (
	mbOK       = 0
	mbYesNo    = 4
	mbIconInfo = 0x40
	mbIconWarn = 0x30
	mbIconErr  = 0x10
	idYes      = 6
)

func messageBox(text, title string, flags uint32) int32 {
	fmt.Printf("[%s] %s\n", title, text)
	return idYes
}

func launch(path string, args ...string) error { return exec.Command(path, args...).Start() }

func openURLWindow(url string) int { fmt.Println("Open", url); return 0 }

func runWindowKeeper(pid, port int) {}

func startWindowKeeper(pid, port int) {}
