package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	StIdle      = "idle"
	StRinging   = "ringing"
	StDialing   = "dialing"
	StConnected = "connected"
	StHeld      = "held"

	DevHandset = "handset"
	DevDevice1 = "device1"
)

var devNames = map[string]string{DevHandset: "Handset", DevDevice1: "Device 1"}

type Line struct {
	N            int    `json:"n"`
	Label        string `json:"label"`
	ProviderID   string `json:"providerId"`
	ProviderName string `json:"providerName"`
	Closed       bool   `json:"closed"`   // no new incoming calls: closed by the user, or account not set up
	NotSetUp     bool   `json:"notSetUp"` // its SIP account has no server or login yet
	Test         bool   `json:"test"`     // a test call made inside Screener (Admin > Test calls)
	idx          int    // 1-based position among its account's lines
	userClosed   bool   // closed with Close line
	State        string `json:"state"`
	Device       string `json:"device"`
	Number       string `json:"number"`
	Name         string `json:"name"`
	Point        string `json:"point"`
	Location     string `json:"location"`
	Direction    string `json:"direction"`
	StateSince   int64  `json:"stateSince"`
	CallStart    int64  `json:"callStart"`
	Calls        int    `json:"calls"`            // earlier incoming calls from this number (call history)
	Flag         string `json:"flag"`             // from the directory: Regular, Prize winner, Alert, Banned
	Note         string `json:"note"`             // from the directory
	Queue        int    `json:"queue"`            // place in the Next caller order (0 = not in it)
	Failed       string `json:"failed,omitempty"` // why the last outgoing call on this line did not connect
	FailedNumber string `json:"failedNumber,omitempty"`
	FailedAt     int64  `json:"failedAt,omitempty"`

	uuid         string
	target       string // device to use when an outgoing call is answered
	ringOrder    int64
	callerIDName string
	answered     bool
	dropping     bool // Drop call was used, so a hangup while dialing is not a failure
}

type DeviceView struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Sub    string `json:"sub"`
	Status string `json:"status"`
	OK     bool   `json:"ok"`
	Line   int    `json:"line"`  // first caller on the device (0 = none)
	Lines  []int  `json:"lines"` // every caller on the device
}

type ProviderView struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	OK     bool   `json:"ok"`
}

type Alert struct {
	ID     int64  `json:"id"`
	Text   string `json:"text"`
	Sticky bool   `json:"sticky,omitempty"`
}

type Snapshot struct {
	Now          int64          `json:"now"`
	EngineState  string         `json:"engineState"`
	EngineDetail string         `json:"engineDetail"`
	PhonesOff    bool           `json:"phonesOff"`
	Lines        []Line         `json:"lines"`
	Devices      []DeviceView   `json:"devices"`
	Providers    []ProviderView `json:"providers"`
	SIPSummary   string         `json:"sipSummary"`
	SIPOK        bool           `json:"sipOk"`
	AudioLocked  bool           `json:"audioLocked"`
	Alerts       []Alert        `json:"alerts"`
	Version      string         `json:"version"`
	Accent       string         `json:"accent"`
	Style        string         `json:"style"`
	LogoVer      int64          `json:"logoVer"`
	Recoveries   []string       `json:"recoveries"` // what Screener fixed by itself (newest last)
}

// Engine owns the phone engine process and all call state. All state changes run on one goroutine (the "actor").
type Engine struct {
	paths    Paths
	settings *SettingsStore
	log      *Logger

	cmds chan func()

	// actor-owned state
	esl         *ESL
	lines       []*Line
	state       string
	detail      string
	provStatus  map[string]string
	hsStatus    string
	hsUUID      string
	hsUp        bool
	dev1UUID    string
	dev1Up      bool
	dev1Err     string
	mohUUID     string
	mohUp       bool
	mohErr      string
	jobs        map[string]func(ok bool, body string)
	alerts      []Alert
	alertSeq    int64
	ringSeq     int64
	testSeq     int
	lineTesting bool
	callers     *CallerStore
	recoveries  []string
	gwDown      map[string]time.Time // provider -> when it stopped being registered
	gwKick      map[string]time.Time // provider -> when Screener last asked it to sign in again
	providerIPs map[string]map[string]bool

	// supervisor
	wake     chan string
	stopOnce sync.Once
	stopCh   chan struct{}
	stopped  chan struct{}

	subMu   sync.Mutex
	subs    map[chan Snapshot]struct{}
	last    Snapshot
	lastKey []byte // last snapshot as JSON without its clock, to skip sending repeats
}

func NewEngine(p Paths, st *SettingsStore, lg *Logger) *Engine {
	e := &Engine{
		paths: p, settings: st, log: lg,
		cmds:        make(chan func(), 1024),
		provStatus:  map[string]string{},
		jobs:        map[string]func(bool, string){},
		wake:        make(chan string, 8),
		stopCh:      make(chan struct{}),
		stopped:     make(chan struct{}),
		subs:        map[chan Snapshot]struct{}{},
		state:       "starting",
		providerIPs: map[string]map[string]bool{},
		gwDown:      map[string]time.Time{},
		gwKick:      map[string]time.Time{},
	}
	e.callers = NewCallerStore(p.DataDir)
	if e.callers.loadErr != "" {
		lg.Error("Call history / directory could not be read fully: %s", e.callers.loadErr)
	}
	e.rebuildLines()
	return e
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func nowMs() int64 { return time.Now().UnixMilli() }

// ---------- actor plumbing ----------

func (e *Engine) Start() {
	go e.actorLoop()
	go e.supervise()
}

func (e *Engine) actorLoop() {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case f := <-e.cmds:
			func() {
				defer func() {
					if r := recover(); r != nil {
						e.log.Error("Internal error (recovered): %v", r)
					}
				}()
				f()
			}()
			e.publish()
		case <-tick.C:
			e.poll()
			e.publish()
		case <-e.stopped:
			return
		}
	}
}

// do runs f on the actor and waits for its result.
func (e *Engine) do(f func() error) error {
	res := make(chan error, 1)
	select {
	case e.cmds <- func() { res <- f() }:
	case <-time.After(5 * time.Second):
		return errors.New("The phone system is busy. Try again.")
	}
	select {
	case err := <-res:
		return err
	case <-time.After(30 * time.Second):
		return errors.New("The phone system did not respond in time.")
	}
}

func (e *Engine) post(f func()) {
	select {
	case e.cmds <- f:
	default:
		e.log.Error("Event queue full; an event was skipped")
	}
}

func (e *Engine) Subscribe() (chan Snapshot, func()) {
	ch := make(chan Snapshot, 4)
	e.subMu.Lock()
	e.subs[ch] = struct{}{}
	last := e.last
	e.subMu.Unlock()
	ch <- last
	return ch, func() {
		e.subMu.Lock()
		delete(e.subs, ch)
		e.subMu.Unlock()
	}
}

func (e *Engine) Current() Snapshot {
	e.subMu.Lock()
	defer e.subMu.Unlock()
	return e.last
}

func (e *Engine) publish() {
	s := e.snapshot()
	// Most commands and the 5-second check change nothing on screen. Only send a
	// snapshot to the screens when something in it changed (the clock aside);
	// the events stream re-sends the latest one every few seconds as a heartbeat.
	k := s
	k.Now = 0
	key, err := json.Marshal(k)
	e.subMu.Lock()
	defer e.subMu.Unlock()
	e.last = s
	if err == nil && e.lastKey != nil && bytes.Equal(key, e.lastKey) {
		return
	}
	e.lastKey = key
	for ch := range e.subs {
		select {
		case ch <- s:
		default:
			// slow screen: drop the oldest and send the newest
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- s:
			default:
			}
		}
	}
}

// recovered notes something Screener fixed by itself. It shows quietly on the screen (no sound).
func (e *Engine) recovered(format string, a ...any) {
	msg := time.Now().Format("3:04 PM") + ": " + fmt.Sprintf(format, a...)
	e.log.System("AUTO-RECOVERY %s", msg)
	e.recoveries = append(e.recoveries, msg)
	if len(e.recoveries) > 8 {
		e.recoveries = e.recoveries[len(e.recoveries)-8:]
	}
	e.alert("%s", msg)
}

func (e *Engine) alert(format string, a ...any) { e.addAlert(false, format, a...) }

// alertSticky is an alert that stays on screen until someone closes it.
func (e *Engine) alertSticky(format string, a ...any) { e.addAlert(true, format, a...) }

func (e *Engine) addAlert(sticky bool, format string, a ...any) {
	e.alertSeq++
	e.alerts = append(e.alerts, Alert{ID: e.alertSeq, Text: fmt.Sprintf(format, a...), Sticky: sticky})
	if len(e.alerts) > 10 {
		e.alerts = e.alerts[len(e.alerts)-10:]
	}
}

func (e *Engine) snapshot() Snapshot {
	s := e.settings.Get()
	snap := Snapshot{Now: nowMs(), EngineState: e.state, EngineDetail: e.detail, PhonesOff: s.PhonesOff, Version: Version, Accent: s.Accent, Style: s.Style, LogoVer: s.LogoVer}
	for _, l := range e.lines {
		snap.Lines = append(snap.Lines, *l)
		if l.State == StConnected && l.Device == DevDevice1 {
			snap.AudioLocked = true
		}
	}
	running := e.state == "running"
	hs := DeviceView{ID: DevHandset, Name: "Handset", Sub: "SIP phone"}
	if !s.Handset.Enabled {
		hs.Status = "Disabled"
	} else if !running {
		hs.Status = "Phone system stopped"
	} else {
		hs.Status = e.hsStatus
		hs.OK = e.hsStatus == "Registered"
	}
	d1 := DeviceView{ID: DevDevice1, Name: "Device 1", Sub: s.Audio.Device1.Output}
	if !s.Audio.Device1.Enabled {
		d1.Status = "Disabled"
	} else if !dev1Configured(s) {
		d1.Status = "Not set up (choose sound channels in Admin > Audio)"
	} else if !running {
		d1.Status = "Phone system stopped"
	} else if e.dev1Up {
		d1.Status, d1.OK = "Ready", true
	} else {
		d1.Status = "Audio not connected"
		if e.dev1Err != "" {
			d1.Status += ": " + e.dev1Err
		}
	}
	for _, l := range e.lines {
		if l.State == StConnected {
			if l.Device == DevHandset {
				hs.Line = l.N
				hs.Lines = append(hs.Lines, l.N)
			} else if l.Device == DevDevice1 {
				if d1.Line == 0 {
					d1.Line = l.N
				}
				d1.Lines = append(d1.Lines, l.N)
			}
		}
	}
	snap.Devices = []DeviceView{hs, d1}
	okCount, total := 0, 0
	for _, p := range s.Providers {
		pv := ProviderView{ID: p.ID, Name: p.Name}
		switch {
		case !p.Enabled:
			pv.Status = "Disabled"
		case strings.TrimSpace(p.Server) == "" || strings.TrimSpace(p.Username) == "":
			pv.Status = "Not set up"
			total++
		case !running:
			pv.Status = "Phone system stopped"
			total++
		default:
			total++
			pv.Status = e.provStatus[p.ID]
			if pv.Status == "" {
				pv.Status = "Signing in..."
			}
			pv.OK = pv.Status == "Registered"
			if pv.OK {
				okCount++
			}
		}
		snap.Providers = append(snap.Providers, pv)
	}
	switch {
	case s.PhonesOff:
		snap.SIPSummary = "Phones off"
	case !running:
		snap.SIPSummary = "SIP: " + strings.Title(e.state)
	case total == 0:
		snap.SIPSummary = "SIP: Not set up"
	case okCount == total:
		snap.SIPSummary, snap.SIPOK = "SIP: Registered", true
	default:
		snap.SIPSummary = fmt.Sprintf("SIP: %d of %d registered", okCount, total)
	}
	snap.Alerts = append([]Alert{}, e.alerts...)
	snap.Recoveries = append([]string{}, e.recoveries...)
	return snap
}

// ---------- lines ----------

func (e *Engine) rebuildLines() {
	s := e.settings.Get()
	old := map[int]*Line{}
	for _, l := range e.lines {
		old[l.N] = l
	}
	var lines []*Line
	n := 0
	for _, p := range s.Providers {
		if !p.Enabled {
			continue
		}
		for i := 0; i < p.Lines; i++ {
			n++
			l := &Line{N: n, Label: p.LineLabel, ProviderID: p.ID, ProviderName: p.Name, State: StIdle, StateSince: nowMs()}
			if o, ok := old[n]; ok && o.State != StIdle && o.ProviderID == p.ID {
				l = o
				l.Label, l.ProviderName = p.LineLabel, p.Name
			}
			l.idx = i + 1
			l.NotSetUp = strings.TrimSpace(p.Server) == "" || strings.TrimSpace(p.Username) == ""
			l.userClosed = containsInt(p.ClosedLines, i+1)
			l.Closed = l.NotSetUp || l.userClosed
			lines = append(lines, l)
		}
	}
	e.lines = lines
}

func (e *Engine) line(n int) (*Line, error) {
	for _, l := range e.lines {
		if l.N == n {
			return l, nil
		}
	}
	return nil, fmt.Errorf("There is no line %d.", n)
}

func (e *Engine) lineByUUID(u string) *Line {
	if u == "" {
		return nil
	}
	for _, l := range e.lines {
		if l.uuid == u {
			return l
		}
	}
	return nil
}

// onDeviceAll lists every caller on a device. Device 1 can have several callers at once.
func (e *Engine) onDeviceAll(dev string) []*Line {
	var out []*Line
	for _, l := range e.lines {
		if l.State == StConnected && l.Device == dev {
			out = append(out, l)
		}
	}
	return out
}

func (e *Engine) onDevice(dev string) *Line {
	for _, l := range e.lines {
		if l.State == StConnected && l.Device == dev {
			return l
		}
	}
	return nil
}

func (e *Engine) setState(l *Line, st, dev string) {
	l.State, l.Device, l.StateSince = st, dev, nowMs()
}

func (e *Engine) clearLine(l *Line) {
	*l = Line{N: l.N, Label: l.Label, ProviderID: l.ProviderID, ProviderName: l.ProviderName, Closed: l.Closed, NotSetUp: l.NotSetUp, idx: l.idx, userClosed: l.userClosed, State: StIdle, StateSince: nowMs()}
}

func (e *Engine) api(cmd string) (string, error) {
	if e.esl == nil {
		return "", errors.New("The phone system is not running.")
	}
	return e.esl.API(cmd)
}

func (e *Engine) needRunning() error {
	if e.settings.Get().PhonesOff {
		return errors.New("The phones are off. Turn them on first.")
	}
	if e.esl == nil || e.state != "running" {
		return errors.New("The phone system is not running right now.")
	}
	return nil
}

// ---------- user actions (called from the web server) ----------

func (e *Engine) ClickLine(n int, dev, who string) error { return e.clickLine(n, dev, false, who) }

// clickLine: with move (the device icons on a line), a caller already on another device moves to
// dev instead of going to hold; clicking the device they're on still puts them on hold.
func (e *Engine) clickLine(n int, dev string, move bool, who string) error {
	return e.do(func() error {
		if err := e.needRunning(); err != nil {
			return err
		}
		l, err := e.line(n)
		if err != nil {
			return err
		}
		switch l.State {
		case StRinging, StHeld:
			return e.connect(l, dev, who)
		case StConnected:
			if move && l.Device != dev {
				return e.connect(l, dev, who)
			}
			return e.hold(l, who)
		case StDialing:
			return errors.New("Still dialing. Use Drop call to cancel.")
		}
		return nil
	})
}

func (e *Engine) AnswerNext(dev, who string) error {
	return e.do(func() error {
		if err := e.needRunning(); err != nil {
			return err
		}
		var best *Line
		for _, l := range e.lines {
			if l.State == StRinging && (best == nil || l.ringOrder < best.ringOrder) {
				best = l
			}
		}
		if best == nil {
			return errors.New("No line is ringing.")
		}
		return e.connect(best, dev, who)
	})
}

func (e *Engine) Drop(n int, who string) error {
	return e.do(func() error {
		l, err := e.line(n)
		if err != nil {
			return err
		}
		if l.State == StIdle || l.uuid == "" {
			return fmt.Errorf("Line %d has no call.", n)
		}
		e.log.User("%s dropped line %d (%s)", who, l.N, l.Number)
		l.dropping = true
		if _, err := e.api("uuid_kill " + l.uuid + " NORMAL_CLEARING"); err != nil {
			// The call is already gone in the engine; free the line.
			e.log.Call("Line %d: drop found no call in the phone engine (%v); line cleared", l.N, err)
			e.finishCall(l, "dropped")
		}
		return nil
	})
}

func (e *Engine) DropDevice(dev, who string) error {
	var ns []int
	err := e.do(func() error {
		for _, l := range e.onDeviceAll(dev) {
			ns = append(ns, l.N)
		}
		if len(ns) == 0 {
			return fmt.Errorf("No call on %s.", devNames[dev])
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, n := range ns {
		if err := e.Drop(n, who); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) UpdateDetails(n int, name, point, location, who string) error {
	return e.do(func() error {
		l, err := e.line(n)
		if err != nil {
			return err
		}
		if l.State == StIdle {
			return nil
		}
		trim := func(s string, max int) string {
			s = strings.TrimSpace(s)
			if len(s) > max {
				s = s[:max]
			}
			return s
		}
		l.Name, l.Point, l.Location = trim(name, 80), trim(point, 400), trim(location, 80)
		return nil
	})
}

func (e *Engine) MakeCall(n int, number, dev, who string) error {
	return e.do(func() error {
		if err := e.needRunning(); err != nil {
			return err
		}
		s := e.settings.Get()
		var l *Line
		if n > 0 {
			var err error
			if l, err = e.line(n); err != nil {
				return err
			}
			if l.State != StIdle {
				return fmt.Errorf("Line %d is busy.", n)
			}
		} else {
			for _, x := range e.lines {
				if x.State == StIdle && !x.Closed {
					l = x
					break
				}
			}
			if l == nil {
				return errors.New("No free line to call out on.")
			}
		}
		if l.NotSetUp {
			return fmt.Errorf("Line %d's SIP account isn't set up yet.", l.N)
		}
		var prov *Provider
		for i := range s.Providers {
			if s.Providers[i].ID == l.ProviderID {
				prov = &s.Providers[i]
			}
		}
		if prov == nil {
			return errors.New("This line has no SIP account.")
		}
		dial, err := DialString(number, *prov, s.Location)
		if err != nil {
			return err
		}
		u := newUUID()
		cid := digitsOnly(prov.CallerID)
		if cid == "" {
			cid = digitsOnly(prov.Username)
		}
		vars := []string{"origination_uuid=" + u, fmt.Sprintf("ps_line=%d", l.N), "ignore_early_media=true",
			"originate_timeout=60", "hangup_after_bridge=false", "ps_outbound=true"}
		if cid != "" {
			vars = append(vars, "origination_caller_id_number="+cid, "origination_caller_id_name="+cid)
		}
		cmd := fmt.Sprintf("originate {%s}sofia/gateway/%s/%s &park()", strings.Join(vars, ","), prov.ID, dial)
		job, err := e.esl.BgAPI(cmd)
		if err != nil {
			return fmt.Errorf("Couldn't start the call: %v", err)
		}
		shown := InboundNumber(dial, true, "")
		e.clearLine(l)
		l.uuid, l.Number, l.Direction, l.target = u, shown, "out", dev
		l.Location = LocationFor(shown)
		if de, ok, n := e.callers.Lookup(shown); ok {
			l.Name, l.Flag, l.Note, l.Calls = de.Name, de.Flag, de.Note, n
			if de.Location != "" {
				l.Location = de.Location
			}
		}
		l.CallStart = nowMs()
		e.setState(l, StDialing, "")
		e.log.Call("Line %d (%s): %s is calling %s (dialed %s), will go to %s when answered", l.N, prov.Name, who, shown, dial, devNames[dev])
		e.jobs[job] = func(ok bool, body string) {
			if ok {
				return
			}
			if x := e.lineByUUID(u); x != nil && x.State == StDialing {
				reason := strings.TrimSpace(strings.TrimPrefix(body, "-ERR"))
				e.outboundFailed(x, reason, "", "")
			}
		}
		return nil
	})
}

// outboundFailed ends an outgoing call that never connected and tells everyone why:
// a message that stays on screen until closed, and a note on the line itself.
func (e *Engine) outboundFailed(l *Line, cause, sipCode, sipPhrase string) {
	why := failReason(cause, sipCode, sipPhrase)
	num := l.Number
	e.log.Call("Line %d: call to %s did not connect: %s [%s]", l.N, num, why, cause)
	e.alertSticky("Line %d: call to %s could not be completed. %s", l.N, num, why)
	short := "call failed: " + friendlyCause(cause) // the call history keeps 40 characters
	if sipCode != "" {
		short = "call failed: SIP " + sipCode
	}
	e.finishCall(l, short)
	l.Failed, l.FailedNumber, l.FailedAt = why, num, nowMs()
}

// failReason turns the phone engine's hangup cause and the SIP provider's answer into plain words.
func failReason(cause, code, phrase string) string {
	var why string
	switch code {
	case "400":
		why = "The SIP provider didn't understand the call request."
	case "401", "407":
		why = "The SIP provider wouldn't accept the login. Check the username and password in Tools > Admin > SIP Account."
	case "402":
		why = "The SIP provider says payment is required. Check the account balance."
	case "403":
		why = "The SIP provider refused the call. The account may not be allowed to call out, the caller ID may not be accepted, or the balance may be low."
	case "404", "604":
		why = "The number was not found. Check the number and try again."
	case "405", "501":
		why = "The SIP provider doesn't allow this kind of call."
	case "408":
		why = "The SIP provider didn't answer in time."
	case "410":
		why = "That number is no longer in service."
	case "480":
		why = "The number isn't available right now."
	case "484", "485":
		why = "The number is incomplete or in the wrong format."
	case "486", "600":
		why = "The line is busy."
	case "487":
		why = "No answer."
	case "488", "606":
		why = "The call couldn't agree on an audio format with the SIP provider."
	case "500", "502", "504":
		why = "The SIP provider had a problem connecting the call."
	case "503":
		why = "The SIP provider is unavailable or the account is out of call paths."
	case "603":
		why = "The call was declined."
	}
	if why == "" {
		switch c := friendlyCause(cause); c {
		case "":
			why = "The call ended before it was answered."
		case "normal clearing":
			why = "The other end hung up before answering."
		case "busy":
			why = "The line is busy."
		case "number not in service":
			why = "That number is not in service."
		case "rejected":
			why = "The call was rejected."
		default:
			why = strings.ToUpper(c[:1]) + c[1:] + "."
		}
	}
	if code != "" {
		why += " (SIP " + code
		if phrase != "" {
			why += " " + phrase
		}
		why += ")"
	}
	return why
}

func friendlyCause(c string) string {
	switch {
	case strings.Contains(c, "USER_BUSY"):
		return "busy"
	case strings.Contains(c, "NO_ANSWER"), strings.Contains(c, "NO_USER_RESPONSE"), strings.Contains(c, "ALLOTTED_TIMEOUT"):
		return "no answer"
	case strings.Contains(c, "UNALLOCATED_NUMBER"), strings.Contains(c, "INVALID_NUMBER"):
		return "number not in service"
	case strings.Contains(c, "CALL_REJECTED"):
		return "rejected"
	case strings.Contains(c, "ORIGINATOR_CANCEL"):
		return "cancelled"
	case strings.Contains(c, "GATEWAY_DOWN"), strings.Contains(c, "NETWORK_OUT_OF_ORDER"), strings.Contains(c, "DESTINATION_OUT_OF_ORDER"):
		return "the SIP provider could not be reached"
	case strings.Contains(c, "RECOVERY_ON_TIMER_EXPIRE"):
		return "the SIP provider didn't answer in time"
	case strings.Contains(c, "INCOMPATIBLE_DESTINATION"), strings.Contains(c, "BEARERCAPABILITY"):
		return "the call couldn't agree on an audio format with the SIP provider"
	case strings.Contains(c, "NO_ROUTE_DESTINATION"):
		return "the SIP provider has no route to that number"
	case strings.Contains(c, "SERVICE_UNAVAILABLE"), strings.Contains(c, "NORMAL_TEMPORARY_FAILURE"), strings.Contains(c, "SWITCH_CONGESTION"):
		return "the SIP provider is unavailable right now"
	case strings.Contains(c, "OUTGOING_CALL_BARRED"):
		return "the SIP provider doesn't allow outgoing calls on this account"
	}
	return strings.ToLower(strings.ReplaceAll(c, "_", " "))
}

// connect puts a ringing or held line on a device. The caller already on that device goes on hold.
func (e *Engine) connect(l *Line, dev, who string) error {
	s := e.settings.Get()
	var conf string
	switch dev {
	case DevHandset:
		if !s.Handset.Enabled {
			return errors.New("The Handset is disabled in settings.")
		}
		conf = confHandset + "@ps_hs"
	case DevDevice1:
		if !s.Audio.Device1.Enabled {
			return errors.New("Device 1 is disabled in Audio settings.")
		}
		if !dev1Configured(s) {
			return errors.New("Device 1 is not set up yet. Choose its sound channels in Tools > Admin > Audio.")
		}
		if !e.dev1Up {
			return errors.New("Device 1 audio isn't connected (see Tools > Admin > Check audio connections).")
		}
		conf = confDevice1 + "@ps_dev"
	default:
		return errors.New("Pick a device first (Handset or Device 1).")
	}
	if dev == DevHandset && !e.hsUp && e.hsUUID == "" {
		if err := e.callHandset(l); err != nil {
			return err
		}
	}
	if occ := e.onDevice(dev); dev == DevHandset && occ != nil && occ != l {
		// keep the handset off-hook: the next caller is about to take it
		if err := e.holdLine(occ, false); err != nil {
			e.log.Error("Line %d: could not hold before switching: %v", occ.N, err)
		} else {
			e.log.Call("Line %d put on hold (Line %d is taking %s)", occ.N, l.N, devNames[dev])
		}
	}
	wasRinging := l.State == StRinging
	wasDialing := l.State == StDialing
	fromHandset := l.State == StConnected && l.Device == DevHandset
	if wasRinging {
		if _, err := e.api("uuid_answer " + l.uuid); err != nil {
			return fmt.Errorf("Couldn't answer line %d: %v", l.N, err)
		}
		l.answered = true
	}
	if _, err := e.api(fmt.Sprintf("uuid_transfer %s conference:%s inline", l.uuid, conf)); err != nil {
		return fmt.Errorf("Couldn't move line %d to %s: %v", l.N, devNames[dev], err)
	}
	e.setState(l, StConnected, dev)
	_, _ = e.api(fmt.Sprintf("uuid_setvar %s ps_state connected_%s", l.uuid, dev))
	if l.Queue > 0 {
		l.Queue = 0
		e.renumberQueue()
	}
	verb := "resumed"
	if wasRinging {
		verb = "answered"
	} else if wasDialing {
		verb = "connected (outgoing call answered)"
	}
	e.log.Call("Line %d %s on %s by %s (%s)", l.N, verb, devNames[dev], who, l.Number)
	if fromHandset && dev != DevHandset {
		e.hangupHandsetIfIdle()
	}
	return nil
}

func (e *Engine) hold(l *Line, who string) error {
	if err := e.moveToHold(l); err != nil {
		return fmt.Errorf("Couldn't hold line %d: %v", l.N, err)
	}
	e.log.Call("Line %d held by %s (%s)", l.N, who, l.Number)
	return nil
}

func (e *Engine) moveToHold(l *Line) error { return e.holdLine(l, true) }

func (e *Engine) holdLine(l *Line, releaseHandset bool) error {
	wasHandset := releaseHandset && l.State == StConnected && l.Device == DevHandset
	if _, err := e.api(fmt.Sprintf("uuid_transfer %s conference:%s@ps_hold++flags{mute} inline", l.uuid, confHold)); err != nil {
		return err
	}
	e.setState(l, StHeld, "")
	_, _ = e.api(fmt.Sprintf("uuid_setvar %s ps_state held", l.uuid))
	if wasHandset {
		e.hangupHandsetIfIdle()
	}
	return nil
}

func (e *Engine) hangupHandsetIfIdle() {
	if e.onDevice(DevHandset) != nil || e.hsUUID == "" {
		return
	}
	u := e.hsUUID
	e.hsUUID, e.hsUp = "", false
	_, _ = e.api("uuid_kill " + u + " NORMAL_CLEARING")
}

// callHandset rings (auto-answers) the desk phone into the handset mixer.
func (e *Engine) callHandset(l *Line) error {
	s := e.settings.Get()
	contact, err := e.api(fmt.Sprintf("sofia_contact handset/%s@%s", s.Handset.User, handsetDomain(s)))
	if err != nil || contact == "" || strings.HasPrefix(contact, "error") {
		return errors.New("The Handset isn't registered.")
	}
	if i := strings.Index(contact, ","); i > 0 {
		contact = contact[:i] // more than one registration: use the first
	}
	u := newUUID()
	vars := []string{"origination_uuid=" + u, "ps_handset_leg=true", "ignore_early_media=true", "originate_timeout=25",
		"hangup_after_bridge=false", "origination_caller_id_name='Line " + fmt.Sprint(l.N) + "'", // quoted: a space would break the originate command
		"origination_caller_id_number=" + strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, l.Number)}
	if s.Handset.AutoAnswer {
		vars = append(vars, "sip_auto_answer=true")
	}
	cmd := fmt.Sprintf("originate {%s}%s &conference(%s@ps_hs)", strings.Join(vars, ","), contact, confHandset)
	job, err := e.esl.BgAPI(cmd)
	if err != nil {
		return fmt.Errorf("Couldn't call the Handset: %v", err)
	}
	e.hsUUID = u
	e.jobs[job] = func(ok bool, body string) {
		if ok || e.hsUUID != u {
			return
		}
		e.hsUUID, e.hsUp = "", false
		reason := strings.TrimSpace(strings.TrimPrefix(body, "-ERR"))
		e.log.SIP("Handset did not pick up (%s)", reason)
		if hl := e.onDevice(DevHandset); hl != nil {
			if err := e.moveToHold(hl); err == nil {
				e.log.Call("Line %d put on hold because the Handset did not pick up", hl.N)
			}
			e.alert("The Handset did not pick up (%s). Line %d is on hold.", friendlyCause(reason), hl.N)
		}
	}
	e.log.SIP("Calling the Handset for line %d", l.N)
	return nil
}

// ---------- events from the phone engine ----------

func (e *Engine) onEvent(ev Event) {
	e.post(func() { e.handleEvent(ev) })
}

func (e *Engine) handleEvent(ev Event) {
	switch ev.Name() {
	case "CHANNEL_PARK":
		e.onPark(ev)
	case "CHANNEL_ANSWER":
		u := ev.UUID()
		if u != "" && u == e.hsUUID {
			e.hsUp = true
			e.log.SIP("Handset picked up")
		}
	case "CHANNEL_HANGUP_COMPLETE":
		e.onHangup(ev)
	case "BACKGROUND_JOB":
		job := ev["Job-UUID"]
		if f, ok := e.jobs[job]; ok {
			delete(e.jobs, job)
			body := strings.TrimSpace(ev["_body"])
			f(strings.HasPrefix(body, "+OK"), body)
		}
	case "CUSTOM sofia::gateway_state":
		gw := ev["Gateway"]
		st := ev["State"]
		if gw != "" {
			e.setProviderState(gw, st, ev["Status"]+" "+ev["Phrase"])
		}
	case "CUSTOM sofia::register":
		if ev["profile-name"] == "handset" {
			if e.hsStatus != "Registered" {
				e.log.SIP("Handset registered from %s", ev["network-ip"])
			}
			e.hsStatus = "Registered"
		}
	case "CUSTOM sofia::unregister", "CUSTOM sofia::expire":
		if ev["profile-name"] == "handset" {
			e.log.SIP("Handset unregistered")
			e.hsStatus = "Not registered"
		}
	}
}

func (e *Engine) setProviderState(id, st, extra string) {
	status := map[string]string{
		"REGED": "Registered", "NOREG": "Registered", "UNREGED": "Not registered", "TRYING": "Signing in...",
		"REGISTER": "Signing in...", "FAILED": "Sign-in failed", "FAIL_WAIT": "Sign-in failed, retrying",
		"EXPIRED": "Sign-in expired", "UNREGISTER": "Signing out", "DOWN": "Unreachable",
	}[strings.ToUpper(st)]
	if status == "" {
		status = st
	}
	if e.provStatus[id] != status {
		name := id
		for _, p := range e.settings.Get().Providers {
			if p.ID == id {
				name = p.Name
			}
		}
		e.log.SIP("%s: %s (%s)%s", name, status, st, strings.TrimRight(" "+strings.TrimSpace(extra), " "))
		e.provStatus[id] = status
	}
}

func (e *Engine) providerForCall(ev Event) (string, string) {
	s := e.settings.Get()
	known := func(id string) bool {
		for _, p := range s.Providers {
			if p.ID == id && p.Enabled {
				return true
			}
		}
		return false
	}
	if ev.Var("ps_test") == "true" {
		// Only a call made inside the engine (loopback) can be a test call.
		if id := ev["Caller-Destination-Number"]; strings.HasPrefix(ev["Channel-Name"], "loopback/") && known(id) {
			return id, "test call"
		}
		return "", ""
	}
	if id := ev.Var("ps_provider"); known(id) {
		return id, "gateway"
	}
	if id := ev.Var("sip_gateway"); known(id) {
		return id, "gateway"
	}
	ip := ev.Var("sip_network_ip")
	for id, ips := range e.providerIPs {
		if ips[ip] && known(id) {
			return id, "server address " + ip
		}
	}
	to := digitsOnly(ev.Var("sip_to_user") + "")
	dest := digitsOnly(ev["Caller-Destination-Number"])
	for _, p := range s.Providers {
		did := digitsOnly(p.PhoneNumber)
		if did == "" || !p.Enabled {
			continue
		}
		for _, cand := range []string{to, dest} {
			if cand != "" && (cand == did || strings.HasSuffix(cand, did) || strings.HasSuffix(did, cand) && len(cand) >= 10) {
				return p.ID, "number " + cand
			}
		}
	}
	return "", ""
}

func (e *Engine) onPark(ev Event) {
	u := ev.UUID()
	if l := e.lineByUUID(u); l != nil {
		// An outgoing call was answered (it parks after answer).
		if l.State == StDialing {
			l.answered = true
			l.CallStart = nowMs()
			dev := l.target
			if dev == "" || (dev == DevDevice1 && !e.dev1Up) {
				dev = DevHandset
			}
			if occ := e.onDevice(dev); dev == DevHandset && occ != nil {
				// Never bump a live caller off a device for an outgoing call; hold the new one.
				if err := e.moveToHold(l); err == nil {
					e.log.Call("Line %d: %s answered; %s is busy so the call is on hold", l.N, l.Number, devNames[dev])
					e.alert("Line %d: %s answered and is on hold (%s is busy).", l.N, l.Number, devNames[dev])
				}
				return
			}
			if err := e.connect(l, dev, "outgoing call"); err != nil {
				e.log.Error("Line %d: answered but could not connect: %v", l.N, err)
				if e.moveToHold(l) == nil {
					e.alert("Line %d answered and is on hold. %v", l.N, err)
				}
			}
		}
		return
	}
	if ev.Var("ps_inbound") != "true" || ev["Call-Direction"] != "inbound" {
		return
	}
	s := e.settings.Get()
	pid, how := e.providerForCall(ev)
	rawNum := ev["Caller-Caller-ID-Number"]
	if pid == "" {
		e.log.Call("Rejected a call from %s (%s) to %q: it did not come from a known SIP provider",
			rawNum, ev.Var("sip_network_ip"), ev["Caller-Destination-Number"])
		_, _ = e.api("uuid_kill " + u + " CALL_REJECTED")
		return
	}
	var prov Provider
	for _, p := range s.Providers {
		if p.ID == pid {
			prov = p
		}
	}
	num := InboundNumber(rawNum, prov.StripPlusOneInbound, s.Location.WithheldNumbers)
	dirEntry, inDir, prior := DirEntry{}, false, 0
	if how != "test call" {
		dirEntry, inDir, prior = e.callers.Lookup(num)
		if inDir && dirEntry.Blocked {
			e.log.Call("%s: blocked caller %s (%s) got a busy signal", prov.Name, num, dirEntry.Name)
			_, _ = e.api("uuid_kill " + u + " USER_BUSY")
			e.callers.Add(HistRow{Time: histTime(time.Now()), Number: num, Name: dirEntry.Name, Account: prov.Name, Direction: "in", Ended: "blocked"})
			return
		}
	}
	var free *Line
	for _, l := range e.lines {
		// Test calls may also use lines whose account has no login yet (no provider needed).
		if l.ProviderID == pid && l.State == StIdle && (!l.Closed || how == "test call" && !l.userClosed) {
			free = l
			break
		}
	}
	if free == nil {
		e.log.Call("%s: all open lines busy, %s got a busy signal", prov.Name, num)
		if how != "test call" {
			_ = e.callers.Add(HistRow{Time: histTime(time.Now()), Number: num, Name: dirEntry.Name, Location: LocationFor(num), Account: prov.Name, Direction: "in", Ended: "lines full (busy)"})
		}
		_, _ = e.api("uuid_kill " + u + " USER_BUSY")
		return
	}
	e.clearLine(free)
	e.ringSeq++
	free.uuid, free.Number, free.Direction, free.ringOrder = u, num, "in", e.ringSeq
	free.Test = how == "test call"
	if free.Test {
		free.Name = "TEST CALL"
	}
	free.callerIDName = ev["Caller-Caller-ID-Name"]
	free.Location = LocationFor(num)
	free.Calls = prior
	if inDir {
		free.Flag, free.Note = dirEntry.Flag, dirEntry.Note
		if dirEntry.Name != "" {
			free.Name = dirEntry.Name
		}
		if dirEntry.Location != "" {
			free.Location = dirEntry.Location
		}
	}
	free.CallStart = nowMs()
	e.setState(free, StRinging, "")
	_, _ = e.api(fmt.Sprintf("uuid_setvar %s ps_line %d", u, free.N))
	e.log.Call("Line %d (%s) ringing: %s %q from %s [matched by %s]", free.N, prov.Name, num, free.callerIDName, free.Location, how)
}

func (e *Engine) onHangup(ev Event) {
	u := ev.UUID()
	cause := ev["Hangup-Cause"]
	switch {
	case u != "" && u == e.hsUUID:
		e.hsUUID, e.hsUp = "", false
		e.log.SIP("Handset hung up (%s)", cause)
		if l := e.onDevice(DevHandset); l != nil {
			if err := e.moveToHold(l); err == nil {
				e.log.Call("Line %d put on hold because the Handset hung up", l.N)
			}
		}
		return
	case u != "" && u == e.dev1UUID:
		e.dev1UUID, e.dev1Up = "", false
		e.dev1Err = "connection ended (" + cause + ")"
		e.log.Error("Device 1 audio channel ended (%s); reconnecting", cause)
		for _, l := range e.onDeviceAll(DevDevice1) {
			if err := e.moveToHold(l); err == nil {
				e.log.Call("Line %d put on hold because Device 1 audio dropped", l.N)
				e.alert("Device 1 audio dropped. Line %d is on hold.", l.N)
			}
		}
		e.scheduleAudio(3 * time.Second)
		return
	case u != "" && u == e.mohUUID:
		e.mohUUID, e.mohUp = "", false
		e.mohErr = "connection ended (" + cause + ")"
		e.log.Error("Music on Hold input ended (%s); reconnecting", cause)
		e.scheduleAudio(3 * time.Second)
		return
	}
	if l := e.lineByUUID(u); l != nil {
		disp := ev["variable_sip_hangup_disposition"]
		weEnded := cause == "NORMAL_CLEARING" && (disp == "send_bye" || disp == "send_cancel" || disp == "send_refuse")
		if l.State == StDialing && !l.dropping && !weEnded {
			code, phrase := ev["variable_sip_term_status"], ev["variable_sip_term_phrase"]
			if code == "" {
				code = strings.TrimPrefix(ev["variable_proto_specific_hangup_cause"], "sip:")
			}
			e.outboundFailed(l, cause, code, phrase)
			return
		}
		who := "caller hung up"
		if ev["variable_sip_hangup_disposition"] == "send_bye" || ev["variable_sip_hangup_disposition"] == "send_cancel" || ev["variable_sip_hangup_disposition"] == "send_refuse" {
			who = "dropped here"
		}
		e.log.Call("Line %d ended: %s, %s (%s)", l.N, l.Number, who, cause)
		e.finishCall(l, who)
	}
}

func (e *Engine) finishCall(l *Line, how string) {
	dur := time.Duration(0)
	if l.CallStart > 0 {
		dur = time.Since(time.UnixMilli(l.CallStart)).Round(time.Second)
	}
	e.log.Call("CALL SUMMARY line=%d provider=%q direction=%s number=%s name=%q location=%q answered=%v last_state=%s device=%s duration=%s end=%q",
		l.N, l.ProviderName, l.Direction, l.Number, l.Name, l.Location, l.answered, l.State, l.Device, dur, how)
	if !l.Test && l.Number != "" {
		if err := e.callers.Add(HistRow{Time: histTime(time.UnixMilli(max(l.CallStart, 1))), Number: l.Number, Name: l.Name, Location: l.Location,
			Account: l.ProviderName, Line: l.N, Direction: l.Direction, Answered: l.answered, Seconds: int(dur.Seconds()), Ended: how}); err != nil {
			e.log.Error("Couldn't write the call history file: %v", err)
		}
		if l.Direction == "in" && !e.settings.Get().NoAutoSaveCallers {
			saved, err := e.callers.AutoSave(l.Number, l.Name, l.Location, l.Point)
			if err != nil {
				e.log.Error("Couldn't save the caller to Saved Callers: %v", err)
			} else if saved {
				e.log.Call("Saved caller %s as %q", l.Number, l.Name)
			}
		}
	}
	wasHandset := l.State == StConnected && l.Device == DevHandset
	e.clearLine(l)
	e.renumberQueue()
	if wasHandset {
		e.hangupHandsetIfIdle()
	}
}

// ---------- audio channels (Device 1 and Music on Hold) ----------

var audioRetry *time.Timer

func (e *Engine) scheduleAudio(d time.Duration) {
	if audioRetry != nil {
		audioRetry.Stop()
	}
	audioRetry = time.AfterFunc(d, func() { e.post(e.ensureAudio) })
}

func (e *Engine) ensureAudio() {
	if e.esl == nil || e.state != "running" {
		return
	}
	s := e.settings.Get()
	retry := false
	if dev1Configured(s) && e.dev1UUID == "" {
		u := newUUID()
		cmd := fmt.Sprintf("originate {origination_uuid=%s,ps_audio=device1}portaudio/endpoint/device1 &conference(%s@ps_dev)", u, confDevice1)
		if job, err := e.esl.BgAPI(cmd); err == nil {
			e.dev1UUID = u
			e.jobs[job] = func(ok bool, body string) {
				if ok {
					e.dev1Up, e.dev1Err = true, ""
					e.log.System("Device 1 audio connected (out: %q, in: %q)", s.Audio.Device1.Output, s.Audio.Device1.Input)
					return
				}
				if e.dev1UUID == u {
					e.dev1UUID, e.dev1Up = "", false
				}
				e.dev1Err = strings.TrimSpace(strings.TrimPrefix(body, "-ERR"))
				e.log.Error("Device 1 audio could not start (%s). Check the sound device names in Audio settings. Retrying in 15 s", e.dev1Err)
				e.scheduleAudio(15 * time.Second)
			}
		} else {
			retry = true
		}
	}
	if strings.TrimSpace(s.Audio.MusicOnHold) != "" && e.mohUUID == "" {
		u := newUUID()
		cmd := fmt.Sprintf("originate {origination_uuid=%s,ps_audio=moh}portaudio/endpoint/moh &conference(%s@ps_hold++flags{deaf})", u, confHold)
		if job, err := e.esl.BgAPI(cmd); err == nil {
			e.mohUUID = u
			e.jobs[job] = func(ok bool, body string) {
				if ok {
					e.mohUp, e.mohErr = true, ""
					e.log.System("Music on Hold input connected (%q)", s.Audio.MusicOnHold)
					return
				}
				if e.mohUUID == u {
					e.mohUUID, e.mohUp = "", false
				}
				e.mohErr = strings.TrimSpace(strings.TrimPrefix(body, "-ERR"))
				e.log.Error("Music on Hold input could not start (%s). Retrying in 15 s", e.mohErr)
				e.scheduleAudio(15 * time.Second)
			}
		} else {
			retry = true
		}
	}
	if retry {
		e.scheduleAudio(10 * time.Second)
	}
}

// AudioCheck lists the Windows sound devices the phone engine can see, plus channel status.
type SoundDevice struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	HostAPI string `json:"hostApi"`
	Inputs  int    `json:"inputs"`
	Outputs int    `json:"outputs"`
}

type AudioCheck struct {
	Devices []SoundDevice `json:"devices"`
	Device1 string        `json:"device1"`
	MOH     string        `json:"moh"`
	Error   string        `json:"error"`
}

func (e *Engine) AudioCheck() AudioCheck {
	var out AudioCheck
	_ = e.do(func() error {
		if e.esl == nil {
			out.Error = "The phones are off, so the sound devices can't be listed."
			return nil
		}
		body, err := e.api("pa devlist xml")
		if err != nil {
			out.Error = err.Error()
			return nil
		}
		devs, perr := parseDevList(body)
		if perr != "" {
			out.Error = perr
		}
		out.Devices = devs
		if e.dev1Up {
			out.Device1 = "Connected"
		} else if !dev1Configured(e.settings.Get()) {
			out.Device1 = "Not set up"
		} else {
			out.Device1 = "Not connected " + e.dev1Err
		}
		if e.mohUp {
			out.MOH = "Connected"
		} else if strings.TrimSpace(e.settings.Get().Audio.MusicOnHold) == "" {
			out.MOH = "Not set up"
		} else {
			out.MOH = "Not connected " + e.mohErr
		}
		return nil
	})
	return out
}

// ---------- periodic checks ----------

func (e *Engine) poll() {
	if e.esl == nil || e.state != "running" {
		return
	}
	s := e.settings.Get()
	for _, p := range s.Providers {
		if !p.Enabled || p.Server == "" || p.Username == "" {
			continue
		}
		body, err := e.api("sofia xmlstatus gateway " + p.ID)
		if err != nil {
			continue
		}
		var gw struct {
			State  string `xml:"state"`
			Status string `xml:"status"`
		}
		if xml.Unmarshal([]byte(body), &gw) == nil && gw.State != "" {
			st := gw.State
			if strings.EqualFold(gw.Status, "DOWN") && strings.EqualFold(st, "REGED") {
				st = "DOWN"
			}
			e.setProviderState(p.ID, st, "")
			e.kickGateway(p, st)
		}
	}
	if s.Handset.Enabled {
		c, err := e.api(fmt.Sprintf("sofia_contact handset/%s@%s", s.Handset.User, handsetDomain(s)))
		st := "Not registered"
		if err == nil && c != "" && !strings.HasPrefix(c, "error") {
			st = "Registered"
		}
		if st != e.hsStatus {
			e.log.SIP("Handset: %s", st)
			e.hsStatus = st
		}
	}
	// Lines whose call vanished without an event (should not happen; belt and braces).
	for _, l := range e.lines {
		if l.State != StIdle && l.uuid != "" && time.Since(time.UnixMilli(l.StateSince)) > 10*time.Second {
			if r, err := e.api("uuid_exists " + l.uuid); err == nil && strings.TrimSpace(r) == "false" {
				e.log.Call("Line %d: call no longer exists in the phone engine; line cleared", l.N)
				e.finishCall(l, "vanished")
			}
		}
	}
}

func (e *Engine) resolveProviders() {
	s := e.settings.Get()
	m := map[string]map[string]bool{}
	for _, p := range s.Providers {
		set := map[string]bool{}
		for _, h := range []string{hostOnly(p.Server), hostOnly(p.Proxy), hostOnly(p.Domain)} {
			if h == "" {
				continue
			}
			if ip := net.ParseIP(h); ip != nil {
				set[ip.String()] = true
				continue
			}
			ips, err := net.LookupHost(h)
			if err == nil {
				for _, ip := range ips {
					set[ip] = true
				}
			}
			// SIP SRV records, as FreeSWITCH would use them
			if _, srvs, err := net.LookupSRV("sip", "udp", h); err == nil {
				for _, srv := range srvs {
					if ips, err := net.LookupHost(strings.TrimSuffix(srv.Target, ".")); err == nil {
						for _, ip := range ips {
							set[ip] = true
						}
					}
				}
			}
		}
		m[p.ID] = set
	}
	e.post(func() { e.providerIPs = m })
}

// ---------- engine process supervision ----------

func (e *Engine) Restart(reason string) { e.signal("restart:" + reason) }
func (e *Engine) Wake()                 { e.signal("wake") }

func (e *Engine) signal(s string) {
	select {
	case e.wake <- s:
	default:
	}
}

func (e *Engine) Stop() {
	e.stopOnce.Do(func() { close(e.stopCh) })
	select {
	case <-e.stopped:
	case <-time.After(20 * time.Second):
	}
}

func (e *Engine) setEngineState(st, detail string) {
	e.post(func() {
		e.state, e.detail = st, detail
	})
}

func (e *Engine) supervise() {
	defer close(e.stopped)
	backoff := 5 * time.Second
	go func() {
		for {
			e.resolveProviders()
			select {
			case <-e.stopCh:
				return
			case <-time.After(5 * time.Minute):
			}
		}
	}()
	for {
		select {
		case <-e.stopCh:
			return
		default:
		}
		s := e.settings.Get()
		if s.PhonesOff {
			e.setEngineState("stopped", "Phones off.")
			if !e.waitWake(0) {
				return
			}
			continue
		}
		if msg := portsInUse(s); msg != "" {
			e.setEngineState("waiting", msg)
			e.log.System("Phone system not started: %s. Will check again in 15 s.", msg)
			if !e.waitWake(15 * time.Second) {
				return
			}
			continue
		}
		exe := filepath.Join(e.paths.EngineDir, "FreeSwitchConsole.exe")
		if !fileExists(exe) {
			e.setEngineState("error", "The phone engine files are missing. Reinstall Screener.")
			e.log.Error("Phone engine not found at %s", exe)
			if !e.waitWake(60 * time.Second) {
				return
			}
			continue
		}
		e.post(func() { e.rebuildLines() })
		if err := WriteFreeSwitchConfig(s, e.paths.EngineConf, e.paths.EngineLogs); err != nil {
			e.setEngineState("error", "Couldn't write the phone engine settings: "+err.Error())
			e.log.Error("Writing engine config: %v", err)
			if !e.waitWake(30 * time.Second) {
				return
			}
			continue
		}
		e.setEngineState("starting", "Starting the phone system...")
		e.log.System("Starting the phone engine (FreeSWITCH)")
		cmd, err := startEngineProcess(exe, e.paths)
		if err != nil {
			e.setEngineState("error", "Couldn't start the phone engine: "+err.Error())
			e.log.Error("Starting engine: %v", err)
			if !e.waitWake(backoff) {
				return
			}
			continue
		}
		exited := make(chan error, 1)
		go func() { exited <- cmd.Wait() }()

		esl, err := e.connectESL(s, exited)
		ScrubFreeSwitchConfig(s, e.paths.EngineConf, e.paths.EngineLogs)
		if err != nil {
			e.log.Error("Phone engine did not come up: %v", err)
			killProcess(cmd)
			<-exited
			e.setEngineState("error", "The phone engine did not start: "+err.Error())
			if !e.waitWake(backoff) {
				return
			}
			if backoff < 60*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = 5 * time.Second
		started := time.Now()
		e.attach(esl)
		e.log.System("Phone system running")
		healthStop := make(chan struct{})
		go e.watchHealth(esl, healthStop)

		var why string
		select {
		case <-e.stopCh:
			why = "stop"
		case err := <-exited:
			why = fmt.Sprintf("engine exited unexpectedly (%v)", err)
			exited = nil
		case <-esl.Done():
			why = "lost connection to the phone engine"
		case w := <-e.wake:
			why = w
		}
		close(healthStop)
		if why == "restart:"+hungReason {
			esl.Close() // unblock anything still waiting on the hung engine
		}
		e.detach(why)
		if exited != nil {
			if why == "restart:"+hungReason {
				killProcess(cmd) // it isn't answering, so don't wait for a clean shutdown
				<-exited
			} else {
				e.shutdownEngine(esl, cmd, exited)
			}
		}
		esl.Close()
		e.log.System("Phone system stopped: %s (ran %s)", strings.TrimPrefix(why, "restart:"), time.Since(started).Round(time.Second))
		if why == "stop" {
			return
		}
		if strings.HasPrefix(why, "engine exited") || strings.HasPrefix(why, "lost") || why == "restart:"+hungReason {
			reason := strings.TrimPrefix(why, "restart:")
			e.post(func() { e.recovered("The phone system restarted itself (%s).", reason) })
			e.setEngineState("error", "The phone system stopped unexpectedly. Restarting...")
			if !e.waitWake(backoff) {
				return
			}
		}
	}
}

func (e *Engine) waitWake(d time.Duration) bool {
	var t <-chan time.Time
	if d > 0 {
		t = time.After(d)
	}
	select {
	case <-e.stopCh:
		return false
	case <-e.wake:
		return true
	case <-t:
		return true
	}
}

func (e *Engine) connectESL(s Settings, exited chan error) (*ESL, error) {
	deadline := time.Now().Add(45 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		select {
		case err := <-exited:
			exited <- err
			return nil, fmt.Errorf("engine exited during start (%v); see engine.log", err)
		case <-e.stopCh:
			return nil, errors.New("stopping")
		case <-time.After(700 * time.Millisecond):
		}
		esl, err := DialESL(fmt.Sprintf("127.0.0.1:%d", eslPort), s.ESLPassword, e.onEvent)
		if err != nil {
			lastErr = err
			continue
		}
		if err := esl.Subscribe("CHANNEL_PARK CHANNEL_ANSWER CHANNEL_HANGUP_COMPLETE BACKGROUND_JOB CUSTOM sofia::gateway_state sofia::register sofia::unregister sofia::expire"); err != nil {
			esl.Close()
			lastErr = err
			continue
		}
		// Wait until the SIP module has loaded.
		for i := 0; i < 30; i++ {
			if r, err := esl.API("module_exists mod_sofia"); err == nil && strings.TrimSpace(r) == "true" {
				return esl, nil
			}
			time.Sleep(500 * time.Millisecond)
		}
		esl.Close()
		return nil, errors.New("SIP module did not load; see engine.log")
	}
	return nil, fmt.Errorf("no answer from the engine: %v", lastErr)
}

func (e *Engine) attach(esl *ESL) {
	done := make(chan struct{})
	e.post(func() {
		e.esl = esl
		e.state, e.detail = "running", ""
		e.provStatus = map[string]string{}
		e.gwDown, e.gwKick = map[string]time.Time{}, map[string]time.Time{}
		e.hsStatus = "Not registered"
		e.dev1UUID, e.dev1Up, e.dev1Err = "", false, ""
		e.mohUUID, e.mohUp, e.mohErr = "", false, ""
		e.hsUUID, e.hsUp = "", false
		e.jobs = map[string]func(bool, string){}
		for _, l := range e.lines {
			e.clearLine(l)
		}
		if mods, err := esl.API("module_exists mod_portaudio"); err != nil || strings.TrimSpace(mods) != "true" {
			e.dev1Err = "the sound device module did not load (see engine.log)"
			e.log.Error("mod_portaudio is not loaded; Device 1 and Music on Hold can't work")
		}
		e.ensureAudio()
		e.poll()
		close(done)
	})
	<-done
}

func (e *Engine) detach(why string) {
	done := make(chan struct{})
	e.post(func() {
		for _, l := range e.lines {
			if l.State != StIdle {
				e.log.Call("Line %d (%s) cut off: phone system stopping (%s)", l.N, l.Number, strings.TrimPrefix(why, "restart:"))
				e.finishCall(l, "phone system stopped")
			}
		}
		e.esl = nil
		e.state = "stopping"
		e.detail = "Stopping the phone system..."
		e.dev1Up, e.mohUp, e.hsUp = false, false, false
		e.dev1UUID, e.mohUUID, e.hsUUID = "", "", ""
		close(done)
	})
	select {
	case <-done:
	case <-time.After(10 * time.Second):
	}
}

func (e *Engine) shutdownEngine(esl *ESL, cmd *exec.Cmd, exited chan error) {
	_, _ = esl.API("hupall NORMAL_CLEARING")
	_, _ = esl.BgAPI("fsctl shutdown")
	select {
	case <-exited:
	case <-time.After(12 * time.Second):
		e.log.System("Phone engine did not stop by itself; ending it")
		killProcess(cmd)
		<-exited
	}
}

// ActiveCalls counts lines with a call (for "calls will drop" warnings).
func (e *Engine) ActiveCalls() int {
	n := 0
	for _, l := range e.Current().Lines {
		if l.State != StIdle {
			n++
		}
	}
	return n
}

// LinesSorted is used by tests.
func (s Snapshot) LinesSorted() []Line {
	out := append([]Line(nil), s.Lines...)
	sort.Slice(out, func(i, j int) bool { return out[i].N < out[j].N })
	return out
}

var devLineRe = regexp.MustCompile(`<device id="(\d+)" name="(.*)" hostapi="(.*)" inputs="(\d+)" outputs="(\d+)" />`)

// parseDevList reads "pa devlist xml" line by line. The engine writes device names without
// XML escaping and in the Windows code page, so a strict XML parser can fail on names with
// "&" or accented characters and lose the whole list.
func parseDevList(body string) ([]SoundDevice, string) {
	var out []SoundDevice
	for _, ln := range strings.Split(body, "\n") {
		m := devLineRe.FindStringSubmatch(strings.TrimSpace(ln))
		if m == nil {
			continue
		}
		id, _ := strconv.Atoi(m[1])
		in, _ := strconv.Atoi(m[4])
		outs, _ := strconv.Atoi(m[5])
		out = append(out, SoundDevice{ID: id, Name: toUTF8(m[2]), HostAPI: toUTF8(m[3]), Inputs: in, Outputs: outs})
	}
	if len(out) == 0 {
		return nil, "The phone engine found no Windows sound devices."
	}
	return out, ""
}

// toUTF8 keeps valid UTF-8 as is and reads anything else as Latin-1 (close to the Windows code page).
func toUTF8(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	r := make([]rune, 0, len(s))
	for i := 0; i < len(s); i++ {
		r = append(r, rune(s[i]))
	}
	return string(r)
}

func containsInt(xs []int, v int) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}

// SetLineOpen opens or closes a line for new incoming calls. A call already on it is not affected.
func (e *Engine) SetLineOpen(n int, open bool, who string) error {
	return e.do(func() error {
		l, err := e.line(n)
		if err != nil {
			return err
		}
		if l.NotSetUp {
			return fmt.Errorf("Line %d's SIP account isn't set up yet.", n)
		}
		err = e.settings.Update(func(s *Settings) {
			for i := range s.Providers {
				p := &s.Providers[i]
				if p.ID != l.ProviderID {
					continue
				}
				var keep []int
				for _, x := range p.ClosedLines {
					if x != l.idx {
						keep = append(keep, x)
					}
				}
				if !open {
					keep = append(keep, l.idx)
				}
				p.ClosedLines = keep
			}
		})
		if err != nil {
			return err
		}
		l.userClosed = !open
		l.Closed = l.NotSetUp || l.userClosed
		if open {
			e.log.User("Line %d opened by %s", n, who)
		} else {
			e.log.User("Line %d closed by %s (new callers on it get busy or roll to another open line)", n, who)
		}
		return nil
	})
}

// SetAccountOpen opens or closes all of a SIP account's lines for new calls (calls already on
// them are not affected). Callers to a fully closed account get a busy signal.
func (e *Engine) SetAccountOpen(pid string, open bool, who string) error {
	return e.do(func() error {
		name, lines := "", 0
		err := e.settings.Update(func(s *Settings) {
			for i := range s.Providers {
				p := &s.Providers[i]
				if p.ID != pid {
					continue
				}
				name, lines = p.Name, p.Lines
				p.ClosedLines = nil
				if !open {
					for n := 1; n <= p.Lines; n++ {
						p.ClosedLines = append(p.ClosedLines, n)
					}
				}
			}
		})
		if err != nil {
			return err
		}
		if name == "" {
			return errors.New("That SIP account no longer exists.")
		}
		var nums []string
		for _, l := range e.lines {
			if l.ProviderID == pid {
				l.userClosed = !open
				l.Closed = l.NotSetUp || l.userClosed
				nums = append(nums, strconv.Itoa(l.N))
			}
		}
		if open {
			e.log.User("%s opened all %d %s lines (%s)", who, lines, name, strings.Join(nums, ", "))
		} else {
			e.log.User("%s closed all %d %s lines (%s): new callers get busy", who, lines, name, strings.Join(nums, ", "))
		}
		e.publish()
		return nil
	})
}

// DropTestCalls hangs up every test call.
func (e *Engine) DropTestCalls(who string) error {
	return e.do(func() error {
		if e.esl == nil {
			return nil
		}
		for _, l := range e.lines {
			if l.Test && l.uuid != "" {
				_, _ = e.api("uuid_kill " + l.uuid)
			}
		}
		_, _ = e.api("hupall NORMAL_CLEARING ps_test_call true")
		e.log.Call("TEST: %s dropped all test calls", who)
		return nil
	})
}

// cleanupTestRecordings keeps only the newest keep recordings.
func cleanupTestRecordings(dir string, keep int) {
	ents, _ := os.ReadDir(dir)
	var names []string
	for _, en := range ents {
		if !en.IsDir() && strings.HasPrefix(en.Name(), "test-") && strings.HasSuffix(en.Name(), ".wav") {
			names = append(names, en.Name())
		}
	}
	sort.Strings(names)
	for len(names) > keep {
		_ = os.Remove(filepath.Join(dir, names[0]))
		names = names[1:]
	}
}

// Reconnect signs every SIP account in again and retries any sound channel that isn't connected.
// Calls on the lines are not touched.
func (e *Engine) Reconnect(who string) error {
	return e.do(func() error {
		if e.esl == nil || e.state != "running" {
			return errors.New("The phone system isn't running. Use Restart instead.")
		}
		if _, err := e.api("sofia profile external register all"); err != nil {
			return err
		}
		e.ensureAudio()
		e.log.User("%s reconnected the SIP accounts", who)
		return nil
	})
}

// renumberQueue closes gaps in the Next caller order.
func (e *Engine) renumberQueue() {
	var q []*Line
	for _, l := range e.lines {
		if l.Queue > 0 {
			if l.State == StRinging || l.State == StHeld {
				q = append(q, l)
			} else {
				l.Queue = 0
			}
		}
	}
	sort.Slice(q, func(i, j int) bool { return q[i].Queue < q[j].Queue })
	for i, l := range q {
		l.Queue = i + 1
	}
}

// SetQueue puts a waiting caller at the end of the Next order, or takes them out of it.
func (e *Engine) SetQueue(n int, on bool, who string) error {
	return e.do(func() error {
		l, err := e.line(n)
		if err != nil {
			return err
		}
		if on {
			if l.State != StRinging && l.State != StHeld {
				return fmt.Errorf("Line %d has no waiting caller.", n)
			}
			if l.Queue == 0 {
				last := 0
				for _, o := range e.lines {
					last = max(last, o.Queue)
				}
				l.Queue = last + 1
			}
		} else {
			l.Queue = 0
		}
		e.renumberQueue()
		return nil
	})
}

// Next sends the first caller in the Next order to Device 1. With bump, callers already on
// Device 1 go back to hold first; without it they stay on with the new caller.
func (e *Engine) Next(bump bool, who string) error {
	return e.do(func() error {
		if err := e.needRunning(); err != nil {
			return err
		}
		e.renumberQueue()
		var next *Line
		for _, l := range e.lines {
			if l.Queue == 1 {
				next = l
			}
		}
		if next == nil {
			return errors.New("Nobody is in the Next order. Right-click a waiting line and choose \"Add to Next\".")
		}
		if bump {
			for _, l := range e.onDeviceAll(DevDevice1) {
				if err := e.hold(l, who+" (Next)"); err != nil {
					return err
				}
			}
		}
		return e.connect(next, DevDevice1, who+" (Next)")
	})
}

// RefreshFlags re-reads the directory flag and note for every caller on the lines
// (after the directory is changed).
func (e *Engine) RefreshFlags() {
	e.post(func() {
		for _, l := range e.lines {
			if l.State == StIdle || l.Test || l.Number == "" {
				continue
			}
			de, ok, _ := e.callers.Lookup(l.Number)
			if ok {
				l.Flag, l.Note = de.Flag, de.Note
			} else {
				l.Flag, l.Note = "", ""
			}
		}
		e.publish()
	})
}

const hungReason = "the phone engine stopped responding"

// watchHealth asks the phone engine for its status every 20 seconds. If it doesn't answer three
// times in a row, the engine is restarted (calls are already lost if it has hung).
func (e *Engine) watchHealth(esl *ESL, stop chan struct{}) {
	fails := 0
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-esl.Done():
			return
		case <-t.C:
		}
		if _, err := esl.API("status"); err != nil {
			fails++
			e.log.Error("Phone engine health check failed (%d of 3): %v", fails, err)
			if fails >= 3 {
				e.signal("restart:" + hungReason)
				return
			}
		} else {
			fails = 0
		}
	}
}

// kickGateway asks a SIP account to sign in again if it has been signed out for 3 minutes.
// This doesn't touch calls. It repeats at most every 5 minutes.
func (e *Engine) kickGateway(p Provider, st string) {
	ok := strings.EqualFold(st, "REGED") || strings.EqualFold(st, "NOREG")
	if ok {
		if !e.gwDown[p.ID].IsZero() && !e.gwKick[p.ID].IsZero() {
			e.recovered("%s signed in again.", p.Name)
		}
		delete(e.gwDown, p.ID)
		delete(e.gwKick, p.ID)
		return
	}
	if e.gwDown[p.ID].IsZero() {
		e.gwDown[p.ID] = time.Now()
		return
	}
	if time.Since(e.gwDown[p.ID]) < 3*time.Minute || time.Since(e.gwKick[p.ID]) < 5*time.Minute {
		return
	}
	e.gwKick[p.ID] = time.Now()
	e.log.SIP("%s has been signed out since %s; asking it to sign in again", p.Name, e.gwDown[p.ID].Format("15:04:05"))
	_, _ = e.api("sofia profile external register " + p.ID)
}

func (e *Engine) MoveLine(n int, dev, who string) error { return e.clickLine(n, dev, true, who) }
