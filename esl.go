package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ESL is a minimal FreeSWITCH Event Socket client (inbound mode, localhost only).
type ESL struct {
	conn    net.Conn
	r       *bufio.Reader
	wmu     sync.Mutex
	pending []chan eslMsg
	pmu     sync.Mutex
	onEvent func(Event)
	done    chan struct{}
	err     error
	once    sync.Once
}

type eslMsg struct {
	Headers map[string]string
	Body    string
}

// Event is a FreeSWITCH event as a flat map of header -> value.
type Event map[string]string

func (e Event) Name() string {
	if e["Event-Name"] == "CUSTOM" {
		return "CUSTOM " + e["Event-Subclass"]
	}
	return e["Event-Name"]
}
func (e Event) UUID() string           { return e["Unique-ID"] }
func (e Event) Var(name string) string { return e["variable_"+name] }

var ErrESLClosed = errors.New("phone engine connection closed")

func DialESL(addr, password string, onEvent func(Event)) (*ESL, error) {
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		return nil, err
	}
	e := &ESL{conn: conn, r: bufio.NewReaderSize(conn, 64*1024), onEvent: onEvent, done: make(chan struct{})}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	m, err := e.readMsg()
	if err != nil {
		conn.Close()
		return nil, err
	}
	if m.Headers["Content-Type"] != "auth/request" {
		conn.Close()
		return nil, fmt.Errorf("unexpected greeting %q", m.Headers["Content-Type"])
	}
	if _, err := conn.Write([]byte("auth " + password + "\n\n")); err != nil {
		conn.Close()
		return nil, err
	}
	m, err = e.readMsg()
	if err != nil {
		conn.Close()
		return nil, err
	}
	if !strings.HasPrefix(m.Headers["Reply-Text"], "+OK") {
		conn.Close()
		return nil, fmt.Errorf("auth failed: %s", m.Headers["Reply-Text"])
	}
	_ = conn.SetReadDeadline(time.Time{})
	go e.readLoop()
	return e, nil
}

func (e *ESL) readMsg() (eslMsg, error) {
	tp := textproto.NewReader(e.r)
	h := map[string]string{}
	for {
		line, err := tp.ReadLine()
		if err != nil {
			return eslMsg{}, err
		}
		if line == "" {
			if len(h) == 0 {
				continue
			}
			break
		}
		if i := strings.Index(line, ":"); i > 0 {
			h[strings.TrimSpace(line[:i])] = strings.TrimSpace(line[i+1:])
		}
	}
	m := eslMsg{Headers: h}
	if cl := h["Content-Length"]; cl != "" {
		n, err := strconv.Atoi(cl)
		if err != nil || n < 0 {
			return m, fmt.Errorf("bad content-length %q", cl)
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(e.r, buf); err != nil {
			return m, err
		}
		m.Body = string(buf)
	}
	return m, nil
}

func (e *ESL) readLoop() {
	var err error
	for {
		var m eslMsg
		m, err = e.readMsg()
		if err != nil {
			break
		}
		switch m.Headers["Content-Type"] {
		case "api/response", "command/reply":
			e.pmu.Lock()
			var ch chan eslMsg
			if len(e.pending) > 0 {
				ch = e.pending[0]
				e.pending = e.pending[1:]
			}
			e.pmu.Unlock()
			if ch != nil {
				ch <- m
			}
		case "text/event-json":
			ev := Event{}
			var raw map[string]any
			if json.Unmarshal([]byte(m.Body), &raw) == nil {
				for k, v := range raw {
					switch t := v.(type) {
					case string:
						ev[k] = t
					default:
						b, _ := json.Marshal(t)
						ev[k] = string(b)
					}
				}
				if e.onEvent != nil {
					e.safeEvent(ev)
				}
			}
		case "text/disconnect-notice":
			err = ErrESLClosed
		}
		if err != nil {
			break
		}
	}
	e.closeWith(err)
}

func (e *ESL) safeEvent(ev Event) {
	defer func() { _ = recover() }()
	e.onEvent(ev)
}

func (e *ESL) closeWith(err error) {
	e.once.Do(func() {
		if err == nil {
			err = ErrESLClosed
		}
		e.err = err
		e.conn.Close()
		close(e.done)
		e.pmu.Lock()
		for _, ch := range e.pending {
			close(ch)
		}
		e.pending = nil
		e.pmu.Unlock()
	})
}

func (e *ESL) Close()                { e.closeWith(ErrESLClosed) }
func (e *ESL) Done() <-chan struct{} { return e.done }

func (e *ESL) send(cmd string, timeout time.Duration) (eslMsg, error) {
	if strings.ContainsAny(cmd, "\r\n") {
		return eslMsg{}, errors.New("command contains a line break")
	}
	ch := make(chan eslMsg, 1)
	e.wmu.Lock()
	select {
	case <-e.done:
		e.wmu.Unlock()
		return eslMsg{}, ErrESLClosed
	default:
	}
	e.pmu.Lock()
	e.pending = append(e.pending, ch)
	e.pmu.Unlock()
	_ = e.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := e.conn.Write([]byte(cmd + "\n\n"))
	e.wmu.Unlock()
	if err != nil {
		e.closeWith(err)
		return eslMsg{}, err
	}
	select {
	case m, ok := <-ch:
		if !ok {
			return eslMsg{}, ErrESLClosed
		}
		return m, nil
	case <-time.After(timeout):
		return eslMsg{}, fmt.Errorf("phone engine did not answer in time (%s)", strings.Fields(cmd + " x")[1])
	case <-e.done:
		return eslMsg{}, ErrESLClosed
	}
}

// API runs a blocking API command and returns its text output.
func (e *ESL) API(cmd string) (string, error) {
	m, err := e.send("api "+cmd, 15*time.Second)
	if err != nil {
		return "", err
	}
	body := strings.TrimSpace(m.Body)
	if strings.HasPrefix(body, "-ERR") {
		return body, errors.New(body)
	}
	return body, nil
}

// BgAPI runs a command in the background; the result arrives as a BACKGROUND_JOB event.
func (e *ESL) BgAPI(cmd string) (string, error) {
	m, err := e.send("bgapi "+cmd, 10*time.Second)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(m.Headers["Reply-Text"], "+OK") {
		return "", errors.New(m.Headers["Reply-Text"])
	}
	return m.Headers["Job-UUID"], nil
}

func (e *ESL) Subscribe(events string) error {
	m, err := e.send("event json "+events, 10*time.Second)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(m.Headers["Reply-Text"], "+OK") {
		return errors.New(m.Headers["Reply-Text"])
	}
	return nil
}
