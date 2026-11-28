package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"testing"
	"time"
)

// Another program owns 127.0.0.1 on the screen's port; Screener answers on ::1 only.
func TestWaitVersionOtherAppOnIPv4(t *testing.T) {
	ln6, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Skip("no IPv6 loopback here")
	}
	port := ln6.Addr().(*net.TCPAddr).Port
	ln4, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Skip("can't take the same IPv4 port")
	}
	go http.Serve(ln4, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }))
	go http.Serve(ln6, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"version":"9.9.9"}`)
	}))
	lg := NewLogger(t.TempDir(), false)
	if !waitVersion(lg, port, "9.9.9", 5*time.Second) {
		t.Fatal("didn't see the version on ::1")
	}
}

// The screen doesn't answer at all, but the service wrote its running note.
func TestWaitVersionRunningFile(t *testing.T) {
	t.Setenv("SCREENER_DATA", t.TempDir())
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	go func() { time.Sleep(1500 * time.Millisecond); writeRunning(port) }()
	lg := NewLogger(t.TempDir(), false)
	if !waitVersion(lg, port, Version, 6*time.Second) {
		t.Fatal("running note not used")
	}
	os.Remove(runningFile())
	if waitVersion(lg, port, "0.0.1", 2*time.Second) {
		t.Fatal("wrong version accepted")
	}
}
