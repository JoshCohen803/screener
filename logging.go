package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Logger writes one plain-text file per day: screener-YYYY-MM-DD.log.
// Every call event and every system event is logged, always.
type Logger struct {
	mu   sync.Mutex
	dir  string
	day  string
	f    *os.File
	echo bool
}

func NewLogger(dir string, echo bool) *Logger {
	_ = os.MkdirAll(dir, 0o755)
	return &Logger{dir: dir, echo: echo}
}

func (l *Logger) write(kind, msg string) {
	now := time.Now()
	line := fmt.Sprintf("%s  %-6s %s\r\n", now.Format("2006-01-02 15:04:05.000"), kind, msg)
	l.mu.Lock()
	defer l.mu.Unlock()
	day := now.Format("2006-01-02")
	if l.f == nil || day != l.day {
		if l.f != nil {
			l.f.Close()
		}
		f, err := os.OpenFile(filepath.Join(l.dir, "screener-"+day+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err == nil {
			l.f = f
			l.day = day
		} else {
			l.f = nil
		}
	}
	if l.f != nil {
		_, _ = l.f.WriteString(line)
	}
	if l.echo {
		fmt.Print(strings.TrimRight(line, "\r\n") + "\n")
	}
}

func (l *Logger) Call(format string, a ...any)   { l.write("CALL", fmt.Sprintf(format, a...)) }
func (l *Logger) System(format string, a ...any) { l.write("SYSTEM", fmt.Sprintf(format, a...)) }
func (l *Logger) SIP(format string, a ...any)    { l.write("SIP", fmt.Sprintf(format, a...)) }
func (l *Logger) User(format string, a ...any)   { l.write("USER", fmt.Sprintf(format, a...)) }
func (l *Logger) Error(format string, a ...any)  { l.write("ERROR", fmt.Sprintf(format, a...)) }

// Cleanup deletes .log files older than days in the given folders.
func (l *Logger) Cleanup(days int, dirs ...string) {
	if days <= 0 {
		return
	}
	cut := time.Now().AddDate(0, 0, -days)
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := strings.ToLower(e.Name())
			if !strings.Contains(name, ".log") {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			if info.ModTime().Before(cut) {
				if os.Remove(filepath.Join(d, e.Name())) == nil {
					l.System("Deleted old log file %s (older than %d days)", e.Name(), days)
				}
			}
		}
	}
}
