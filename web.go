package main

import (
	"archive/zip"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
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
)

//go:embed web
var webFiles embed.FS

// session is one signed-in browser. It stays signed in until Sign out (or the user is changed
// or removed), and survives Screener restarts (kept in sessions.json, by token hash only).
type session struct {
	User    string    `json:"user"`
	Gen     int       `json:"gen"`
	Expires time.Time `json:"expires"`
}

// actor is the signed-in user behind a request.
type actor struct {
	Name string
	Role string
}

func (a *actor) admin() bool { return a != nil && a.Role == RoleAdmin }
func (a *actor) host() bool  { return a != nil && (a.Role == RoleHost || a.Role == RoleAdmin) }

var accentRe = regexp.MustCompile(`^#[0-9a-f]{6}$`)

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

	keeperSeen time.Time // last time the window keeper on this PC asked for the dock setting

	chatMu   sync.Mutex
	chat     []chatMsg
	chatSubs map[chan chatMsg]struct{}
}

func NewWeb(a *App) *Web {
	w := &Web{app: a, mux: http.NewServeMux(), sess: map[string]*session{}, fails: map[string][]time.Time{}, chatSubs: map[chan chatMsg]struct{}{}}
	w.loadSessions()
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
	w.mux.HandleFunc("/api/account/open", w.screen(w.hAccountOpen))
	w.mux.HandleFunc("/api/chat", w.screen(w.hChat))
	w.mux.HandleFunc("/api/line/queue", w.screen(w.hQueue))
	w.mux.HandleFunc("/api/next", w.screen(w.hNext))
	w.mux.HandleFunc("/api/history", w.screen(w.hHistory))
	w.mux.HandleFunc("/api/directory", w.screen(w.hDirectory))
	w.mux.HandleFunc("/api/admin/updates", w.admin(w.hUpdates))
	w.mux.HandleFunc("/api/admin/backup", w.admin(w.hBackup))
	w.mux.HandleFunc("/api/admin/restore", w.admin(w.hRestore))
	w.mux.HandleFunc("/api/admin/linetest", w.admin(w.hLineTest))
	w.mux.HandleFunc("/api/admin/testrecordings", w.admin(w.hTestRecordings))
	w.mux.HandleFunc("/api/admin/settings", w.admin(w.hSettings))
	w.mux.HandleFunc("/api/admin/users", w.admin(w.hUsers))
	w.mux.HandleFunc("/api/admin/logo", w.admin(w.hSetLogo))
	w.mux.HandleFunc("/api/logo", w.hLogo)
	w.mux.HandleFunc("/api/password", w.screen(w.hMyPassword))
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
	w.mux.HandleFunc("/api/local/dock", w.local(w.hKeeperDock))
	w.mux.HandleFunc("/api/dock", w.screen(w.local(w.hDock)))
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

const sessionLife = 400 * 24 * time.Hour

func tokenKey(tok string) string {
	h := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(h[:])
}

func (w *Web) sessionsFile() string { return filepath.Join(w.app.paths.DataDir, "sessions.json") }

func (w *Web) loadSessions() {
	b, err := os.ReadFile(w.sessionsFile())
	if err != nil {
		return
	}
	m := map[string]*session{}
	if json.Unmarshal(b, &m) == nil {
		for k, v := range m {
			if v != nil && time.Now().Before(v.Expires) {
				w.sess[k] = v
			}
		}
	}
}

// saveSessionsLocked writes the signed-in browsers (token hashes only). w.mu must be held.
func (w *Web) saveSessionsLocked() {
	b, _ := json.Marshal(w.sess)
	tmp := w.sessionsFile() + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, w.sessionsFile())
	}
}

// current returns the signed-in user for this request, or nil.
func (w *Web) current(r *http.Request) *actor {
	c, err := r.Cookie("ps_session")
	if err != nil || c.Value == "" {
		return nil
	}
	k := tokenKey(c.Value)
	w.mu.Lock()
	s := w.sess[k]
	w.mu.Unlock()
	if s == nil || time.Now().After(s.Expires) {
		return nil
	}
	us := w.app.settings.Get().Users
	i := findUser(us, s.User)
	if i < 0 || us[i].Gen != s.Gen {
		w.mu.Lock()
		delete(w.sess, k)
		w.saveSessionsLocked()
		w.mu.Unlock()
		return nil
	}
	return &actor{Name: us[i].Name, Role: us[i].Role}
}

func (w *Web) signIn(rw http.ResponseWriter, r *http.Request, u User) {
	tok := randomHex(24)
	w.mu.Lock()
	if c, err := r.Cookie("ps_session"); err == nil {
		delete(w.sess, tokenKey(c.Value))
	}
	w.sess[tokenKey(tok)] = &session{User: u.Name, Gen: u.Gen, Expires: time.Now().Add(sessionLife)}
	w.saveSessionsLocked()
	w.mu.Unlock()
	http.SetCookie(rw, &http.Cookie{Name: "ps_session", Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: int(sessionLife.Seconds())})
}

// needsSetup is true until the built-in admin account has a password.
func (w *Web) needsSetup() bool { return findUser(w.app.settings.Get().Users, adminUser) < 0 }

func (w *Web) screenOK(r *http.Request) bool { return w.current(r) != nil }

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
		if !w.current(r).admin() {
			writeErr(rw, http.StatusUnauthorized, "Only an Admin login can do this.")
			return
		}
		h(rw, r)
	}
}

// control allows Host and Admin logins to stop, restart or reconnect the phones.
func (w *Web) control(h http.HandlerFunc) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		if !w.current(r).host() {
			writeErr(rw, http.StatusUnauthorized, "Only a Host or Admin login can do this.")
			return
		}
		h(rw, r)
	}
}

// canDevice1 says whether this login may put callers on Device 1 (on air) or take them off.
func (w *Web) canDevice1(r *http.Request) bool {
	a := w.current(r)
	return a.host() || (a != nil && !w.app.settings.Get().ScreenerNoDevice1)
}

const noDevice1 = "Your login can't put callers on Device 1 or take them off (Admin > Users)."

// onDevice1 says whether line n has a caller on Device 1.
func (w *Web) onDevice1(n int) bool {
	for _, l := range w.app.engine.Current().Lines {
		if l.N == n && l.State == StConnected && l.Device == DevDevice1 {
			return true
		}
	}
	return false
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
	if a := w.current(r); a != nil {
		return a.Name + " (" + roleLabel(a.Role) + ") at " + clientIP(r)
	}
	return "screen at " + clientIP(r)
}

func (w *Web) chatName(r *http.Request) string {
	if a := w.current(r); a != nil {
		return a.Name
	}
	return "Screen"
}

// ---------- session / login ----------

func (w *Web) hSession(rw http.ResponseWriter, r *http.Request) {
	st := w.app.settings.Get()
	a := w.current(r)
	out := map[string]any{
		"setup":    w.needsSetup(),
		"screenOK": a != nil,
		"local":    isLocal(r),
		"version":  Version,
		"accent":   st.Accent,
		"style":    st.Style,
		"logoVer":  st.LogoVer,
		"dockable": isLocal(r) && w.keeperAlive(),
		"dock":     st.Dock,
		"user":     "", "role": "", "admin": false, "host": false, "device1": false,
	}
	if a != nil {
		out["user"], out["role"], out["admin"], out["host"] = a.Name, a.Role, a.admin(), a.host()
		out["device1"] = a.host() || !st.ScreenerNoDevice1
	}
	writeJSON(rw, out)
}

func (w *Web) hLogin(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		User     string `json:"user"`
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
	u, ok := checkUser(w.app.settings.Get().Users, req.User, req.Password)
	if !ok {
		w.addFail(ip)
		w.app.log.User("Wrong username or password from %s (username %q)", ip, clean(req.User, 40))
		writeErr(rw, 401, "Wrong username or password.")
		return
	}
	w.signIn(rw, r, u)
	w.app.log.User("%s signed in at %s (%s)", u.Name, ip, roleLabel(u.Role))
	writeJSON(rw, map[string]bool{"ok": true})
}

func (w *Web) hLogout(rw http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie("ps_session"); err == nil {
		if a := w.current(r); a != nil {
			w.app.log.User("%s signed out at %s", a.Name, clientIP(r))
		}
		w.mu.Lock()
		delete(w.sess, tokenKey(c.Value))
		w.saveSessionsLocked()
		w.mu.Unlock()
	}
	http.SetCookie(rw, &http.Cookie{Name: "ps_session", Value: "", Path: "/", MaxAge: -1})
	writeJSON(rw, map[string]bool{"ok": true})
}

// hAdminSetup sets the built-in admin account's password on a fresh install (on the PC itself).
func (w *Web) hAdminSetup(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(rw, 400, err.Error())
		return
	}
	if !w.needsSetup() {
		writeErr(rw, 400, "The admin account is already set up.")
		return
	}
	if !isLocal(r) {
		writeErr(rw, 403, "Set the admin password on the Screener PC itself.")
		return
	}
	if len(req.Password) < 6 {
		writeErr(rw, 400, "Use at least 6 characters.")
		return
	}
	h, err := hashPassword(req.Password)
	if err != nil {
		writeErr(rw, 400, err.Error())
		return
	}
	u := User{Name: adminUser, Role: RoleAdmin, Hash: h, Builtin: true}
	var exists bool
	_ = w.app.settings.Update(func(s *Settings) {
		if findUser(s.Users, adminUser) >= 0 {
			exists = true
			return
		}
		s.Users = append([]User{u}, s.Users...)
		syncAdminHash(s)
	})
	if exists {
		writeErr(rw, 400, "The admin account is already set up.")
		return
	}
	w.signIn(rw, r, u)
	w.app.log.User("Admin account set up from %s", clientIP(r))
	writeJSON(rw, map[string]bool{"ok": true})
}

// hUsers lists, adds, edits and removes users (Admin only).
func (w *Web) hUsers(rw http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		st := w.app.settings.Get()
		writeJSON(rw, map[string]any{"users": userViews(st.Users), "screenerDevice1": !st.ScreenerNoDevice1})
		return
	}
	var req struct {
		Action          string `json:"action"`
		OldName         string `json:"oldName"`
		Name            string `json:"name"`
		Role            string `json:"role"`
		Password        string `json:"password"`
		ScreenerDevice1 bool   `json:"screenerDevice1"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(rw, 400, "bad request")
		return
	}
	me := w.current(r)
	var verr error
	err := w.app.settings.Update(func(s *Settings) {
		if req.Action == "options" {
			s.ScreenerNoDevice1 = !req.ScreenerDevice1
			return
		}
		if req.Action != "add" && strings.EqualFold(req.OldName, me.Name) && req.Role != "" && req.Role != RoleAdmin {
			verr = errors.New("You can't take Admin away from yourself. Sign in as another Admin to do that.")
			return
		}
		if req.Action == "delete" && strings.EqualFold(req.OldName, me.Name) {
			verr = errors.New("You can't remove the login you're using.")
			return
		}
		next := *s
		next.Users = append([]User(nil), s.Users...)
		if verr = applyUserChange(&next, req.Action, req.OldName, req.Name, req.Role, req.Password); verr == nil {
			s.Users = next.Users
			syncAdminHash(s)
		}
	})
	if verr != nil {
		writeErr(rw, 400, verr.Error())
		return
	}
	if err != nil {
		writeErr(rw, 500, "Couldn't save: "+err.Error())
		return
	}
	switch req.Action {
	case "options":
		w.app.log.User("%s set Screeners can use Device 1: %v", w.who(r), req.ScreenerDevice1)
	case "add":
		w.app.log.User("%s added user %q (%s)", w.who(r), req.Name, roleLabel(req.Role))
	case "delete":
		w.app.log.User("%s removed user %q", w.who(r), req.OldName)
	default:
		w.app.log.User("%s changed user %q (role %q, new password %v)", w.who(r), req.OldName, req.Role, req.Password != "")
	}
	writeJSON(rw, map[string]bool{"ok": true})
}

// hMyPassword lets anyone signed in change their own password.
func (w *Web) hMyPassword(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		Old string `json:"old"`
		New string `json:"new"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(rw, 400, "bad request")
		return
	}
	a := w.current(r)
	if _, ok := checkUser(w.app.settings.Get().Users, a.Name, req.Old); !ok {
		w.addFail(clientIP(r))
		writeErr(rw, 401, "Your current password is wrong.")
		return
	}
	var verr error
	_ = w.app.settings.Update(func(s *Settings) {
		next := *s
		next.Users = append([]User(nil), s.Users...)
		if verr = applyUserChange(&next, "edit", a.Name, "", "", req.New); verr == nil {
			s.Users = next.Users
			syncAdminHash(s)
		}
	})
	if verr != nil {
		writeErr(rw, 400, verr.Error())
		return
	}
	// Keep this browser signed in with the new password.
	us := w.app.settings.Get().Users
	if i := findUser(us, a.Name); i >= 0 {
		w.signIn(rw, r, us[i])
	}
	w.app.log.User("%s changed their password", w.who(r))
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
			// Heartbeat: the latest snapshot with a fresh clock. The engine only sends
			// snapshots when something changes, and the screen uses this to know it is
			// still connected and to keep its call timers in step with this PC.
			s := w.app.engine.Current()
			s.Now = nowMs()
			b, _ := json.Marshal(s)
			if _, err := fmt.Fprintf(rw, "data: %s\n\n", b); err != nil {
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
	if (req.Device == DevDevice1 || w.onDevice1(req.N)) && !w.canDevice1(r) {
		writeErr(rw, 403, noDevice1)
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
	if req.Device == DevDevice1 && !w.canDevice1(r) {
		writeErr(rw, 403, noDevice1)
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
	if ((req.N > 0 && w.onDevice1(req.N)) || (req.N <= 0 && req.Device == DevDevice1)) && !w.canDevice1(r) {
		writeErr(rw, 403, noDevice1)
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
	if req.Device == DevDevice1 && !w.canDevice1(r) {
		writeErr(rw, 403, noDevice1)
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
	case "style":
		var in struct {
			Style string `json:"style"`
		}
		if verr = json.Unmarshal(req.Data, &in); verr == nil {
			if in.Style != "" && in.Style != "studio" && in.Style != "tiles" && in.Style != "desk" {
				verr = errors.New("Unknown style.")
			}
			next.Style = in.Style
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

func (w *Web) logoFile() string { return filepath.Join(w.app.paths.DataDir, "public", "logo") }

// hLogo sends the station logo (shown on the login screen too, so no sign-in needed).
func (w *Web) hLogo(rw http.ResponseWriter, r *http.Request) {
	b, err := os.ReadFile(w.logoFile())
	if err != nil {
		http.NotFound(rw, r)
		return
	}
	rw.Header().Set("Content-Type", http.DetectContentType(b))
	rw.Header().Set("Cache-Control", "max-age=31536000, immutable") // the URL changes with each new logo
	_, _ = rw.Write(b)
}

// hSetLogo saves a new station logo (PNG, JPEG or WebP, base64) or removes it.
func (w *Web) hSetLogo(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		Data string `json:"data"` // base64; empty removes the logo
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 3<<20)).Decode(&req); err != nil || r.Method != http.MethodPost {
		writeErr(rw, 400, "The picture is too big. Use one under 1 MB.")
		return
	}
	if req.Data == "" {
		_ = os.Remove(w.logoFile())
		_ = w.app.settings.Update(func(s *Settings) { s.LogoVer = 0 })
		w.app.log.User("%s removed the station logo", w.who(r))
		w.app.engine.post(w.app.engine.publish)
		writeJSON(rw, map[string]bool{"ok": true})
		return
	}
	if i := strings.Index(req.Data, ","); strings.HasPrefix(req.Data, "data:") && i > 0 {
		req.Data = req.Data[i+1:]
	}
	b, err := base64.StdEncoding.DecodeString(req.Data)
	if err != nil || len(b) == 0 {
		writeErr(rw, 400, "That file couldn't be read.")
		return
	}
	if len(b) > 1<<20 {
		writeErr(rw, 400, "The picture is too big. Use one under 1 MB.")
		return
	}
	switch http.DetectContentType(b) {
	case "image/png", "image/jpeg", "image/webp":
	default:
		writeErr(rw, 400, "Use a PNG, JPG or WebP picture.")
		return
	}
	_ = os.MkdirAll(filepath.Dir(w.logoFile()), 0o755)
	tmp := w.logoFile() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		writeErr(rw, 500, "Couldn't save the logo: "+err.Error())
		return
	}
	if err := os.Rename(tmp, w.logoFile()); err != nil {
		writeErr(rw, 500, "Couldn't save the logo: "+err.Error())
		return
	}
	_ = w.app.settings.Update(func(s *Settings) { s.LogoVer = time.Now().UnixMilli() })
	w.app.log.User("%s set a new station logo (%d KB)", w.who(r), (len(b)+1023)/1024)
	w.app.engine.post(w.app.engine.publish)
	writeJSON(rw, map[string]bool{"ok": true})
}

func (w *Web) hAccountOpen(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		ID   string `json:"id"`
		Open bool   `json:"open"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(rw, 400, "bad request")
		return
	}
	w.result(rw, w.app.engine.SetAccountOpen(req.ID, req.Open, w.who(r)))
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
	if !w.canDevice1(r) {
		writeErr(rw, 403, noDevice1)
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

// ---------- docked mode ----------
// The service can't move windows (it runs outside the desktop), so "Screener.exe open" keeps
// running next to the Screener window as a small "window keeper". It asks for the dock setting
// twice a second and docks or undocks the window. The dock button only shows on this PC, while
// the keeper is running.

var dockHeights = map[string]int{"small": 190, "medium": 260, "large": 360}

func (w *Web) keeperAlive() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return time.Since(w.keeperSeen) < 5*time.Second
}

// hKeeperDock: GET from the window keeper. Returns the dock setting and its height in pixels
// (at 100% Windows scaling).
func (w *Web) hKeeperDock(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	w.keeperSeen = time.Now()
	w.mu.Unlock()
	d := w.app.settings.Get().Dock
	writeJSON(rw, map[string]any{"dock": d, "height": dockHeights[d]})
}

// hDock: POST {dock} from the screen on this PC.
func (w *Web) hDock(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(rw, map[string]any{"dock": w.app.settings.Get().Dock, "dockable": w.keeperAlive()})
		return
	}
	var req struct {
		Dock string `json:"dock"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(rw, 400, "bad request")
		return
	}
	if _, ok := dockHeights[req.Dock]; !ok && req.Dock != "" {
		writeErr(rw, 400, "bad request")
		return
	}
	if err := w.app.settings.Update(func(s *Settings) { s.Dock = req.Dock }); err != nil {
		writeErr(rw, 500, err.Error())
		return
	}
	if req.Dock == "" {
		w.app.log.User("Screener window undocked")
	} else {
		w.app.log.User("Screener window docked to the top of the screen (%s)", req.Dock)
	}
	writeJSON(rw, map[string]any{"ok": true, "dock": req.Dock})
}
