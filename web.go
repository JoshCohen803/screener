package main

import (
	"archive/zip"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

//go:embed web
var webFiles embed.FS

type session struct {
	role    string // "host" or "screener" (signed in to the screen), or ""
	admin   bool
	expires time.Time
}

var accentRe = regexp.MustCompile(`^#[0-9a-f]{6}$`)

var roleNames = map[string]string{"host": "Host", "screener": "Screener", "admin": "Admin"}

type chatMsg struct {
	ID   int64  `json:"id"`
	At   int64  `json:"at"`
	From string `json:"from"`
	Text string `json:"text"`
}

type Web struct {
	app   *App
	mux   *http.ServeMux
	mu    sync.Mutex
	sess  map[string]*session
	fails map[string][]time.Time

	chatMu   sync.Mutex
	chat     []chatMsg
	chatSubs map[chan chatMsg]struct{}
}

func NewWeb(a *App) *Web {
	w := &Web{app: a, mux: http.NewServeMux(), sess: map[string]*session{}, fails: map[string][]time.Time{}, chatSubs: map[chan chatMsg]struct{}{}}
	sub, _ := fs.Sub(webFiles, "web")
	static := http.FileServer(http.FS(sub))
	w.mux.Handle("/", http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Cache-Control", "no-cache")
		static.ServeHTTP(rw, r)
	}))
	w.mux.HandleFunc("/api/session", w.hSession)
	w.mux.HandleFunc("/api/login", w.hLogin)
	w.mux.HandleFunc("/api/logout", w.hLogout)
	w.mux.HandleFunc("/api/admin/setup", w.hAdminSetup)
	w.mux.HandleFunc("/api/state", w.screen(w.hState))
	w.mux.HandleFunc("/api/events", w.screen(w.hEvents))
	w.mux.HandleFunc("/api/line/click", w.screen(w.hClick))
	w.mux.HandleFunc("/api/answer", w.screen(w.hAnswer))
	w.mux.HandleFunc("/api/drop", w.screen(w.hDrop))
	w.mux.HandleFunc("/api/makecall", w.screen(w.hMakeCall))
	w.mux.HandleFunc("/api/details", w.screen(w.hDetails))
	w.mux.HandleFunc("/api/line/open", w.screen(w.hLineOpen))
	w.mux.HandleFunc("/api/chat", w.screen(w.hChat))
	w.mux.HandleFunc("/api/line/queue", w.screen(w.hQueue))
	w.mux.HandleFunc("/api/next", w.screen(w.hNext))
	w.mux.HandleFunc("/api/history", w.screen(w.hHistory))
	w.mux.HandleFunc("/api/directory", w.screen(w.hDirectory))
	w.mux.HandleFunc("/api/admin/testcalls", w.admin(w.hTestCalls))
	w.mux.HandleFunc("/api/admin/updates", w.admin(w.hUpdates))
	w.mux.HandleFunc("/api/admin/backup", w.admin(w.hBackup))
	w.mux.HandleFunc("/api/admin/restore", w.admin(w.hRestore))
	w.mux.HandleFunc("/api/admin/linetest", w.admin(w.hLineTest))
	w.mux.HandleFunc("/api/admin/testrecordings", w.admin(w.hTestRecordings))
	w.mux.HandleFunc("/api/admin/settings", w.admin(w.hSettings))
	w.mux.HandleFunc("/api/admin/password", w.admin(w.hPassword))
	w.mux.HandleFunc("/api/admin/restart", w.admin(w.hRestart))
	w.mux.HandleFunc("/api/admin/audiocheck", w.admin(w.hAudioCheck))
	w.mux.HandleFunc("/api/admin/logs", w.admin(w.hLogs))
	w.mux.HandleFunc("/api/admin/logs.zip", w.admin(w.hLogsZip))
	w.mux.HandleFunc("/api/admin/phones-off", w.admin(w.hPhonesOff))
	w.mux.HandleFunc("/api/control/phones-off", w.control(w.hPhonesOff))
	w.mux.HandleFunc("/api/control/restart", w.control(w.hRestart))
	w.mux.HandleFunc("/api/control/reconnect", w.control(w.hReconnect))
	w.mux.HandleFunc("/api/local/status", w.local(w.hLocalStatus))
	w.mux.HandleFunc("/api/local/phones-off", w.local(w.hPhonesOff))
	return w
}

func (w *Web) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("X-Content-Type-Options", "nosniff")
	rw.Header().Set("X-Frame-Options", "DENY")
	rw.Header().Set("Referrer-Policy", "no-referrer")
	if strings.HasPrefix(r.URL.Path, "/api/") && r.Method == http.MethodPost && r.Header.Get("X-PS") != "1" {
		http.Error(rw, "missing header", http.StatusForbidden)
		return
	}
	w.mux.ServeHTTP(rw, r)
}

// ---------- helpers ----------

func clientIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func isLocal(r *http.Request) bool {
	ip := net.ParseIP(clientIP(r))
	return ip != nil && ip.IsLoopback()
}

func writeJSON(rw http.ResponseWriter, v any) {
	rw.Header().Set("Content-Type", "application/json")
	rw.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(rw).Encode(v)
}

func writeErr(rw http.ResponseWriter, code int, msg string) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(code)
	_ = json.NewEncoder(rw).Encode(map[string]string{"error": msg})
}

func readJSON(r *http.Request, v any) error {
	if r.Method != http.MethodPost {
		return errors.New("POST only")
	}
	return json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v)
}

func (w *Web) getSession(r *http.Request) *session {
	c, err := r.Cookie("ps_session")
	if err != nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.sess[c.Value]
	if s == nil || time.Now().After(s.expires) {
		delete(w.sess, c.Value)
		return nil
	}
	s.expires = time.Now().Add(14 * 24 * time.Hour)
	return s
}

func (w *Web) ensureSession(rw http.ResponseWriter, r *http.Request) *session {
	if s := w.getSession(r); s != nil {
		return s
	}
	tok := randomHex(24)
	s := &session{expires: time.Now().Add(14 * 24 * time.Hour)}
	w.mu.Lock()
	w.sess[tok] = s
	w.mu.Unlock()
	http.SetCookie(rw, &http.Cookie{Name: "ps_session", Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 14 * 24 * 3600})
	return s
}

func (w *Web) screenOK(r *http.Request) bool {
	st := w.app.settings.Get()
	if st.HostHash == "" && st.ScreenerHash == "" {
		return true
	}
	s := w.getSession(r)
	return s != nil && (s.role != "" || s.admin)
}

func (w *Web) screen(h http.HandlerFunc) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		if !w.screenOK(r) {
			writeErr(rw, http.StatusUnauthorized, "Sign in to use the screen.")
			return
		}
		h(rw, r)
	}
}

func (w *Web) admin(h http.HandlerFunc) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		s := w.getSession(r)
		if s == nil || !s.admin {
			writeErr(rw, http.StatusUnauthorized, "Admin is locked. Use Tools > Enable Admin.")
			return
		}
		h(rw, r)
	}
}

// control allows the Host (and Admin) to stop, restart or reconnect the phones.
// With no Host or Screener password set, everyone on the screen counts as Host.
func (w *Web) control(h http.HandlerFunc) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		st := w.app.settings.Get()
		s := w.getSession(r)
		ok := (s != nil && (s.admin || s.role == "host")) || (st.HostHash == "" && st.ScreenerHash == "" && (s == nil || s.role != "screener"))
		if !ok {
			writeErr(rw, http.StatusUnauthorized, "Only the Host or Admin can do this.")
			return
		}
		h(rw, r)
	}
}

func (w *Web) hReconnect(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(rw, 405, "POST only")
		return
	}
	w.result(rw, w.app.engine.Reconnect(w.who(r)))
}

func (w *Web) local(h http.HandlerFunc) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		if !isLocal(r) {
			writeErr(rw, http.StatusForbidden, "Only from this PC.")
			return
		}
		h(rw, r)
	}
}

func (w *Web) tooManyFails(ip string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	var keep []time.Time
	for _, t := range w.fails[ip] {
		if time.Since(t) < 5*time.Minute {
			keep = append(keep, t)
		}
	}
	w.fails[ip] = keep
	return len(keep) >= 10
}

func (w *Web) addFail(ip string) {
	w.mu.Lock()
	w.fails[ip] = append(w.fails[ip], time.Now())
	w.mu.Unlock()
}

// who names the person acting, for the logs: their login and their computer.
func (w *Web) who(r *http.Request) string {
	if s := w.getSession(r); s != nil {
		switch {
		case s.role != "":
			return roleNames[s.role] + " at " + clientIP(r)
		case s.admin:
			return "Admin at " + clientIP(r)
		}
	}
	return "screen at " + clientIP(r)
}

func (w *Web) chatName(r *http.Request) string {
	if s := w.getSession(r); s != nil {
		if s.role != "" {
			return roleNames[s.role]
		}
		if s.admin {
			return "Admin"
		}
	}
	return "Screen"
}

// ---------- session / login ----------

func (w *Web) hSession(rw http.ResponseWriter, r *http.Request) {
	st := w.app.settings.Get()
	s := w.getSession(r)
	writeJSON(rw, map[string]any{
		"hostSet":     st.HostHash != "",
		"screenerSet": st.ScreenerHash != "",
		"loginsSet":   st.HostHash != "" || st.ScreenerHash != "",
		"screenOK":    w.screenOK(r),
		"role": func() string {
			if s != nil {
				return s.role
			}
			return ""
		}(),
		"admin":    s != nil && s.admin,
		"adminSet": st.AdminHash != "",
		"local":    isLocal(r),
		"version":  Version,
		"accent":   st.Accent,
	})
}

func (w *Web) hLogin(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind     string `json:"kind"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(rw, 400, err.Error())
		return
	}
	ip := clientIP(r)
	if w.tooManyFails(ip) {
		writeErr(rw, 429, "Too many wrong passwords. Wait 5 minutes.")
		return
	}
	st := w.app.settings.Get()
	var hash string
	switch req.Kind {
	case "admin":
		hash = st.AdminHash
		if hash == "" {
			writeErr(rw, 400, "No admin password yet. Create one first.")
			return
		}
	case "host":
		hash = st.HostHash
	case "screener":
		hash = st.ScreenerHash
	default:
		writeErr(rw, 400, "unknown login")
		return
	}
	// A Host or Screener login with no password set signs in without one.
	if hash != "" && bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.Password)) != nil {
		w.addFail(ip)
		w.app.log.User("Wrong %s password from %s", req.Kind, ip)
		writeErr(rw, 401, "Wrong password.")
		return
	}
	s := w.ensureSession(rw, r)
	w.mu.Lock()
	if req.Kind == "admin" {
		s.admin = true
	} else {
		s.role = req.Kind
	}
	w.mu.Unlock()
	w.app.log.User("%s signed in (%s)", ip, req.Kind)
	writeJSON(rw, map[string]bool{"ok": true})
}

func (w *Web) hLogout(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		AdminOnly bool `json:"adminOnly"`
	}
	_ = readJSON(r, &req)
	if s := w.getSession(r); s != nil {
		w.mu.Lock()
		s.admin = false
		if !req.AdminOnly {
			s.role = ""
		}
		w.mu.Unlock()
	}
	writeJSON(rw, map[string]bool{"ok": true})
}

func (w *Web) hAdminSetup(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(rw, 400, err.Error())
		return
	}
	if w.app.settings.Get().AdminHash != "" {
		writeErr(rw, 400, "An admin password already exists.")
		return
	}
	if !isLocal(r) {
		writeErr(rw, 403, "Create the admin password on the Screener PC itself.")
		return
	}
	if len(req.Password) < 6 {
		writeErr(rw, 400, "Use at least 6 characters.")
		return
	}
	h, _ := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	_ = w.app.settings.Update(func(s *Settings) { s.AdminHash = string(h) })
	s := w.ensureSession(rw, r)
	w.mu.Lock()
	s.admin = true
	w.mu.Unlock()
	w.app.log.User("Admin password created from %s", clientIP(r))
	writeJSON(rw, map[string]bool{"ok": true})
}

// ---------- screen ----------

func (w *Web) hState(rw http.ResponseWriter, r *http.Request) {
	writeJSON(rw, w.app.engine.Current())
}

func (w *Web) hEvents(rw http.ResponseWriter, r *http.Request) {
	fl, ok := rw.(http.Flusher)
	if !ok {
		http.Error(rw, "streaming unsupported", 500)
		return
	}
	rw.Header().Set("Content-Type", "text/event-stream")
	rw.Header().Set("Cache-Control", "no-store")
	ch, cancel := w.app.engine.Subscribe()
	defer cancel()
	cc := make(chan chatMsg, 16)
	w.chatMu.Lock()
	w.chatSubs[cc] = struct{}{}
	w.chatMu.Unlock()
	defer func() {
		w.chatMu.Lock()
		delete(w.chatSubs, cc)
		w.chatMu.Unlock()
	}()
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case s := <-ch:
			b, _ := json.Marshal(s)
			if _, err := fmt.Fprintf(rw, "data: %s\n\n", b); err != nil {
				return
			}
			fl.Flush()
		case m := <-cc:
			b, _ := json.Marshal(m)
			if _, err := fmt.Fprintf(rw, "event: chat\ndata: %s\n\n", b); err != nil {
				return
			}
			fl.Flush()
		case <-ping.C:
			if _, err := fmt.Fprint(rw, ": ping\n\n"); err != nil {
				return
			}
			fl.Flush()
		}
	}
}

func validDev(d string) bool { return d == DevHandset || d == DevDevice1 }

func (w *Web) result(rw http.ResponseWriter, err error) {
	if err != nil {
		writeErr(rw, 409, err.Error())
		return
	}
	writeJSON(rw, map[string]bool{"ok": true})
}

func (w *Web) hClick(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		N      int    `json:"n"`
		Device string `json:"device"`
		Move   bool   `json:"move"`
	}
	if err := readJSON(r, &req); err != nil || !validDev(req.Device) {
		writeErr(rw, 400, "bad request")
		return
	}
	if req.Move {
		w.result(rw, w.app.engine.MoveLine(req.N, req.Device, w.who(r)))
		return
	}
	w.result(rw, w.app.engine.ClickLine(req.N, req.Device, w.who(r)))
}

func (w *Web) hAnswer(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		Device string `json:"device"`
	}
	if err := readJSON(r, &req); err != nil || !validDev(req.Device) {
		writeErr(rw, 400, "bad request")
		return
	}
	w.result(rw, w.app.engine.AnswerNext(req.Device, w.who(r)))
}

func (w *Web) hDrop(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		N      int    `json:"n"`
		Device string `json:"device"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(rw, 400, "bad request")
		return
	}
	if req.N > 0 {
		w.result(rw, w.app.engine.Drop(req.N, w.who(r)))
		return
	}
	if !validDev(req.Device) {
		writeErr(rw, 400, "bad request")
		return
	}
	w.result(rw, w.app.engine.DropDevice(req.Device, w.who(r)))
}

func (w *Web) hMakeCall(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		N      int    `json:"n"`
		Number string `json:"number"`
		Device string `json:"device"`
	}
	if err := readJSON(r, &req); err != nil || !validDev(req.Device) {
		writeErr(rw, 400, "bad request")
		return
	}
	w.result(rw, w.app.engine.MakeCall(req.N, req.Number, req.Device, w.who(r)))
}

func (w *Web) hDetails(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		N        int    `json:"n"`
		Name     string `json:"name"`
		Point    string `json:"point"`
		Location string `json:"location"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(rw, 400, "bad request")
		return
	}
	w.result(rw, w.app.engine.UpdateDetails(req.N, req.Name, req.Point, req.Location, w.who(r)))
}

// ---------- admin ----------

type providerOut struct {
	Provider
	HasPassword bool `json:"hasPassword"`
}

func (w *Web) settingsView() map[string]any {
	s := w.app.settings.Get()
	provs := []providerOut{}
	for _, p := range s.Providers {
		po := providerOut{Provider: p, HasPassword: p.Password != ""}
		po.Password = ""
		provs = append(provs, po)
	}
	hs := s.Handset
	hasHsPw := hs.Password != ""
	hs.Password = ""
	return map[string]any{
		"webPort": s.WebPort, "logDays": s.LogDays, "autoSaveCallers": !s.NoAutoSaveCallers,
		"providers": provs, "handset": hs, "handsetHasPassword": hasHsPw,
		"audio": s.Audio, "location": s.Location, "phonesOff": s.PhonesOff,
		"hostSet": s.HostHash != "", "screenerSet": s.ScreenerHash != "",
		"dataDir": w.app.paths.DataDir, "logDir": w.app.paths.Logs,
	}
}

func (w *Web) hSettings(rw http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(rw, w.settingsView())
		return
	}
	var req struct {
		Section string          `json:"section"`
		Data    json.RawMessage `json:"data"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(rw, 400, err.Error())
		return
	}
	locked := w.app.engine.Current().AudioLocked
	needsRestart := false
	var verr error
	cur := w.app.settings.Get()
	next := cur
	switch req.Section {
	case "sip-add", "sip-edit", "sip-remove", "nat":
		if locked {
			writeErr(rw, 409, "SIP Account settings are locked while a caller is on Device 1.")
			return
		}
		verr = applySIP(&next, req.Section, req.Data, w.app.engine.Current())
		needsRestart = req.Section != "sip-add" // a new account has no login yet
	case "audio":
		if locked {
			writeErr(rw, 409, "Audio settings are locked while a caller is on Device 1.")
			return
		}
		var in AudioSettings
		if verr = json.Unmarshal(req.Data, &in); verr == nil {
			a := next.Audio
			a.Device1.Enabled = in.Device1.Enabled
			a.Device1.Output = strings.TrimSpace(in.Device1.Output)
			a.Device1.Input = strings.TrimSpace(in.Device1.Input)
			a.MusicOnHold = strings.TrimSpace(in.MusicOnHold)
			if in.PacketMs == 10 || in.PacketMs == 20 || in.PacketMs == 30 || in.PacketMs == 40 {
				a.PacketMs = in.PacketMs
			}
			if in.RTPPortStart >= 1024 && in.RTPPortEnd > in.RTPPortStart && in.RTPPortEnd <= 65535 {
				a.RTPPortStart, a.RTPPortEnd = in.RTPPortStart, in.RTPPortEnd
			} else {
				verr = errors.New("Audio port range is not valid.")
			}
			if a.Device1.Enabled && (a.Device1.Output == "") != (a.Device1.Input == "") {
				verr = errors.New("Device 1 needs both an output and an input channel.")
			}
			next.Audio = a
			needsRestart = true
		}
	case "handset":
		if locked {
			writeErr(rw, 409, "Handset settings are locked while a caller is on Device 1.")
			return
		}
		var in struct {
			HandsetSettings
			ClearPassword bool `json:"clearPassword"`
		}
		if verr = json.Unmarshal(req.Data, &in); verr == nil {
			h := in.HandsetSettings
			if h.Password == "" && !in.ClearPassword {
				h.Password = cur.Handset.Password
			}
			h.User, h.Domain = strings.TrimSpace(h.User), strings.TrimSpace(h.Domain)
			if h.User == "" || strings.ContainsAny(h.User+h.Domain, " <>\"'/") {
				verr = errors.New("Enter the handset's user name.")
			}
			if h.LocalPort < 1024 || h.LocalPort > 65535 || h.LocalPort == next.Audio.LocalSIPPort {
				verr = errors.New("The handset's local port must be 1024 to 65535 and different from the SIP port.")
			}
			next.Handset = h
			needsRestart = true
		}
	case "location":
		var in LocationSettings
		if verr = json.Unmarshal(req.Data, &in); verr == nil {
			in.LocalAreaCode = digitsOnly(in.LocalAreaCode)
			next.Location = in
		}
	case "general":
		var in struct {
			WebPort  int   `json:"webPort"`
			LogDays  int   `json:"logDays"`
			AutoSave *bool `json:"autoSaveCallers"`
		}
		if verr = json.Unmarshal(req.Data, &in); verr == nil {
			if in.WebPort < 80 || in.WebPort > 65535 {
				verr = errors.New("Port must be between 80 and 65535.")
			}
			if in.LogDays < 7 || in.LogDays > 3650 {
				verr = errors.New("Keep log files between 7 and 3650 days.")
			}
			next.WebPort, next.LogDays = in.WebPort, in.LogDays
			if in.AutoSave != nil {
				next.NoAutoSaveCallers = !*in.AutoSave
			}
		}
	case "accent":
		var in struct {
			Accent string `json:"accent"`
		}
		if verr = json.Unmarshal(req.Data, &in); verr == nil {
			in.Accent = strings.ToLower(strings.TrimSpace(in.Accent))
			if in.Accent != "" && !accentRe.MatchString(in.Accent) {
				verr = errors.New("Pick a colour.")
			}
			next.Accent = in.Accent
		}
	default:
		verr = errors.New("unknown section")
	}
	if verr != nil {
		writeErr(rw, 400, verr.Error())
		return
	}
	if err := w.app.settings.Update(func(s *Settings) { *s = next }); err != nil {
		writeErr(rw, 500, "Couldn't save: "+err.Error())
		return
	}
	w.app.log.User("%s saved %s settings", clientIP(r), req.Section)
	if req.Section == "general" {
		w.app.writePublicInfo()
		if next.WebPort != cur.WebPort {
			w.app.log.System("Screen port changing from %d to %d", cur.WebPort, next.WebPort)
			w.app.RestartWeb()
		}
	}
	if strings.HasPrefix(req.Section, "sip") {
		w.app.engine.resolveProviders()
	}
	// Line counts and labels may have changed; show them right away.
	w.app.engine.post(w.app.engine.rebuildLines)
	writeJSON(rw, map[string]any{"ok": true, "needsRestart": needsRestart && !next.PhonesOff, "activeCalls": w.app.engine.ActiveCalls()})
}

// applySIP adds, edits or removes one SIP account, or saves the NAT/Firewall settings.
func applySIP(next *Settings, section string, data json.RawMessage, snap Snapshot) error {
	busy := func(id string) bool {
		for _, l := range snap.Lines {
			if l.ProviderID == id && l.State != StIdle {
				return true
			}
		}
		return false
	}
	total := func(ps []Provider) int {
		n := 0
		for _, p := range ps {
			if p.Enabled {
				n += p.Lines
			}
		}
		return n
	}
	next.Providers = append([]Provider(nil), next.Providers...)
	switch section {
	case "nat":
		var in struct {
			LocalSIPPort int    `json:"localSipPort"`
			LocalIP      string `json:"localIp"`
			ExternalIP   string `json:"externalIp"`
		}
		if err := json.Unmarshal(data, &in); err != nil {
			return err
		}
		if in.LocalSIPPort < 1024 || in.LocalSIPPort > 65535 {
			return errors.New("Local SIP port must be between 1024 and 65535.")
		}
		next.Audio.LocalSIPPort = in.LocalSIPPort
		next.Audio.LocalIP = strings.TrimSpace(in.LocalIP)
		next.Audio.ExternalIP = strings.TrimSpace(in.ExternalIP)
		return nil
	case "sip-add":
		var in struct {
			Name  string `json:"name"`
			Lines int    `json:"lines"`
		}
		if err := json.Unmarshal(data, &in); err != nil {
			return err
		}
		in.Name = strings.TrimSpace(in.Name)
		if in.Name == "" || len(in.Name) > 40 {
			return errors.New("Enter a name for the account (up to 40 characters).")
		}
		for _, p := range next.Providers {
			if strings.EqualFold(p.Name, in.Name) {
				return errors.New("There is already an account with that name.")
			}
		}
		if in.Lines < 1 || in.Lines > 12 {
			return errors.New("Lines must be 1 to 12.")
		}
		next.Providers = append(next.Providers, NewProvider(in.Name, in.Lines))
		if total(next.Providers) > 12 {
			return errors.New("Max number of lines is 12 in total.")
		}
		return nil
	case "sip-remove":
		var in struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(data, &in); err != nil {
			return err
		}
		if busy(in.ID) {
			return errors.New("That account has a call on one of its lines. Drop it first.")
		}
		var keep []Provider
		for _, p := range next.Providers {
			if p.ID != in.ID {
				keep = append(keep, p)
			}
		}
		if len(keep) == len(next.Providers) {
			return errors.New("That account no longer exists. Reload the page.")
		}
		next.Providers = keep
		return nil
	}
	// sip-edit
	var p Provider
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	i := -1
	for j := range next.Providers {
		if next.Providers[j].ID == p.ID {
			i = j
		}
	}
	if i < 0 {
		return errors.New("That account no longer exists. Reload the page.")
	}
	old := next.Providers[i]
	if p.Password == "" {
		p.Password = old.Password
	}
	p.ClosedLines, p.Secret = old.ClosedLines, ""
	p.Name = strings.TrimSpace(p.Name)
	p.LineLabel = strings.TrimSpace(p.LineLabel)
	p.Server, p.Proxy, p.Domain = strings.TrimSpace(p.Server), strings.TrimSpace(p.Proxy), strings.TrimSpace(p.Domain)
	p.Username, p.AuthUser = strings.TrimSpace(p.Username), strings.TrimSpace(p.AuthUser)
	if p.Name == "" {
		p.Name = old.Name
	}
	if p.LineLabel == "" {
		p.LineLabel = p.Name
	}
	if p.Lines < 1 || p.Lines > 12 {
		return fmt.Errorf("%s: Lines must be 1 to 12.", p.Name)
	}
	if (p.Lines != old.Lines || p.Enabled != old.Enabled) && busy(p.ID) {
		return fmt.Errorf("%s has a call on one of its lines. Drop it before changing the number of lines.", p.Name)
	}
	if p.RegisterSecs < 30 || p.RegisterSecs > 3600 {
		p.RegisterSecs = 60
	}
	if p.MaxJitterMs <= 0 {
		p.MaxJitterMs = old.MaxJitterMs
	}
	for _, f := range []string{p.Server, p.Proxy, p.Domain, p.Username, p.AuthUser} {
		if strings.ContainsAny(f, " <>\"',{}") {
			return fmt.Errorf("%s: server and user names can't contain spaces or < > \" ' , { }", p.Name)
		}
	}
	next.Providers[i] = p
	if total(next.Providers) > 12 {
		return errors.New("Max number of lines is 12 in total.")
	}
	return nil
}

func (w *Web) hPassword(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind     string `json:"kind"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(rw, 400, err.Error())
		return
	}
	switch req.Kind {
	case "admin":
		if len(req.Password) < 6 {
			writeErr(rw, 400, "Use at least 6 characters.")
			return
		}
		h, _ := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
		_ = w.app.settings.Update(func(s *Settings) { s.AdminHash = string(h) })
	case "host", "screener":
		var h []byte
		if req.Password != "" {
			if len(req.Password) < 4 {
				writeErr(rw, 400, "Use at least 4 characters, or leave it blank for no password.")
				return
			}
			h, _ = bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
		}
		_ = w.app.settings.Update(func(s *Settings) {
			if req.Kind == "host" {
				s.HostHash = string(h)
			} else {
				s.ScreenerHash = string(h)
			}
		})
	default:
		writeErr(rw, 400, "unknown password")
		return
	}
	w.app.log.User("%s changed the %s password", clientIP(r), req.Kind)
	writeJSON(rw, map[string]bool{"ok": true})
}

func (w *Web) hRestart(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(rw, 405, "POST only")
		return
	}
	if w.app.settings.Get().PhonesOff {
		writeErr(rw, 409, "The phones are off. Turn them on first.")
		return
	}
	n := w.app.engine.ActiveCalls()
	w.app.log.User("%s restarted the phone system (%d calls on the lines)", clientIP(r), n)
	w.app.engine.Restart("restart requested from " + clientIP(r))
	writeJSON(rw, map[string]bool{"ok": true})
}

func (w *Web) hAudioCheck(rw http.ResponseWriter, r *http.Request) {
	writeJSON(rw, w.app.engine.AudioCheck())
}

func (w *Web) hLogs(rw http.ResponseWriter, r *http.Request) {
	type f struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
		Mod  string `json:"mod"`
	}
	var out []f
	for _, d := range []string{w.app.paths.Logs, w.app.paths.EngineLogs} {
		entries, _ := os.ReadDir(d)
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			name := e.Name()
			if d == w.app.paths.EngineLogs {
				name = "engine/" + name
			}
			out = append(out, f{name, info.Size(), info.ModTime().Format("2006-01-02 15:04")})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Mod > out[j].Mod })
	writeJSON(rw, map[string]any{"files": out, "folder": w.app.paths.Logs})
}

// hLogsZip downloads the last N days of logs (no settings, no passwords) for troubleshooting.
func (w *Web) hLogsZip(rw http.ResponseWriter, r *http.Request) {
	days := 3
	if r.URL.Query().Get("days") == "14" {
		days = 14
	}
	cut := time.Now().AddDate(0, 0, -days)
	rw.Header().Set("Content-Type", "application/zip")
	rw.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=screener-logs-%s.zip", time.Now().Format("2006-01-02-1504")))
	zw := zip.NewWriter(rw)
	defer zw.Close()
	for _, d := range []struct{ dir, prefix string }{{w.app.paths.Logs, ""}, {w.app.paths.EngineLogs, "engine/"}} {
		entries, _ := os.ReadDir(d.dir)
		for _, e := range entries {
			info, err := e.Info()
			if err != nil || e.IsDir() || info.ModTime().Before(cut) {
				continue
			}
			if !strings.HasSuffix(strings.ToLower(e.Name()), ".log") {
				continue // only .log files: the engine's settings copy (.fsxml) holds SIP passwords
			}
			src, err := os.Open(filepath.Join(d.dir, e.Name()))
			if err != nil {
				continue
			}
			dst, err := zw.Create(d.prefix + e.Name())
			if err == nil {
				_, _ = io.Copy(dst, src)
			}
			src.Close()
		}
	}
	w.app.log.User("%s downloaded log files", clientIP(r))
}

func (w *Web) hPhonesOff(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		On bool `json:"on"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(rw, 400, err.Error())
		return
	}
	cur := w.app.settings.Get().PhonesOff
	if cur != req.On {
		_ = w.app.settings.Update(func(s *Settings) { s.PhonesOff = req.On })
		if req.On {
			w.app.log.User("Phones off from %s (%d calls on the lines)", clientIP(r), w.app.engine.ActiveCalls())
			w.app.engine.Restart("phones turned off")
		} else {
			w.app.log.User("Phones on from %s", clientIP(r))
			w.app.engine.Wake()
		}
	} else if !req.On {
		w.app.engine.Wake() // try again now (e.g. other phone software was just closed)
	}
	writeJSON(rw, map[string]bool{"ok": true})
}

func (w *Web) hLocalStatus(rw http.ResponseWriter, r *http.Request) {
	s := w.app.engine.Current()
	writeJSON(rw, map[string]any{
		"engineState": s.EngineState, "engineDetail": s.EngineDetail, "phonesOff": s.PhonesOff,
		"activeCalls": w.app.engine.ActiveCalls(), "version": Version,
	})
}

func (w *Web) hLineOpen(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		N    int  `json:"n"`
		Open bool `json:"open"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(rw, 400, "bad request")
		return
	}
	w.result(rw, w.app.engine.SetLineOpen(req.N, req.Open, w.who(r)))
}

func (w *Web) hQueue(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		N  int  `json:"n"`
		On bool `json:"on"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(rw, 400, "bad request")
		return
	}
	w.result(rw, w.app.engine.SetQueue(req.N, req.On, w.who(r)))
}

func (w *Web) hNext(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		Bump bool `json:"bump"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(rw, 400, "bad request")
		return
	}
	w.result(rw, w.app.engine.Next(req.Bump, w.who(r)))
}

func (w *Web) hHistory(rw http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 2000 {
		limit = 300
	}
	writeJSON(rw, w.app.engine.callers.History(r.URL.Query().Get("q"), limit))
}

// hDirectory: GET lists the directory; POST {action: save|delete, entry, oldNumber}.
func (w *Web) hDirectory(rw http.ResponseWriter, r *http.Request) {
	c := w.app.engine.callers
	if r.Method == http.MethodGet {
		writeJSON(rw, c.Directory())
		return
	}
	var req struct {
		Action    string   `json:"action"`
		Entry     DirEntry `json:"entry"`
		OldNumber string   `json:"oldNumber"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(rw, 400, "bad request")
		return
	}
	var err error
	switch req.Action {
	case "save":
		err = c.SaveEntry(req.Entry, req.OldNumber)
		if err == nil {
			w.app.log.User("%s saved directory entry %s (%s) flag=%q blocked=%v", w.who(r), req.Entry.Number, req.Entry.Name, req.Entry.Flag, req.Entry.Blocked)
		}
	case "delete":
		err = c.DeleteEntry(req.Entry.Number)
		if err == nil {
			w.app.log.User("%s removed directory entry %s", w.who(r), req.Entry.Number)
		}
	default:
		err = errors.New("unknown action")
	}
	if err != nil {
		writeErr(rw, 400, err.Error())
		return
	}
	w.app.engine.RefreshFlags()
	writeJSON(rw, map[string]bool{"ok": true})
}

// hChat: GET returns recent messages; POST sends one. Messages are kept in memory (the last 300)
// and written to the log.
func (w *Web) hChat(rw http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		w.chatMu.Lock()
		out := append([]chatMsg{}, w.chat...)
		w.chatMu.Unlock()
		writeJSON(rw, out)
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(rw, 400, "bad request")
		return
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		writeErr(rw, 400, "Type a message first.")
		return
	}
	if len(text) > 500 {
		text = text[:500]
	}
	from := w.chatName(r)
	w.chatMu.Lock()
	var id int64 = 1
	if n := len(w.chat); n > 0 {
		id = w.chat[n-1].ID + 1
	}
	m := chatMsg{ID: id, At: time.Now().UnixMilli(), From: from, Text: text}
	w.chat = append(w.chat, m)
	if len(w.chat) > 300 {
		w.chat = w.chat[len(w.chat)-300:]
	}
	for c := range w.chatSubs {
		select {
		case c <- m:
		default:
		}
	}
	w.chatMu.Unlock()
	w.app.log.User("Chat from %s (%s): %s", from, clientIP(r), text)
	writeJSON(rw, map[string]bool{"ok": true})
}

func (w *Web) hTestCalls(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider string `json:"provider"`
		Count    int    `json:"count"`
		DropAll  bool   `json:"dropAll"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(rw, 400, "bad request")
		return
	}
	if req.DropAll {
		w.result(rw, w.app.engine.DropTestCalls(w.who(r)))
		return
	}
	n, err := w.app.engine.RingTestCalls(req.Provider, req.Count, w.who(r))
	if err != nil {
		writeErr(rw, 409, err.Error())
		return
	}
	writeJSON(rw, map[string]any{"ok": true, "started": n})
}

// hBackup makes a backup file {password, history} and sends it as a download.
func (w *Web) hBackup(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
		History  bool   `json:"history"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(rw, 400, "bad request")
		return
	}
	b, err := w.app.MakeBackup(req.Password, req.History)
	if err != nil {
		writeErr(rw, 400, err.Error())
		return
	}
	w.app.log.User("%s downloaded a settings backup", w.who(r))
	rw.Header().Set("Content-Type", "application/json")
	rw.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="screener-backup-%s.json"`, time.Now().Format("2006-01-02")))
	rw.Header().Set("Cache-Control", "no-store")
	_, _ = rw.Write(b)
}

// hRestore: {action: preview|apply, data, password, directory, history, cutCalls}.
func (w *Web) hRestore(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(rw, 405, "POST only")
		return
	}
	var req struct {
		Action    string `json:"action"`
		Data      string `json:"data"`
		Password  string `json:"password"`
		Directory bool   `json:"directory"`
		History   bool   `json:"history"`
		CutCalls  bool   `json:"cutCalls"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<20)).Decode(&req); err != nil {
		writeErr(rw, 400, "The file is too big or damaged.")
		return
	}
	b, err := parseBackup([]byte(req.Data))
	if err != nil {
		writeErr(rw, 400, err.Error())
		return
	}
	if req.Action == "preview" {
		writeJSON(rw, BackupSummary(b))
		return
	}
	if n := w.app.engine.ActiveCalls(); n > 0 && !req.CutCalls {
		writeErr(rw, 409, fmt.Sprintf("%d call(s) are on the lines. Restoring restarts the phone system and cuts them off.", n))
		return
	}
	if err := w.app.RestoreBackup(b, req.Password, req.Directory, req.History); err != nil {
		writeErr(rw, 400, err.Error())
		return
	}
	w.app.log.User("%s restored settings from a backup", w.who(r))
	writeJSON(rw, map[string]bool{"ok": true})
}

// hUpdates: GET status; POST {action: check | install | restore, version, cutCalls}.
func (w *Web) hUpdates(rw http.ResponseWriter, r *http.Request) {
	u := w.app.updater
	if r.Method == http.MethodGet {
		writeJSON(rw, u.Status())
		return
	}
	var req struct {
		Action   string `json:"action"`
		Version  string `json:"version"`
		CutCalls bool   `json:"cutCalls"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(rw, 400, "bad request")
		return
	}
	switch req.Action {
	case "check":
		rels, err := u.Check()
		if err != nil {
			writeErr(rw, 502, err.Error())
			return
		}
		writeJSON(rw, map[string]any{"releases": rels})
		return
	case "install", "restore":
		if n := w.app.engine.ActiveCalls(); n > 0 && !req.CutCalls {
			writeErr(rw, 409, fmt.Sprintf("%d call(s) are on the lines. Updating restarts Screener and cuts them off.", n))
			return
		}
		w.app.log.User("%s started %s of Screener %s (now %s)", w.who(r), req.Action, req.Version, Version)
		var err error
		if req.Action == "install" {
			err = u.Install(req.Version, os.Getpid())
		} else {
			err = u.Restore(req.Version, os.Getpid())
		}
		if err != nil {
			w.app.log.Error("Update: %v", err)
			writeErr(rw, 409, err.Error())
			return
		}
		writeJSON(rw, map[string]bool{"ok": true})
		return
	}
	writeErr(rw, 400, "unknown action")
}

func (w *Web) hLineTest(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(rw, 405, "POST only")
		return
	}
	res, err := w.app.engine.LineTest(w.who(r))
	if err != nil {
		writeErr(rw, 409, err.Error())
		return
	}
	writeJSON(rw, res)
}

var testRecName = regexp.MustCompile(`^test-[0-9]{8}-[0-9]{6}-[0-9]{10}\.wav$`)

// hTestRecordings lists the test-call recordings, or (with ?name=) plays one.
func (w *Web) hTestRecordings(rw http.ResponseWriter, r *http.Request) {
	dir := w.app.paths.TestRecordings
	if name := r.URL.Query().Get("name"); name != "" {
		if !testRecName.MatchString(name) {
			writeErr(rw, 400, "bad name")
			return
		}
		rw.Header().Set("Content-Type", "audio/wav")
		rw.Header().Set("Cache-Control", "no-store")
		http.ServeFile(rw, r, filepath.Join(dir, name))
		return
	}
	type rec struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
		Mod  string `json:"mod"`
	}
	out := []rec{}
	ents, _ := os.ReadDir(dir)
	for _, en := range ents {
		if info, err := en.Info(); err == nil && testRecName.MatchString(en.Name()) {
			out = append(out, rec{en.Name(), info.Size(), info.ModTime().Format("2006-01-02 15:04:05")})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	writeJSON(rw, out)
}
