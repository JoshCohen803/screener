// fakefs pretends to be FreeSWITCH's event socket so Screener's call logic can be tested
// without phones. Test-only; never shipped.
package main

import (
	"bufio"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type conn struct {
	c  net.Conn
	mu sync.Mutex
}

var (
	mu      sync.Mutex
	clients []*conn
	calls   = map[string]map[string]string{} // uuid -> info
	history []string
)

func uuid() string {
	b := make([]byte, 16)
	rand.Read(b)
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func record(s string) {
	mu.Lock()
	history = append(history, time.Now().Format("15:04:05.000")+" "+s)
	mu.Unlock()
	log.Println(s)
}

func (c *conn) send(headers string, body string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if body != "" {
		fmt.Fprintf(c.c, "%sContent-Length: %d\n\n%s", headers, len(body), body)
	} else {
		fmt.Fprintf(c.c, "%s\n", headers)
	}
}

func emit(ev map[string]string) {
	b, _ := json.Marshal(ev)
	mu.Lock()
	cs := append([]*conn(nil), clients...)
	mu.Unlock()
	for _, c := range cs {
		c.send("Content-Type: text/event-json\n", string(b))
	}
}

func chanEvent(name, u string, extra map[string]string) {
	ev := map[string]string{"Event-Name": name, "Unique-ID": u}
	mu.Lock()
	for k, v := range calls[u] {
		ev[k] = v
	}
	mu.Unlock()
	for k, v := range extra {
		ev[k] = v
	}
	emit(ev)
}

func hangup(u, cause, disp string) {
	mu.Lock()
	_, ok := calls[u]
	mu.Unlock()
	if !ok {
		return
	}
	chanEvent("CHANNEL_HANGUP_COMPLETE", u, map[string]string{"Hangup-Cause": cause, "variable_sip_hangup_disposition": disp})
	mu.Lock()
	delete(calls, u)
	mu.Unlock()
}

var varsRe = regexp.MustCompile(`^\{([^}]*)\}(\S+)\s+&?(.*)$`)

func api(cmd string) string {
	f := strings.Fields(cmd)
	if len(f) == 0 {
		return "-ERR empty"
	}
	switch f[0] {
	case "module_exists":
		return "true"
	case "sofia":
		if len(f) >= 4 && f[1] == "xmlstatus" && f[2] == "gateway" {
			return "<gateway><name>" + f[3] + "</name><state>REGED</state><status>UP</status></gateway>"
		}
		return "+OK"
	case "sofia_contact":
		return "sofia/handset/sip:handset@10.1.1.50:5060"
	case "uuid_answer":
		chanEvent("CHANNEL_ANSWER", f[1], nil)
		return "+OK"
	case "uuid_transfer", "uuid_setvar":
		mu.Lock()
		_, ok := calls[f[1]]
		mu.Unlock()
		if !ok {
			return "-ERR No such channel!"
		}
		return "+OK"
	case "uuid_kill":
		go func() { time.Sleep(100 * time.Millisecond); hangup(f[1], strings.Join(f[2:], ""), "send_bye") }()
		return "+OK"
	case "uuid_exists":
		mu.Lock()
		_, ok := calls[f[1]]
		mu.Unlock()
		if ok {
			return "true"
		}
		return "false"
	case "pa":
		return `<xml><devices>
<device id="0" name="Microsoft Sound Mapper - Input" hostapi="MME" inputs="2" outputs="0" />
<device id="1" name="Livewire In 01 (Axia IP-Audio Dr" hostapi="MME" inputs="2" outputs="0" />
<device id="2" name="Livewire In 02 (Axia IP-Audio Dr" hostapi="MME" inputs="2" outputs="0" />
<device id="3" name="Livewire Out 01 (Axia IP-Audio D" hostapi="MME" inputs="0" outputs="2" />
<device id="4" name="Livewire In 01 (Axia IP-Audio Driver)" hostapi="Windows DirectSound" inputs="2" outputs="0" />
<device id="5" name="Livewire Out 01 (Axia IP-Audio Driver)" hostapi="Windows DirectSound" inputs="0" outputs="2" />
</devices><bindings><ring device="-1" /><input device="0" /><output device="3" /></bindings></xml>`
	case "hupall":
		mu.Lock()
		var us []string
		for u, c := range calls {
			if len(f) >= 4 && c["variable_"+f[2]] != f[3] {
				continue
			}
			us = append(us, u)
		}
		mu.Unlock()
		for _, u := range us {
			hangup(u, "NORMAL_CLEARING", "send_bye")
		}
		return "+OK"
	}
	return "+OK"
}

func bgapi(c *conn, cmd, job string) {
	time.Sleep(200 * time.Millisecond)
	reply := func(body string) {
		emit(map[string]string{"Event-Name": "BACKGROUND_JOB", "Job-UUID": job, "_body": body})
	}
	if strings.HasPrefix(cmd, "fsctl shutdown") {
		reply("+OK")
		time.Sleep(200 * time.Millisecond)
		record("shutdown")
		os.Exit(0)
	}
	if !strings.HasPrefix(cmd, "originate ") {
		reply("+OK")
		return
	}
	m := varsRe.FindStringSubmatch(strings.TrimPrefix(cmd, "originate "))
	if m == nil {
		reply("-ERR bad originate")
		return
	}
	vars := map[string]string{}
	for _, kv := range strings.Split(m[1], ",") {
		if i := strings.Index(kv, "="); i > 0 {
			vars[kv[:i]] = kv[i+1:]
		}
	}
	u := vars["origination_uuid"]
	if u == "" {
		u = uuid()
	}
	dest := m[2]
	info := map[string]string{"Call-Direction": "outbound", "Caller-Destination-Number": dest}
	for k, v := range vars {
		info["variable_"+k] = v
	}
	mu.Lock()
	calls[u] = info
	mu.Unlock()
	switch {
	case strings.HasPrefix(dest, "loopback/"):
		// Test call: the other end appears as a parked inbound call in context pstest.
		parts := strings.Split(dest, "/")
		b := uuid()
		mu.Lock()
		calls[b] = map[string]string{"Call-Direction": "inbound", "Channel-Name": "loopback/" + parts[1] + "-b",
			"Caller-Caller-ID-Number": vars["origination_caller_id_number"], "Caller-Caller-ID-Name": "TEST",
			"Caller-Destination-Number": parts[1], "variable_ps_inbound": "true", "variable_ps_test": "true", "variable_ps_test_call": "true"}
		mu.Unlock()
		record("loopback " + dest + " rec=" + vars["ps_rec_file"])
		chanEvent("CHANNEL_PARK", b, nil)
		reply("+OK " + u)
	case strings.HasPrefix(dest, "portaudio/"):
		if os.Getenv("FAKE_NO_AUDIO") != "" {
			mu.Lock()
			delete(calls, u)
			mu.Unlock()
			reply("-ERR USER_BUSY")
			return
		}
		chanEvent("CHANNEL_ANSWER", u, nil)
		reply("+OK " + u)
	case strings.HasPrefix(dest, "sofia/handset/"):
		time.Sleep(300 * time.Millisecond)
		chanEvent("CHANNEL_ANSWER", u, nil)
		reply("+OK " + u)
	case strings.HasPrefix(dest, "sofia/gateway/"):
		num := dest[strings.LastIndex(dest, "/")+1:]
		if strings.HasSuffix(num, "0000") {
			time.Sleep(1 * time.Second)
			mu.Lock()
			delete(calls, u)
			mu.Unlock()
			reply("-ERR USER_BUSY")
			return
		}
		if strings.HasSuffix(num, "0403") {
			// Like real FreeSWITCH: the channel's hangup (with the provider's SIP answer) comes before the job result.
			time.Sleep(500 * time.Millisecond)
			chanEvent("CHANNEL_HANGUP_COMPLETE", u, map[string]string{"Hangup-Cause": "CALL_REJECTED",
				"variable_sip_hangup_disposition": "recv_refuse", "variable_sip_term_status": "403", "variable_sip_term_phrase": "Forbidden"})
			mu.Lock()
			delete(calls, u)
			mu.Unlock()
			reply("-ERR CALL_REJECTED")
			return
		}
		time.Sleep(2 * time.Second)
		chanEvent("CHANNEL_ANSWER", u, nil)
		reply("+OK " + u)
		chanEvent("CHANNEL_PARK", u, nil)
	default:
		reply("-ERR SUBSCRIBER_ABSENT")
	}
}

func handle(nc net.Conn, password string) {
	c := &conn{c: nc}
	c.send("Content-Type: auth/request\n", "")
	r := bufio.NewReader(nc)
	readCmd := func() (string, error) {
		var lines []string
		for {
			l, err := r.ReadString('\n')
			if err != nil {
				return "", err
			}
			l = strings.TrimRight(l, "\r\n")
			if l == "" {
				if len(lines) == 0 {
					continue
				}
				return strings.Join(lines, "\n"), nil
			}
			lines = append(lines, l)
		}
	}
	cmd, err := readCmd()
	if err != nil {
		return
	}
	if cmd != "auth "+password {
		c.send("Content-Type: command/reply\nReply-Text: -ERR invalid\n", "")
		nc.Close()
		return
	}
	c.send("Content-Type: command/reply\nReply-Text: +OK accepted\n", "")
	mu.Lock()
	clients = append(clients, c)
	mu.Unlock()
	for {
		cmd, err := readCmd()
		if err != nil {
			return
		}
		switch {
		case strings.HasPrefix(cmd, "event "):
			c.send("Content-Type: command/reply\nReply-Text: +OK event listener enabled json\n", "")
		case strings.HasPrefix(cmd, "api "):
			res := api(strings.TrimPrefix(cmd, "api "))
			record("api " + strings.TrimPrefix(cmd, "api ") + " => " + strings.SplitN(res, "\n", 2)[0])
			c.send("Content-Type: api/response\n", res+"\n")
		case strings.HasPrefix(cmd, "bgapi "):
			job := uuid()
			record("bgapi " + strings.TrimPrefix(cmd, "bgapi "))
			c.send("Content-Type: command/reply\nReply-Text: +OK Job-UUID: "+job+"\nJob-UUID: "+job+"\n", "")
			go bgapi(c, strings.TrimPrefix(cmd, "bgapi "), job)
		default:
			c.send("Content-Type: command/reply\nReply-Text: -ERR command not found\n", "")
		}
	}
}

func main() {
	conf := ""
	for i, a := range os.Args {
		if a == "-conf" && i+1 < len(os.Args) {
			conf = os.Args[i+1]
		}
	}
	b, err := os.ReadFile(filepath.Join(conf, "freeswitch.xml"))
	if err != nil {
		log.Fatal(err)
	}
	pw := regexp.MustCompile(`<param name="password" value="([0-9a-f]{32})"/>`).FindSubmatch(b)
	if pw == nil {
		log.Fatal("no esl password")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:8021")
	if err != nil {
		log.Fatal(err)
	}
	http.HandleFunc("/ring", func(w http.ResponseWriter, r *http.Request) {
		u := uuid()
		gw := r.URL.Query().Get("gw")
		info := map[string]string{"Call-Direction": "inbound", "Caller-Caller-ID-Number": r.URL.Query().Get("from"),
			"Caller-Caller-ID-Name": r.URL.Query().Get("name"), "Caller-Destination-Number": "8035550100",
			"variable_ps_inbound": "true", "variable_sip_network_ip": "64.1.2.3"}
		if gw != "" {
			info["variable_sip_gateway"] = gw
			info["variable_ps_provider"] = gw
		}
		mu.Lock()
		calls[u] = info
		mu.Unlock()
		chanEvent("CHANNEL_PARK", u, nil)
		fmt.Fprintln(w, u)
	})
	http.HandleFunc("/hangup", func(w http.ResponseWriter, r *http.Request) {
		hangup(r.URL.Query().Get("uuid"), "NORMAL_CLEARING", "recv_bye")
	})
	http.HandleFunc("/handset-hangup", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		var hs string
		for u, c := range calls {
			if c["variable_ps_handset_leg"] == "true" {
				hs = u
			}
		}
		mu.Unlock()
		hangup(hs, "NORMAL_CLEARING", "recv_bye")
		fmt.Fprintln(w, hs)
	})
	http.HandleFunc("/history", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintln(w, strings.Join(history, "\n"))
	})
	go http.ListenAndServe("127.0.0.1:8099", nil)
	record("fake engine up")
	for {
		nc, err := ln.Accept()
		if err != nil {
			return
		}
		go handle(nc, string(pw[1]))
	}
}
