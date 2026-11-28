package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type App struct {
	paths    Paths
	settings *SettingsStore
	log      *Logger
	engine   *Engine
	web      *Web
	updater  *Updater

	srvMu  sync.Mutex
	srv    *http.Server
	port   int
	stopCh chan struct{}
	done   chan struct{}
}

func NewApp(echo bool) (*App, error) {
	p := DefaultPaths()
	for _, d := range []string{p.DataDir, p.Logs, p.EngineLogs, p.EngineConf, p.EngineDB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, fmt.Errorf("create %s: %w", d, err)
		}
	}
	lg := NewLogger(p.Logs, echo)
	st, fresh, err := LoadSettings(p.SettingsFile)
	if err != nil {
		lg.Error("Could not read settings: %v", err)
		return nil, err
	}
	if fresh {
		lg.System("First start: blank settings created. Phones are off until they are turned on.")
	}
	a := &App{paths: p, settings: st, log: lg, stopCh: make(chan struct{}), done: make(chan struct{})}
	a.engine = NewEngine(p, st, lg)
	a.updater = NewUpdater(p, lg)
	a.web = NewWeb(a)
	return a, nil
}

// Run starts everything and blocks until Stop.
func (a *App) Run() {
	defer close(a.done)
	s := a.settings.Get()
	a.log.System("%s %s starting (data folder %s, engine %s)", appTitle, Version, a.paths.DataDir, a.paths.EngineDir)
	a.writePublicInfo()
	ensureFirewall(s.WebPort, a.paths, a.log)
	a.engine.Start()
	go a.serveLoop()
	go a.housekeeping()
	<-a.stopCh
	a.log.System("%s stopping", appTitle)
	a.srvMu.Lock()
	if a.srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = a.srv.Shutdown(ctx)
		cancel()
	}
	a.srvMu.Unlock()
	a.engine.Stop()
	a.log.System("%s stopped", appTitle)
}

func (a *App) Stop() {
	select {
	case <-a.stopCh:
	default:
		close(a.stopCh)
	}
	select {
	case <-a.done:
	case <-time.After(30 * time.Second):
	}
}

// writePublicInfo saves the port where the desktop shortcuts (running as a normal user) can read them.
func (a *App) writePublicInfo() {
	s := a.settings.Get()
	b, _ := json.MarshalIndent(map[string]any{"port": s.WebPort}, "", "  ")
	_ = os.MkdirAll(filepath.Join(a.paths.DataDir, "public"), 0o755)
	_ = os.WriteFile(filepath.Join(a.paths.DataDir, "public", "info.json"), b, 0o644)
}

func (a *App) serveLoop() {
	for {
		port := a.settings.Get().WebPort
		ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
		if err != nil {
			a.log.Error("Screen can't use port %d (%v). Retrying in 10 s.", port, err)
			select {
			case <-a.stopCh:
				return
			case <-time.After(10 * time.Second):
			}
			continue
		}
		srv := &http.Server{Handler: a.web, ReadHeaderTimeout: 10 * time.Second}
		a.srvMu.Lock()
		a.srv, a.port = srv, port
		a.srvMu.Unlock()
		a.log.System("Screen available at http://<this PC's address>:%d", port)
		writeRunning(port)
		err = srv.Serve(ln)
		select {
		case <-a.stopCh:
			return
		default:
		}
		if err != nil && err != http.ErrServerClosed {
			a.log.Error("Screen server stopped: %v", err)
			time.Sleep(2 * time.Second)
		}
	}
}

// RestartWeb moves the screen to a new port.
func (a *App) RestartWeb() {
	a.writePublicInfo()
	ensureFirewall(a.settings.Get().WebPort, a.paths, a.log)
	a.srvMu.Lock()
	srv := a.srv
	a.srvMu.Unlock()
	if srv != nil {
		go func() {
			time.Sleep(time.Second)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = srv.Shutdown(ctx)
		}()
	}
}

func (a *App) housekeeping() {
	for {
		s := a.settings.Get()
		a.log.Cleanup(s.LogDays, a.paths.Logs, a.paths.EngineLogs)
		select {
		case <-a.stopCh:
			return
		case <-time.After(6 * time.Hour):
		}
	}
}
