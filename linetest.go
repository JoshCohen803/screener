package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"
)

// LineTestResult is what Admin > Line test shows.
type LineTestResult struct {
	Account   string   `json:"account"`
	Line      int      `json:"line"`
	Hold      string   `json:"hold"`   // "ok", "silent", "not set up"
	HoldDB    float64  `json:"holdDb"` // loudness heard on hold, dB below full scale
	Device1   string   `json:"device1"`
	Device1DB float64  `json:"device1Db"`
	Echo      bool     `json:"echo"` // the test caller heard its own beep back on Device 1
	Recording string   `json:"recording"`
	Notes     []string `json:"notes"`
}

const (
	lineTestHold = 6 * time.Second
	lineTestDev1 = 8 * time.Second
	silentDB     = -55.0
)

// LineTest rings one test call, answers it to hold, moves it to Device 1, then hangs up,
// and checks the recording of what the test caller heard at each step. About 16 seconds.
// It never touches a real caller: it refuses to start if someone is on Device 1.
func (e *Engine) LineTest(who string) (*LineTestResult, error) {
	res := &LineTestResult{Notes: []string{}}
	var num, rec string
	err := e.do(func() error {
		if e.esl == nil || e.state != "running" {
			return errors.New("The phones are off or not running.")
		}
		if e.lineTesting {
			return errors.New("A line test is already running.")
		}
		s := e.settings.Get()
		if !s.Audio.Device1.Enabled || !dev1Configured(s) {
			return errors.New("Device 1 is not set up. Choose its sound channels in Admin > Audio settings first.")
		}
		if !e.dev1Up {
			return errors.New("Device 1 audio isn't connected. See Admin > Check audio connections.")
		}
		if e.onDevice(DevDevice1) != nil {
			return errors.New("Someone is on Device 1. Run the line test when Device 1 is free.")
		}
		var pid string
		for _, p := range s.Providers {
			if !p.Enabled || pid != "" {
				continue
			}
			for _, l := range e.lines {
				if l.ProviderID == p.ID && l.State == StIdle && !l.userClosed {
					pid, res.Account = p.ID, p.Name
					break
				}
			}
		}
		if pid == "" {
			return errors.New("No free, open line for the test. Add a SIP account or free up a line.")
		}
		e.lineTesting = true
		e.testSeq++
		num = fmt.Sprintf("555%07d", 9999000+e.testSeq%1000)
		_ = os.MkdirAll(e.paths.TestRecordings, 0o755)
		cleanupTestRecordings(e.paths.TestRecordings, 40)
		res.Recording = fmt.Sprintf("test-%s-%s.wav", time.Now().Format("20060102-150405"), num)
		rec = filepath.ToSlash(filepath.Join(e.paths.TestRecordings, res.Recording))
		cmd := fmt.Sprintf("originate {ps_test_call=true,loopback_bowout=false,ignore_early_media=true,ps_rec_file='%s',origination_caller_id_number=%s,origination_caller_id_name='LINE TEST'}loopback/%s/pstest ps_line_caller XML pstest", rec, num, pid)
		if _, err := e.esl.BgAPI(cmd); err != nil {
			e.lineTesting = false
			return err
		}
		e.log.Call("LINE TEST: started by %s on %s", who, res.Account)
		return nil
	})
	if err != nil {
		return nil, err
	}
	defer e.post(func() { e.lineTesting = false })

	find := func() *Line {
		for _, l := range e.lines {
			if l.Test && l.Number == num && l.uuid != "" {
				return l
			}
		}
		return nil
	}
	hangup := func() {
		_ = e.do(func() error {
			if l := find(); l != nil {
				_, _ = e.api("uuid_kill " + l.uuid)
			}
			return nil
		})
	}

	// 1. Wait for it to ring, then answer it straight to hold.
	var tAns time.Time
	for i := 0; i < 40 && tAns.IsZero(); i++ {
		time.Sleep(250 * time.Millisecond)
		err = e.do(func() error {
			l := find()
			if l == nil || l.State != StRinging {
				return nil
			}
			res.Line = l.N
			if _, err := e.api("uuid_answer " + l.uuid); err != nil {
				return err
			}
			l.answered = true
			if err := e.holdLine(l, false); err != nil {
				return err
			}
			l.Name = "LINE TEST"
			tAns = time.Now()
			return nil
		})
		if err != nil {
			hangup()
			return nil, fmt.Errorf("The test call couldn't be answered: %v", err)
		}
	}
	if tAns.IsZero() {
		hangup()
		return nil, errors.New("The test call never rang. The engine's test-call part may be missing (see the engine log).")
	}

	// 2. Hold, then Device 1.
	time.Sleep(lineTestHold)
	var tDev time.Time
	err = e.do(func() error {
		l := find()
		if l == nil || l.State != StHeld {
			return errors.New("the test call ended or was moved during the hold step")
		}
		if e.onDevice(DevDevice1) != nil {
			return errors.New("someone was put on Device 1 during the test, so the test stopped")
		}
		if err := e.connect(l, DevDevice1, "line test"); err != nil {
			return err
		}
		tDev = time.Now()
		return nil
	})
	if err != nil {
		hangup()
		return nil, fmt.Errorf("Line test stopped: %v", err)
	}
	time.Sleep(lineTestDev1)
	tEnd := time.Now()
	hangup()
	time.Sleep(1500 * time.Millisecond) // let the recording close

	// 3. Check what the test caller heard.
	pcm, rate, err := readWAV(filepath.FromSlash(rec))
	if err != nil {
		return nil, fmt.Errorf("The test ran, but its recording couldn't be read: %v", err)
	}
	seg := func(from, to time.Duration) []int16 {
		a, b := int(from.Seconds()*float64(rate)), int(to.Seconds()*float64(rate))
		if a < 0 {
			a = 0
		}
		if b > len(pcm) {
			b = len(pcm)
		}
		if a >= b {
			return nil
		}
		return pcm[a:b]
	}
	hold := seg(time.Second, tDev.Sub(tAns)-500*time.Millisecond)
	dev := seg(tDev.Sub(tAns)+time.Second, tEnd.Sub(tAns)-300*time.Millisecond)

	res.HoldDB = levelDB(hold)
	switch {
	case e.settings.Get().Audio.MusicOnHold == "":
		res.Hold = "not set up"
		res.Notes = append(res.Notes, "Music on Hold has no sound channel chosen, so callers on hold hear nothing.")
	case res.HoldDB > silentDB:
		res.Hold = "ok"
	default:
		res.Hold = "silent"
		res.Notes = append(res.Notes, "Callers on hold heard silence. Check the Music on Hold channel in Audio settings and that program is on it.")
	}
	res.Device1DB = levelDB(dev)
	if res.Device1DB > silentDB {
		res.Device1 = "ok"
	} else {
		res.Device1 = "silent"
		res.Notes = append(res.Notes, "A caller on Device 1 heard silence. Check Device 1's input channel and that the mix-minus is on it.")
	}
	res.Echo = toneWindows(dev, rate, 880) >= 3
	if res.Echo {
		res.Notes = append(res.Notes, "The test caller heard its own beep back on Device 1. Callers may hear themselves: check that Device 1's fader is left out of its own mix-minus.")
	}
	e.log.Call("LINE TEST: line %d, hold %s (%.0f dB), Device 1 return %s (%.0f dB), echo %v", res.Line, res.Hold, res.HoldDB, res.Device1, res.Device1DB, res.Echo)
	return res, nil
}

// readWAV reads a 16-bit PCM WAV file (first channel).
func readWAV(path string) ([]int16, int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, err
	}
	if len(b) < 12 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, 0, errors.New("not a WAV file")
	}
	var rate, ch, bits int
	for p := 12; p+8 <= len(b); {
		id, n := string(b[p:p+4]), int(binary.LittleEndian.Uint32(b[p+4:p+8]))
		body := b[p+8:]
		if n > len(body) || n < 0 {
			n = len(body)
		}
		body = body[:n]
		switch id {
		case "fmt ":
			if len(body) < 16 {
				return nil, 0, errors.New("bad WAV header")
			}
			ch = int(binary.LittleEndian.Uint16(body[2:4]))
			rate = int(binary.LittleEndian.Uint32(body[4:8]))
			bits = int(binary.LittleEndian.Uint16(body[14:16]))
		case "data":
			if bits != 16 || ch < 1 || rate <= 0 {
				return nil, 0, errors.New("unexpected WAV format")
			}
			step := 2 * ch
			out := make([]int16, 0, len(body)/step)
			for i := 0; i+1 < len(body); i += step {
				out = append(out, int16(binary.LittleEndian.Uint16(body[i:i+2])))
			}
			return out, rate, nil
		}
		p += 8 + n + n%2
	}
	return nil, 0, errors.New("no audio in WAV file")
}

// levelDB is the RMS loudness in dB below full scale (-120 for silence).
func levelDB(s []int16) float64 {
	if len(s) == 0 {
		return -120
	}
	var sum float64
	for _, x := range s {
		f := float64(x) / 32768
		sum += f * f
	}
	rms := math.Sqrt(sum / float64(len(s)))
	if rms < 1e-6 {
		return -120
	}
	return math.Round(20*math.Log10(rms)*10) / 10
}

// toneWindows counts 50 ms windows where a tone at freq is most of the sound and clearly audible.
func toneWindows(s []int16, rate int, freq float64) int {
	n := rate / 20
	if n < 16 {
		return 0
	}
	coeff := 2 * math.Cos(2*math.Pi*freq/float64(rate))
	count := 0
	for a := 0; a+n <= len(s); a += n {
		var s1, s2, sum float64
		for _, x := range s[a : a+n] {
			f := float64(x) / 32768
			sum += f * f
			s0 := f + coeff*s1 - s2
			s2, s1 = s1, s0
		}
		if sum == 0 || 10*math.Log10(sum/float64(n)) < -45 {
			continue
		}
		power := s1*s1 + s2*s2 - coeff*s1*s2
		if power/(float64(n)/2*sum) > 0.5 {
			count++
		}
	}
	return count
}
