package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const appTitle = "Screener"

func main() {
	cmd := "console"
	if len(os.Args) > 1 {
		cmd = strings.ToLower(strings.TrimLeft(os.Args[1], "-/"))
	}
	switch cmd {
	case "service":
		if err := runService(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "console":
		app, err := NewApp(true)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		go app.Run()
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		<-sig
		app.Stop()
	case "open":
		openScreen()
	case "keeper":
		// ScreenerWindow.exe keeper <browser pid> <screen port>
		if len(os.Args) == 4 {
			pid, _ := strconv.Atoi(os.Args[2])
			port, _ := strconv.Atoi(os.Args[3])
			runWindowKeeper(pid, port)
		}
	case "phones-off":
		phonesOff()
	case "phones-on":
		phonesOn()
	case "version":
		fmt.Println(appTitle, Version)
	case "apply-update":
		// Screener.exe apply-update <install dir> <package dir> <service pid> <screen port>
		if len(os.Args) == 6 {
			pid, _ := strconv.Atoi(os.Args[4])
			port, _ := strconv.Atoi(os.Args[5])
			applyUpdate(os.Args[2], os.Args[3], pid, port)
		}
	default:
		fmt.Println("usage: Screener [service|console|open|phones-off|phones-on|version]")
	}
}

// ---------- helpers used by the desktop shortcuts (run as the signed-in user) ----------

type publicInfo struct {
	Port int `json:"port"`
}

func readPublic() publicInfo {
	pi := publicInfo{Port: 8080}
	b, err := os.ReadFile(filepath.Join(DefaultPaths().DataDir, "public", "info.json"))
	if err == nil {
		_ = json.Unmarshal(b, &pi)
	}
	if pi.Port == 0 {
		pi.Port = 8080
	}
	return pi
}

type localStatus struct {
	EngineState  string `json:"engineState"`
	EngineDetail string `json:"engineDetail"`
	PhonesOff    bool   `json:"phonesOff"`
	ActiveCalls  int    `json:"activeCalls"`
}

// localHosts are tried in order: another program on this PC may own 127.0.0.1 on the same port
// (Windows then sends IPv4 there), while Screener still answers on ::1.
var localHosts = []string{"127.0.0.1", "[::1]"}

func localCall(port int, method, path string, body any, out any) error {
	var err error
	for _, h := range localHosts {
		if err = localCallHost(h, port, method, path, body, out); err == nil {
			return nil
		}
	}
	return err
}

func localCallHost(host string, port int, method, path string, body any, out any) error {
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, fmt.Sprintf("http://%s:%d%s", host, port, path), rd)
	req.Header.Set("X-PS", "1")
	req.Header.Set("Content-Type", "application/json")
	c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Proxy: nil}}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func waitFor(port int, d time.Duration, ok func(localStatus) bool) (localStatus, bool) {
	deadline := time.Now().Add(d)
	var st localStatus
	for time.Now().Before(deadline) {
		if localCall(port, "GET", "/api/local/status", nil, &st) == nil && ok(st) {
			return st, true
		}
		time.Sleep(500 * time.Millisecond)
	}
	return st, false
}

func openScreen() {
	pi := readPublic()
	pid := openURLWindow(fmt.Sprintf("http://localhost:%d/", pi.Port))
	if pid != 0 {
		startWindowKeeper(pid, pi.Port) // docked mode
	}
}

func notRunningMsg() {
	messageBox("The Screener service isn't answering.\n\nRestart the PC, or open Windows \"Services\" and start \"Screener\".",
		appTitle, mbOK|mbIconErr)
}

// phonesOff stops the phone engine so the SIP ports are free (for example for other phone software).
func phonesOff() {
	pi := readPublic()
	var st localStatus
	if err := localCall(pi.Port, "GET", "/api/local/status", nil, &st); err != nil {
		messageBox("Screener isn't running, so its phones are already off.", appTitle, mbOK|mbIconInfo)
		return
	}
	if st.PhonesOff {
		messageBox("Screener's phones are already off.", appTitle, mbOK|mbIconInfo)
		return
	}
	msg := "Turn Screener's phones off?"
	if st.ActiveCalls > 0 {
		msg = fmt.Sprintf("Turn Screener's phones off?\n\n%d call(s) on the lines right now will be CUT OFF.", st.ActiveCalls)
	}
	if messageBox(msg, appTitle, mbYesNo|mbIconWarn) != idYes {
		return
	}
	if err := localCall(pi.Port, "POST", "/api/local/phones-off", map[string]bool{"on": true}, nil); err != nil {
		notRunningMsg()
		return
	}
	if _, ok := waitFor(pi.Port, 25*time.Second, func(s localStatus) bool { return s.EngineState == "stopped" }); !ok {
		messageBox("The phones are taking longer than usual to turn off. Wait a few seconds before starting other phone software.", appTitle, mbOK|mbIconWarn)
		return
	}
	time.Sleep(1500 * time.Millisecond) // let Windows release the SIP ports
	messageBox("Screener's phones are off.", appTitle, mbOK|mbIconInfo)
}

func phonesOn() {
	pi := readPublic()
	if err := localCall(pi.Port, "POST", "/api/local/phones-off", map[string]bool{"on": false}, nil); err != nil {
		notRunningMsg()
		return
	}
	st, ok := waitFor(pi.Port, 30*time.Second, func(s localStatus) bool { return s.EngineState == "running" })
	if !ok && st.EngineDetail != "" {
		messageBox("The phones haven't started yet:\n\n"+st.EngineDetail, appTitle, mbOK|mbIconWarn)
	}
	openScreen()
}
