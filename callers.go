package main

// Caller history and the directory, kept as plain tab-separated text files in the data folder
// (no database). Both open in Notepad or Excel.
//   call-history.txt  one line per finished call, newest at the bottom
//   directory.txt     the station phone book: numbers with a name, location, flag, block and note

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var callerFlags = []string{"", "Regular", "Prize winner", "Alert", "Banned"}

type DirEntry struct {
	Number   string `json:"number"`
	Name     string `json:"name"`
	Location string `json:"location"`
	Flag     string `json:"flag"`    // "", Regular, Prize winner, Alert, Banned
	Blocked  bool   `json:"blocked"` // calls from this number get a busy signal
	Note     string `json:"note"`
}

type HistRow struct {
	Time      string `json:"time"`
	Number    string `json:"number"`
	Name      string `json:"name"`
	Location  string `json:"location"`
	Account   string `json:"account"`
	Line      int    `json:"line"`
	Direction string `json:"direction"`
	Answered  bool   `json:"answered"`
	Seconds   int    `json:"seconds"`
	Ended     string `json:"ended"`
}

type CallerStore struct {
	mu      sync.Mutex
	histF   string
	dirF    string
	hist    []HistRow
	counts  map[string]int // calls per number key
	dir     map[string]DirEntry
	loadErr string
}

const histHeader = "time\tnumber\tname\tlocation\taccount\tline\tdirection\tanswered\tseconds\tended"
const dirHeader = "number\tname\tlocation\tflag\tblocked\tnote"

// numKey reduces a phone number to digits so "(803) 555-1212", "803-555-1212" and "18035551212" match.
func numKey(n string) string {
	var b strings.Builder
	for _, r := range n {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	k := b.String()
	if len(k) == 11 && k[0] == '1' {
		k = k[1:]
	}
	return k
}

// clean keeps a field to one line with no tabs, so the text files stay readable.
func clean(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return ' '
		}
		return r
	}, strings.TrimSpace(s))
	if len([]rune(s)) > max {
		s = string([]rune(s)[:max])
	}
	return s
}

func NewCallerStore(dataDir string) *CallerStore {
	c := &CallerStore{histF: filepath.Join(dataDir, "call-history.txt"), dirF: filepath.Join(dataDir, "directory.txt"),
		counts: map[string]int{}, dir: map[string]DirEntry{}}
	var errs []string
	if err := c.loadHistory(); err != nil {
		errs = append(errs, err.Error())
	}
	if err := c.loadDirectory(); err != nil {
		errs = append(errs, err.Error())
	}
	c.loadErr = strings.Join(errs, "; ")
	return c
}

func readTSV(path string, fn func([]string)) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	first := true
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if first {
			first = false
			if strings.HasPrefix(line, "time\t") || strings.HasPrefix(line, "number\t") {
				continue
			}
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		fn(strings.Split(line, "\t"))
	}
	return sc.Err()
}

func col(f []string, i int) string {
	if i < len(f) {
		return strings.TrimSpace(f[i])
	}
	return ""
}

func (c *CallerStore) loadHistory() error {
	return readTSV(c.histF, func(f []string) {
		ln, _ := strconv.Atoi(col(f, 5))
		sec, _ := strconv.Atoi(col(f, 8))
		r := HistRow{Time: col(f, 0), Number: col(f, 1), Name: col(f, 2), Location: col(f, 3), Account: col(f, 4), Line: ln,
			Direction: col(f, 6), Answered: col(f, 7) == "yes", Seconds: sec, Ended: col(f, 9)}
		c.hist = append(c.hist, r)
		if k := numKey(r.Number); k != "" && r.Direction == "in" {
			c.counts[k]++
		}
	})
}

func (c *CallerStore) loadDirectory() error {
	return readTSV(c.dirF, func(f []string) {
		e := DirEntry{Number: col(f, 0), Name: col(f, 1), Location: col(f, 2), Flag: col(f, 3), Blocked: col(f, 4) == "yes", Note: col(f, 5)}
		if k := numKey(e.Number); k != "" {
			c.dir[k] = e
		}
	})
}

// Lookup returns the directory entry (if any) and how many earlier incoming calls came from n.
func (c *CallerStore) Lookup(n string) (DirEntry, bool, int) {
	k := numKey(n)
	c.mu.Lock()
	defer c.mu.Unlock()
	if k == "" {
		return DirEntry{}, false, 0
	}
	e, ok := c.dir[k]
	return e, ok, c.counts[k]
}

// Add appends a finished call to the history file.
func (c *CallerStore) Add(r HistRow) error {
	r.Number, r.Name, r.Location, r.Account, r.Ended = clean(r.Number, 40), clean(r.Name, 80), clean(r.Location, 80), clean(r.Account, 40), clean(r.Ended, 40)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hist = append(c.hist, r)
	if k := numKey(r.Number); k != "" && r.Direction == "in" {
		c.counts[k]++
	}
	newFile := false
	if _, err := os.Stat(c.histF); err != nil {
		newFile = true
	}
	f, err := os.OpenFile(c.histF, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if newFile {
		fmt.Fprint(f, histHeader+"\r\n")
	}
	ans := "no"
	if r.Answered {
		ans = "yes"
	}
	_, err = fmt.Fprintf(f, "%s\t%s\t%s\t%s\t%s\t%d\t%s\t%s\t%d\t%s\r\n", r.Time, r.Number, r.Name, r.Location, r.Account, r.Line, r.Direction, ans, r.Seconds, r.Ended)
	return err
}

// History returns up to limit rows, newest first, whose number, name or location contains q.
func (c *CallerStore) History(q string, limit int) []HistRow {
	q = strings.ToLower(strings.TrimSpace(q))
	qk := numKey(q)
	c.mu.Lock()
	defer c.mu.Unlock()
	out := []HistRow{}
	for i := len(c.hist) - 1; i >= 0 && len(out) < limit; i-- {
		r := c.hist[i]
		if q != "" {
			hay := strings.ToLower(r.Name + " " + r.Location + " " + r.Number + " " + r.Account)
			if !strings.Contains(hay, q) && !(len(qk) >= 3 && strings.Contains(numKey(r.Number), qk)) {
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

func (c *CallerStore) Directory() []DirEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]DirEntry, 0, len(c.dir))
	for _, e := range c.dir {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if a != b {
			return a < b
		}
		return out[i].Number < out[j].Number
	})
	return out
}

// SaveEntry adds or changes a directory entry. oldNumber is the number it had before (to rename it).
func (c *CallerStore) SaveEntry(e DirEntry, oldNumber string) error {
	e.Number, e.Name, e.Location, e.Note = clean(e.Number, 40), clean(e.Name, 80), clean(e.Location, 80), clean(e.Note, 300)
	k := numKey(e.Number)
	if len(k) < 3 {
		return errors.New("Enter a phone number.")
	}
	okFlag := false
	for _, f := range callerFlags {
		okFlag = okFlag || f == e.Flag
	}
	if !okFlag {
		return errors.New("Unknown flag.")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if ok := numKey(oldNumber); ok != "" && ok != k {
		delete(c.dir, ok)
	}
	c.dir[k] = e
	return c.writeDirLocked()
}

// AutoSave keeps a finished call's name, location and point with its number, so they show up
// next time. It only saves when a name was typed. A saved caller keeps its flag and block, and
// keeps its note when the point is empty. It reports whether anything changed.
func (c *CallerStore) AutoSave(number, name, location, point string) (bool, error) {
	number, name, location, point = clean(number, 40), clean(name, 80), clean(location, 80), clean(point, 300)
	k := numKey(number)
	if len(k) < 3 || name == "" || name == "LINE TEST" || name == "TEST CALL" {
		return false, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.dir[k]
	if !ok {
		e = DirEntry{Number: number}
	}
	n := e
	n.Name = name
	if location != "" {
		n.Location = location
	}
	if point != "" {
		n.Note = point
	}
	if ok && n == e {
		return false, nil
	}
	c.dir[k] = n
	return true, c.writeDirLocked()
}

func (c *CallerStore) DeleteEntry(number string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.dir, numKey(number))
	return c.writeDirLocked()
}

func (c *CallerStore) writeDirLocked() error {
	var b strings.Builder
	b.WriteString(dirHeader + "\r\n")
	keys := make([]string, 0, len(c.dir))
	for k := range c.dir {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		e := c.dir[k]
		bl := "no"
		if e.Blocked {
			bl = "yes"
		}
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%s\t%s\r\n", e.Number, e.Name, e.Location, e.Flag, bl, e.Note)
	}
	tmp := c.dirF + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, c.dirF)
}

func histTime(t time.Time) string { return t.Format("2006-01-02 15:04:05") }
