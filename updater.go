package main

// In-app updates from GitHub Releases.
//
// Screener only contacts GitHub when an admin clicks "Check for updates" or "Install"; never in
// the background. A release carries a small update package (Screener-update-X.Y.Z.zip) holding
// Screener.exe and a manifest with the SHA-256 of every program file. Installing:
//   1. download the package and check its SHA-256 (from GitHub's asset digest or a .sha256 file)
//   2. unpack it to data\updates\stage-X.Y.Z and check every file against the manifest
//   3. run the new Screener.exe once ("version") to prove it starts on this PC
//   4. start the new exe as a helper ("apply-update"), which stops the service, saves the files it
//      replaces to data\updates\backup-<old version>, copies the new ones in, starts the service and
//      waits for the new version to answer. If it doesn't within 2 minutes, it puts the saved files
//      back and starts the old version again.
// Settings, SIP accounts, call history, directory and logs live in the data folder and are never
// touched. Each backup can be put back later without downloading anything.

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// UpdateRepo is the GitHub "owner/name" the releases come from. Set at build time with
// -ldflags "-X main.UpdateRepo=owner/name".
var UpdateRepo = ""

const exeName = "Screener.exe"

type UpdateManifest struct {
	Version string            `json:"version"`
	Files   map[string]string `json:"files"`   // every program file (relative path, forward slashes) -> sha256
	Payload []string          `json:"payload"` // the files included in this package
}

type ReleaseInfo struct {
	Version    string `json:"version"`
	Tag        string `json:"tag"`
	Name       string `json:"name"`
	Date       string `json:"date"`
	Notes      string `json:"notes"`
	Prerelease bool   `json:"prerelease"`
	Size       int64  `json:"size"`
	Installed  bool   `json:"installed"`
	Usable     bool   `json:"usable"`
	Why        string `json:"why,omitempty"`

	assetURL string
	digest   string
	sumURL   string
}

type UpdateResult struct {
	From    string `json:"from"`
	To      string `json:"to"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	Time    string `json:"time"`
}

type Updater struct {
	paths Paths
	log   *Logger
	mu    sync.Mutex
	busy  string
	rels  []ReleaseInfo
	http  *http.Client
	api   string // GitHub API base (changed by tests)
}

func NewUpdater(p Paths, lg *Logger) *Updater {
	api := "https://api.github.com"
	if v := os.Getenv("SCREENER_TEST_GITHUB_API"); v != "" && strings.HasPrefix(UpdateRepo, "test/") { // test builds only
		api = v
	}
	return &Updater{paths: p, log: lg, api: api,
		http: &http.Client{Timeout: 5 * time.Minute, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}}
}

func (u *Updater) dir() string { return filepath.Join(u.paths.DataDir, "updates") }

var verRe = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)

// cmpVer compares "1.2.3" style versions (-1, 0, 1). Unparseable versions sort first.
func cmpVer(a, b string) int {
	pa, pb := verRe.FindStringSubmatch(a), verRe.FindStringSubmatch(b)
	if pa == nil || pb == nil {
		return strings.Compare(a, b)
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

func (u *Updater) get(url string, accept string) (*http.Response, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Screener-updater")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := u.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, fmt.Errorf("GitHub answered %s", resp.Status)
	}
	return resp, nil
}

// Check asks GitHub for the list of releases. This is the only call that contacts GitHub besides Install.
func (u *Updater) Check() ([]ReleaseInfo, error) {
	if UpdateRepo == "" {
		return nil, errors.New("This build has no update source.")
	}
	resp, err := u.get(fmt.Sprintf("%s/repos/%s/releases?per_page=30", u.api, UpdateRepo), "application/vnd.github+json")
	if err != nil {
		return nil, fmt.Errorf("Couldn't reach GitHub: %v", err)
	}
	defer resp.Body.Close()
	var raw []struct {
		Tag        string `json:"tag_name"`
		Name       string `json:"name"`
		Body       string `json:"body"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Published  string `json:"published_at"`
		Assets     []struct {
			Name   string `json:"name"`
			URL    string `json:"browser_download_url"`
			Size   int64  `json:"size"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&raw); err != nil {
		return nil, fmt.Errorf("GitHub's answer couldn't be read: %v", err)
	}
	var out []ReleaseInfo
	for _, r := range raw {
		m := verRe.FindStringSubmatch(r.Tag)
		if r.Draft || m == nil {
			continue
		}
		v := fmt.Sprintf("%s.%s.%s", m[1], m[2], m[3])
		ri := ReleaseInfo{Version: v, Tag: r.Tag, Name: r.Name, Notes: r.Body, Prerelease: r.Prerelease, Installed: v == Version}
		if t, err := time.Parse(time.RFC3339, r.Published); err == nil {
			ri.Date = t.Local().Format("2006-01-02")
		}
		pkg := "Screener-update-" + v + ".zip"
		for _, a := range r.Assets {
			switch a.Name {
			case pkg:
				ri.assetURL, ri.Size, ri.digest = a.URL, a.Size, strings.TrimPrefix(a.Digest, "sha256:")
			case pkg + ".sha256":
				ri.sumURL = a.URL
			}
		}
		switch {
		case ri.assetURL == "":
			ri.Why = "No update package (install this one with its installer)."
		case ri.digest == "" && ri.sumURL == "":
			ri.Why = "No checksum published, so it can't be checked."
		default:
			ri.Usable = true
		}
		out = append(out, ri)
	}
	sort.Slice(out, func(i, j int) bool { return cmpVer(out[i].Version, out[j].Version) > 0 })
	u.mu.Lock()
	u.rels = out
	u.mu.Unlock()
	u.log.System("Checked GitHub for updates: %d release(s)", len(out))
	return out, nil
}

// Status is shown on the Updates page.
func (u *Updater) Status() map[string]any {
	u.mu.Lock()
	busy := u.busy
	u.mu.Unlock()
	var last *UpdateResult
	if b, err := os.ReadFile(filepath.Join(u.dir(), "last-update.json")); err == nil {
		var r UpdateResult
		if json.Unmarshal(b, &r) == nil {
			last = &r
		}
	}
	return map[string]any{"version": Version, "source": UpdateRepo, "busy": busy, "last": last, "saved": u.savedVersions()}
}

// savedVersions lists the earlier versions kept on this PC (no download needed to go back).
func (u *Updater) savedVersions() []string {
	out := []string{}
	ents, _ := os.ReadDir(u.dir())
	for _, e := range ents {
		if v, ok := strings.CutPrefix(e.Name(), "backup-"); ok && e.IsDir() && verRe.MatchString(v) && v != Version {
			if _, err := readManifest(filepath.Join(u.dir(), e.Name())); err == nil {
				out = append(out, v)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return cmpVer(out[i], out[j]) > 0 })
	return out
}

func sha256File(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func readManifest(dir string) (*UpdateManifest, error) {
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	var m UpdateManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	if !verRe.MatchString(m.Version) || len(m.Files) == 0 || len(m.Payload) == 0 {
		return nil, errors.New("manifest is incomplete")
	}
	return &m, nil
}

// safeRel accepts only plain relative paths like "Screener.exe" or "engine/mod/x.dll".
func safeRel(p string) bool {
	if p == "" || strings.Contains(p, "\\") || strings.HasPrefix(p, "/") || strings.Contains(p, ":") {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// checkStage verifies a staged (or saved) package: manifest, every payload file's hash, and that the
// program files it doesn't carry are already installed with the expected content.
func (u *Updater) checkStage(dir string) (*UpdateManifest, error) {
	m, err := readManifest(dir)
	if err != nil {
		return nil, fmt.Errorf("the package's file list is missing or damaged (%v)", err)
	}
	inPayload := map[string]bool{}
	for _, f := range m.Payload {
		want, ok := m.Files[f]
		if !ok || !safeRel(f) {
			return nil, fmt.Errorf("the package lists an unexpected file (%s)", f)
		}
		got, err := sha256File(filepath.Join(dir, filepath.FromSlash(f)))
		if err != nil || got != want {
			return nil, fmt.Errorf("%s in the package is damaged", f)
		}
		inPayload[f] = true
	}
	if !inPayload[exeName] {
		return nil, errors.New("the package has no Screener.exe")
	}
	for f, want := range m.Files {
		if inPayload[f] {
			continue
		}
		if !safeRel(f) {
			return nil, fmt.Errorf("the package lists an unexpected file (%s)", f)
		}
		got, err := sha256File(filepath.Join(u.paths.InstallDir, filepath.FromSlash(f)))
		if err != nil || got != want {
			return nil, fmt.Errorf("this update also needs a newer %s, which isn't in the update package. Use the full installer for this version", f)
		}
	}
	return m, nil
}

func (u *Updater) setBusy(s string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if s != "" && u.busy != "" {
		return false
	}
	u.busy = s
	return true
}

// Install downloads, checks and stages a release, then hands over to the helper that swaps the files.
func (u *Updater) Install(version string, pid int) error {
	if !u.setBusy("Downloading " + version) {
		return errors.New("An update is already in progress.")
	}
	defer u.setBusy("")
	u.mu.Lock()
	var rel *ReleaseInfo
	for i := range u.rels {
		if u.rels[i].Version == version {
			r := u.rels[i]
			rel = &r
		}
	}
	u.mu.Unlock()
	if rel == nil {
		return errors.New("Click Check for updates first.")
	}
	if !rel.Usable {
		return errors.New(rel.Why)
	}
	if version == Version {
		return fmt.Errorf("%s is already installed.", version)
	}
	if err := os.MkdirAll(u.dir(), 0o755); err != nil {
		return err
	}
	u.cleanup()
	u.log.System("Update: downloading Screener %s", version)
	want := rel.digest
	if want == "" {
		resp, err := u.get(rel.sumURL, "")
		if err != nil {
			return fmt.Errorf("Couldn't download the checksum: %v", err)
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		want = strings.ToLower(strings.Fields(string(b) + " x")[0])
	}
	if len(want) != 64 {
		return errors.New("The published checksum isn't valid.")
	}
	zipPath := filepath.Join(u.dir(), "Screener-update-"+version+".zip")
	if err := u.download(rel.assetURL, zipPath); err != nil {
		return fmt.Errorf("Download failed: %v", err)
	}
	if got, err := sha256File(zipPath); err != nil || got != want {
		os.Remove(zipPath)
		return errors.New("The download is damaged (checksum doesn't match). Nothing was changed.")
	}
	stage := filepath.Join(u.dir(), "stage-"+version)
	os.RemoveAll(stage)
	if err := unzipTo(zipPath, stage); err != nil {
		return fmt.Errorf("Couldn't unpack the update: %v", err)
	}
	os.Remove(zipPath)
	return u.applyStage(stage, version, pid)
}

// Restore puts back an earlier version saved on this PC.
func (u *Updater) Restore(version string, pid int) error {
	if !u.setBusy("Going back to " + version) {
		return errors.New("An update is already in progress.")
	}
	defer u.setBusy("")
	dir := filepath.Join(u.dir(), "backup-"+version)
	if !verRe.MatchString(version) {
		return errors.New("bad version")
	}
	return u.applyStage(dir, version, pid)
}

func (u *Updater) applyStage(stage, version string, pid int) error {
	m, err := u.checkStage(stage)
	if err != nil {
		return fmt.Errorf("Not installed: %v. Nothing was changed.", err)
	}
	if m.Version != version {
		return errors.New("The package holds a different version than expected. Nothing was changed.")
	}
	newExe := filepath.Join(stage, exeName)
	// Prove the new program starts on this PC before anything is stopped.
	out, err := runQuiet(newExe, 20*time.Second, "version")
	if err != nil || !strings.Contains(out, " "+version) {
		return fmt.Errorf("The new version didn't start on this PC (%v %s). Nothing was changed.", err, strings.TrimSpace(out))
	}
	// The helper is a copy of the version running now (known to work on this PC), so a faulty
	// new version can't break the switch-over or the way back.
	self, err := os.Executable()
	if err != nil {
		return err
	}
	helperDir := filepath.Join(u.dir(), "helper")
	os.RemoveAll(helperDir)
	if err := os.MkdirAll(helperDir, 0o755); err != nil {
		return err
	}
	helper := filepath.Join(helperDir, exeName)
	if err := copyProgFile(self, helper); err != nil {
		return err
	}
	u.log.System("Update: %s checked; handing over to the installer helper (Screener restarts now)", version)
	return startDetached(helper, "apply-update", u.paths.InstallDir, stage, strconv.Itoa(pid), strconv.Itoa(readPublic().Port))
}

func (u *Updater) download(url, dst string) error {
	resp, err := u.get(url, "application/octet-stream")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, io.LimitReader(resp.Body, 200<<20))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// cleanup removes old downloads and stages, and keeps the 3 newest backups.
func (u *Updater) cleanup() {
	ents, _ := os.ReadDir(u.dir())
	var backups []string
	for _, e := range ents {
		n := e.Name()
		switch {
		case strings.HasPrefix(n, "stage-"), strings.HasSuffix(n, ".zip"):
			os.RemoveAll(filepath.Join(u.dir(), n))
		case strings.HasPrefix(n, "backup-"):
			backups = append(backups, strings.TrimPrefix(n, "backup-"))
		}
	}
	sort.Slice(backups, func(i, j int) bool { return cmpVer(backups[i], backups[j]) > 0 })
	for i, v := range backups {
		if i >= 3 {
			os.RemoveAll(filepath.Join(u.dir(), "backup-"+v))
		}
	}
}

func unzipTo(zipPath, dst string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if !safeRel(f.Name) {
			return fmt.Errorf("unexpected path %q", f.Name)
		}
		p := filepath.Join(dst, filepath.FromSlash(f.Name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		w, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			rc.Close()
			return err
		}
		_, err = io.Copy(w, io.LimitReader(rc, 200<<20))
		rc.Close()
		if cerr := w.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func copyProgFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o755)
	if fi, err := in.Stat(); err == nil {
		mode = fi.Mode().Perm() | 0o600
	}
	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

func runQuiet(exe string, d time.Duration, args ...string) (string, error) {
	c := exec.Command(exe, args...)
	hideWindow(c)
	done := make(chan struct{})
	var out []byte
	var err error
	go func() { out, err = c.CombinedOutput(); close(done) }()
	select {
	case <-done:
		return string(out), err
	case <-time.After(d):
		if c.Process != nil {
			c.Process.Kill()
		}
		return "", errors.New("timed out")
	}
}

// ---------- the helper (runs as a separate process while the service is stopped) ----------

// applyUpdate swaps the program files: stop the service, save the files it replaces, copy in the new
// ones, start the service and wait for the new version. On any failure it puts the old files back.
func applyUpdate(installDir, stage string, pid, port int) {
	p := DefaultPaths()
	lg := NewLogger(p.Logs, false)
	m, err := readManifest(stage)
	if err != nil {
		lg.Error("Update helper: %v", err)
		return
	}
	from := currentInstalledVersion(installDir)
	res := UpdateResult{From: from, To: m.Version, Time: time.Now().Format("2006-01-02 15:04:05")}
	finish := func(ok bool, msg string) {
		res.OK, res.Message = ok, msg
		if ok {
			lg.System("Update: now running Screener %s (was %s)", m.Version, from)
		} else {
			lg.Error("Update to %s failed: %s", m.Version, msg)
		}
		b, _ := json.MarshalIndent(res, "", "  ")
		_ = os.WriteFile(filepath.Join(p.DataDir, "updates", "last-update.json"), b, 0o644)
	}
	lg.System("Update helper: installing %s over %s", m.Version, from)
	if err := stopScreener(pid); err != nil {
		finish(false, "Couldn't stop Screener: "+err.Error())
		_ = startScreener(installDir)
		return
	}
	backup := filepath.Join(p.DataDir, "updates", "backup-"+from)
	if verRe.MatchString(from) && from != m.Version {
		if err := saveBackup(installDir, backup, from, m); err != nil {
			finish(false, "Couldn't save the current version first: "+err.Error())
			_ = startScreener(installDir)
			return
		}
	} else {
		backup = ""
	}
	restore := func() {
		if backup == "" {
			return
		}
		bm, err := readManifest(backup)
		if err != nil {
			lg.Error("Update: the saved copy is unreadable: %v", err)
			return
		}
		for _, f := range bm.Payload {
			if err := retry(func() error {
				return copyProgFile(filepath.Join(backup, filepath.FromSlash(f)), filepath.Join(installDir, filepath.FromSlash(f)))
			}); err != nil {
				lg.Error("Update: couldn't put back %s: %v", f, err)
			}
		}
	}
	for _, f := range m.Payload {
		if err := retry(func() error {
			return copyProgFile(filepath.Join(stage, filepath.FromSlash(f)), filepath.Join(installDir, filepath.FromSlash(f)))
		}); err != nil {
			restore()
			_ = startScreener(installDir)
			finish(false, fmt.Sprintf("Couldn't replace %s (%v). The previous version was put back.", f, err))
			return
		}
	}
	if err := startScreener(installDir); err == nil {
		if waitVersion(lg, port, m.Version, 3*time.Minute) {
			setInstalledVersion(m.Version)
			finish(true, "Updated to "+m.Version+".")
			return
		}
	}
	lg.Error("Update: %s didn't come up; putting %s back", m.Version, from)
	_ = stopScreener(0)
	restore()
	_ = startScreener(installDir)
	if waitVersion(lg, port, from, 3*time.Minute) {
		finish(false, fmt.Sprintf("%s didn't start properly, so %s was put back. Your settings were not changed.", m.Version, from))
	} else {
		finish(false, fmt.Sprintf("%s didn't start properly, and %s didn't come back either. Run the installer for %s.", m.Version, from, from))
	}
}

func retry(f func() error) error {
	var err error
	for i := 0; i < 20; i++ {
		if err = f(); err == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return err
}

// saveBackup copies the installed files that the update will replace, plus a manifest describing
// them, so they can be put back (now on failure, or later from the Updates page).
func saveBackup(installDir, backup, version string, m *UpdateManifest) error {
	tmp := backup + ".tmp"
	os.RemoveAll(tmp)
	bm := UpdateManifest{Version: version, Files: map[string]string{}}
	// The backup describes every program file as installed now, so putting it back later is checked too.
	for f := range m.Files {
		if h, err := sha256File(filepath.Join(installDir, filepath.FromSlash(f))); err == nil {
			bm.Files[f] = h
		}
	}
	for _, f := range m.Payload {
		src := filepath.Join(installDir, filepath.FromSlash(f))
		if !fileExists(src) {
			continue
		}
		if err := copyProgFile(src, filepath.Join(tmp, filepath.FromSlash(f))); err != nil {
			return err
		}
		bm.Payload = append(bm.Payload, f)
	}
	b, _ := json.MarshalIndent(bm, "", "  ")
	if err := os.WriteFile(filepath.Join(tmp, "manifest.json"), b, 0o644); err != nil {
		return err
	}
	os.RemoveAll(backup)
	return os.Rename(tmp, backup)
}

func currentInstalledVersion(installDir string) string {
	out, err := runQuiet(filepath.Join(installDir, exeName), 20*time.Second, "version")
	if err != nil {
		return "unknown"
	}
	f := strings.Fields(out)
	if len(f) > 0 && verRe.MatchString(f[len(f)-1]) {
		return f[len(f)-1]
	}
	return "unknown"
}

// waitVersion waits until the Screener service is answering as version. It asks the screen
// (127.0.0.1, then ::1) and, if that doesn't answer, reads the note the service writes once its
// screen is up (public/running.json), together with the service state.
func waitVersion(lg *Logger, port int, version string, d time.Duration) bool {
	since := time.Now()
	deadline := since.Add(d)
	last := ""
	for time.Now().Before(deadline) {
		var errs []string
		for _, h := range localHosts {
			var st struct {
				Version string `json:"version"`
			}
			err := localCallHost(h, port, "GET", "/api/local/status", nil, &st)
			if err == nil && st.Version == version {
				lg.System("Update helper: %s is answering on %s", version, h)
				return true
			}
			if err == nil {
				err = fmt.Errorf("answered as %q", st.Version)
			}
			errs = append(errs, h+": "+err.Error())
		}
		if ri, ok := readRunning(); ok && ri.Version == version && ri.Started >= since.Add(-5*time.Second).UnixMilli() && screenerRunning() {
			lg.System("Update helper: %s is running (service running, screen up on port %d)", version, ri.Port)
			return true
		}
		if s := strings.Join(errs, "; "); s != last {
			lg.System("Update helper: waiting for %s (%s)", version, s)
			last = s
		}
		time.Sleep(time.Second)
	}
	return false
}

// runningInfo is written by the service once its screen is listening.
type runningInfo struct {
	Version string `json:"version"`
	Pid     int    `json:"pid"`
	Port    int    `json:"port"`
	Started int64  `json:"started"` // Unix ms
}

func runningFile() string { return filepath.Join(DefaultPaths().DataDir, "public", "running.json") }

func readRunning() (runningInfo, bool) {
	var ri runningInfo
	b, err := os.ReadFile(runningFile())
	if err != nil || json.Unmarshal(b, &ri) != nil {
		return ri, false
	}
	return ri, true
}

func writeRunning(port int) {
	b, _ := json.Marshal(runningInfo{Version: Version, Pid: os.Getpid(), Port: port, Started: time.Now().UnixMilli()})
	_ = os.MkdirAll(filepath.Dir(runningFile()), 0o755)
	_ = os.WriteFile(runningFile(), b, 0o644)
}
