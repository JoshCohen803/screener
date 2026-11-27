package main

import (
	"fmt"
	"html"
	"os"
	"path/filepath"
	"strings"
)

// Names used inside the phone engine. The screen never shows these.
const (
	confDevice1 = "ps_device1"
	confHandset = "ps_handset"
	confHold    = "ps_hold"
	eslPort     = 8021
)

func x(s string) string { return html.EscapeString(s) }

func param(name, value string) string {
	return fmt.Sprintf("<param name=\"%s\" value=\"%s\"/>", x(name), x(value))
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// BuildFreeSwitchXML builds the whole FreeSWITCH configuration as one file.
// It is written fresh every time the phone engine starts; FreeSWITCH's own sample config is never used.
func BuildFreeSwitchXML(s Settings, logDir string) string {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format, a...); b.WriteString("\n") }
	raw := func(s string) { b.WriteString(s); b.WriteString("\n") }

	w(`<?xml version="1.0" encoding="utf-8"?>`)
	w(`<!-- Written by Screener. Do not edit: it is replaced every time the phone system starts. -->`)
	w(`<document type="freeswitch/xml">`)
	if ip := strings.TrimSpace(s.Audio.LocalIP); ip != "" {
		w(`<X-PRE-PROCESS cmd="set" data="ps_sip_ip=%s"/>`, x(ip))
	} else {
		w(`<X-PRE-PROCESS cmd="set" data="ps_sip_ip=$${local_ip_v4}"/>`)
	}
	w(`<section name="configuration" description="Various Configuration">`)

	// Core
	w(`<configuration name="switch.conf" description="Core">`)
	w(`<settings>`)
	raw(param("colorize-console", "false"))
	raw(param("max-sessions", "60"))
	raw(param("sessions-per-second", "20"))
	raw(param("loglevel", "info"))
	raw(param("dump-cores", "no"))
	raw(param("rtp-start-port", fmt.Sprint(s.Audio.RTPPortStart)))
	raw(param("rtp-end-port", fmt.Sprint(s.Audio.RTPPortEnd)))
	raw(param("rtp-enable-zrtp", "false"))
	raw(param("max-db-handles", "50"))
	w(`</settings></configuration>`)

	w(`<configuration name="modules.conf" description="Modules"><modules>`)
	for _, m := range []string{"mod_logfile", "mod_event_socket", "mod_commands", "mod_dptools", "mod_dialplan_xml",
		"mod_sndfile", "mod_tone_stream", "mod_conference", "mod_loopback", "mod_sofia", "mod_portaudio"} {
		w(`<load module="%s"/>`, m)
	}
	w(`</modules></configuration>`)

	w(`<configuration name="logfile.conf" description="File Logging"><settings>`)
	raw(param("rotate-on-hup", "true"))
	w(`</settings><profiles><profile name="default"><settings>`)
	raw(param("logfile", filepath.Join(logDir, "engine.log")))
	raw(param("rollover", "10485760"))
	raw(param("maximum-rotate", "30"))
	raw(param("uuid", "true"))
	w(`</settings><mappings><map name="all" value="info,notice,warning,err,crit,alert"/></mappings></profile></profiles></configuration>`)

	w(`<configuration name="event_socket.conf" description="Socket Client"><settings>`)
	raw(param("nat-map", "false"))
	raw(param("listen-ip", "127.0.0.1"))
	raw(param("listen-port", fmt.Sprint(eslPort)))
	raw(param("password", s.ESLPassword))
	raw(param("apply-inbound-acl", "loopback.auto"))
	w(`</settings></configuration>`)

	// SIP
	w(`<configuration name="sofia.conf" description="sofia Endpoint">`)
	w(`<global_settings>`)
	raw(param("log-level", "0"))
	raw(param("debug-presence", "0"))
	w(`</global_settings><profiles>`)

	ext := s.Audio.ExternalIP
	// external: the SIP provider accounts.
	w(`<profile name="external"><gateways>`)
	for _, p := range s.Providers {
		if !p.Enabled || strings.TrimSpace(p.Server) == "" || strings.TrimSpace(p.Username) == "" {
			continue
		}
		domain := strings.TrimSpace(p.Domain)
		if domain == "" {
			domain = hostOnly(p.Server)
		}
		w(`<gateway name="%s">`, x(p.ID))
		raw(param("username", p.Username))
		if p.AuthUser != "" {
			raw(param("auth-username", p.AuthUser))
		}
		raw(param("password", p.Password))
		raw(param("realm", domain))
		raw(param("from-domain", domain))
		raw(param("from-user", p.Username))
		raw(param("proxy", strings.TrimSpace(p.Server)))
		raw(param("register-proxy", strings.TrimSpace(p.Server)))
		if strings.TrimSpace(p.Proxy) != "" {
			raw(param("outbound-proxy", strings.TrimSpace(p.Proxy)))
		}
		raw(param("register", boolStr(p.Register)))
		secs := p.RegisterSecs
		if secs < 30 {
			secs = 60
		}
		raw(param("expire-seconds", fmt.Sprint(secs)))
		raw(param("retry-seconds", "30"))
		raw(param("caller-id-in-from", boolStr(digitsOnly(p.CallerID) != "")))
		raw(param("context", "public"))
		w(`<variables><variable name="ps_provider" value="%s" direction="inbound"/></variables>`, x(p.ID))
		w(`</gateway>`)
	}
	w(`</gateways><settings>`)
	raw(param("context", "public"))
	raw(param("dialplan", "XML"))
	raw(param("sip-port", fmt.Sprint(s.Audio.LocalSIPPort)))
	raw(param("sip-ip", "$${ps_sip_ip}"))
	raw(param("rtp-ip", "$${ps_sip_ip}"))
	if ext != "" {
		raw(param("ext-sip-ip", ext))
		raw(param("ext-rtp-ip", ext))
	}
	raw(param("auth-calls", "false"))
	raw(param("accept-blind-reg", "false"))
	raw(param("accept-blind-auth", "false"))
	raw(param("manage-presence", "false"))
	raw(param("inbound-codec-prefs", "PCMU,PCMA"))
	raw(param("outbound-codec-prefs", "PCMU,PCMA"))
	raw(param("inbound-codec-negotiation", "generous"))
	raw(param("rtp-timer-name", "soft"))
	raw(param("dtmf-type", "rfc2833"))
	raw(param("local-network-acl", "localnet.auto"))
	raw(param("nonce-ttl", "60"))
	raw(param("hold-music", "silence"))
	raw(param("apply-nat-acl", "nat.auto"))
	raw(param("enable-timer", "false"))
	raw(param("enable-100rel", "false"))
	raw(param("user-agent-string", "Screener"))
	w(`</settings></profile>`)

	// handset: the desk phone.
	if s.Handset.Enabled {
		hasPw := s.Handset.Password != ""
		hext := s.Handset.ExternalIP
		w(`<profile name="handset"><settings>`)
		raw(param("context", "handset"))
		raw(param("dialplan", "XML"))
		raw(param("sip-port", fmt.Sprint(s.Handset.LocalPort)))
		raw(param("sip-ip", "$${ps_sip_ip}"))
		raw(param("rtp-ip", "$${ps_sip_ip}"))
		if hext != "" {
			raw(param("ext-sip-ip", hext))
			raw(param("ext-rtp-ip", hext))
		}
		raw(param("auth-calls", boolStr(hasPw)))
		raw(param("accept-blind-reg", boolStr(!hasPw)))
		raw(param("force-register-domain", handsetDomain(s)))
		raw(param("force-register-db-domain", handsetDomain(s)))
		raw(param("force-subscription-domain", handsetDomain(s)))
		raw(param("challenge-realm", "auto_from"))
		raw(param("manage-presence", "false"))
		raw(param("inbound-codec-prefs", "G722,PCMU,PCMA"))
		raw(param("outbound-codec-prefs", "G722,PCMU,PCMA"))
		raw(param("rtp-timer-name", "soft"))
		raw(param("dtmf-type", "rfc2833"))
		raw(param("local-network-acl", "localnet.auto"))
		raw(param("hold-music", "silence"))
		raw(param("user-agent-string", "Screener"))
		w(`</settings></profile>`)
	}
	w(`</profiles></configuration>`)

	// Conferences used as the mixers for each device and for hold.
	w(`<configuration name="conference.conf" description="Audio Conference">`)
	w(`<profiles>`)
	for _, pr := range []struct{ name, rate string }{{"ps_dev", fmt.Sprint(s.Audio.SampleRate)}, {"ps_hs", "16000"}, {"ps_hold", "16000"}} {
		w(`<profile name="%s">`, pr.name)
		raw(param("rate", pr.rate))
		raw(param("interval", fmt.Sprint(s.Audio.PacketMs)))
		raw(param("energy-level", "0"))
		raw(param("comfort-noise", "false"))
		raw(param("caller-controls", "none"))
		raw(param("moderator-controls", "none"))
		raw(param("max-members", "40"))
		raw(param("auto-gain-level", "0"))
		w(`</profile>`)
	}
	w(`</profiles></configuration>`)

	// Sound devices (Axia IP-Audio Driver channels show up as Windows sound devices).
	ar := fmt.Sprint(s.Audio.SampleRate)
	pm := fmt.Sprint(s.Audio.PacketMs)
	w(`<configuration name="portaudio.conf" description="Soundcard Endpoint"><settings>`)
	raw(param("indev", ""))
	raw(param("outdev", ""))
	raw(param("dialplan", "XML"))
	raw(param("context", "portaudio"))
	raw(param("hold-file", ""))
	raw(param("sample-rate", ar))
	raw(param("codec-ms", pm))
	w(`</settings><streams>`)
	if dev1Configured(s) {
		w(`<stream name="dev1">`)
		raw(param("indev", s.Audio.Device1.Input))
		raw(param("outdev", s.Audio.Device1.Output))
		raw(param("sample-rate", ar))
		raw(param("codec-ms", pm))
		raw(param("channels", "1"))
		w(`</stream>`)
	}
	if strings.TrimSpace(s.Audio.MusicOnHold) != "" {
		w(`<stream name="moh">`)
		raw(param("indev", s.Audio.MusicOnHold))
		raw(param("sample-rate", ar))
		raw(param("codec-ms", pm))
		raw(param("channels", "1"))
		w(`</stream>`)
	}
	w(`</streams><endpoints>`)
	if dev1Configured(s) {
		w(`<endpoint name="device1">%s%s</endpoint>`, param("instream", "dev1:0"), param("outstream", "dev1:0"))
	}
	if strings.TrimSpace(s.Audio.MusicOnHold) != "" {
		w(`<endpoint name="moh">%s</endpoint>`, param("instream", "moh:0"))
	}
	w(`</endpoints></configuration>`)
	w(`</section>`)

	// Dialplan: every call from a provider waits (ringing) until the screen answers it.
	w(`<section name="dialplan" description="Regex/XML Dialplan">`)
	w(`<context name="public"><extension name="screener"><condition field="destination_number" expression="^(.*)$">`)
	w(`<action application="set" data="ps_inbound=true"/>`)
	w(`<action application="set" data="hangup_after_bridge=false"/>`)
	w(`<action application="ring_ready"/>`)
	w(`<action application="park"/>`)
	w(`</condition></extension></context>`)
	// Test calls (Admin > Test calls) come from inside the engine only: no SIP profile uses this context.
	// The test caller's own side: records everything it hears, and beeps every few seconds.
	w(`<context name="pstest"><extension name="test-caller"><condition field="destination_number" expression="^ps_test_caller$">`)
	w(`<action application="set" data="RECORD_READ_ONLY=true"/>`)
	w(`<action application="record_session" data="${ps_rec_file}"/>`)
	w(`<action application="playback" data="tone_stream://%%(300,4700,880);loops=-1"/>`)
	w(`</condition></extension>`)
	w(`<extension name="line-caller"><condition field="destination_number" expression="^ps_line_caller$">`)
	w(`<action application="set" data="RECORD_READ_ONLY=true"/>`)
	w(`<action application="record_session" data="${ps_rec_file}"/>`)
	w(`<action application="playback" data="tone_stream://%%(500,1000,880);loops=-1"/>`)
	w(`</condition></extension>`)
	w(`<extension name="test"><condition field="destination_number" expression="^(.*)$">`)
	w(`<action application="set" data="ps_inbound=true"/>`)
	w(`<action application="set" data="ps_test=true"/>`)
	w(`<action application="set" data="hangup_after_bridge=false"/>`)
	w(`<action application="ring_ready"/>`)
	w(`<action application="park"/>`)
	w(`</condition></extension></context>`)
	w(`<context name="handset"><extension name="no-calls-from-handset"><condition field="destination_number" expression="^(.*)$">`)
	w(`<action application="respond" data="403 Forbidden"/>`)
	w(`</condition></extension></context>`)
	w(`<context name="portaudio"><extension name="none"><condition field="destination_number" expression="^(.*)$">`)
	w(`<action application="hangup"/>`)
	w(`</condition></extension></context>`)
	w(`</section>`)

	// Directory: the handset's sign-in.
	w(`<section name="directory" description="User Directory">`)
	w(`<domain name="%s"><users><user id="%s"><params>`, x(handsetDomain(s)), x(s.Handset.User))
	if s.Handset.Password != "" {
		raw(param("password", s.Handset.Password))
	}
	w(`</params></user></users></domain>`)
	w(`</section>`)
	w(`</document>`)
	return b.String()
}

func hostOnly(server string) string {
	s := strings.TrimSpace(server)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "sip:"), "sips:")
	if i := strings.Index(s, ";"); i >= 0 {
		s = s[:i]
	}
	if strings.HasPrefix(s, "[") {
		if i := strings.Index(s, "]"); i > 0 {
			return s[1:i]
		}
	}
	if i := strings.LastIndex(s, ":"); i > 0 && strings.Count(s, ":") == 1 {
		s = s[:i]
	}
	return s
}

// WriteFreeSwitchConfig writes freeswitch.xml into confDir.
func WriteFreeSwitchConfig(s Settings, confDir, logDir string) error {
	if err := os.MkdirAll(confDir, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(confDir, "freeswitch.xml.tmp")
	if err := os.WriteFile(tmp, []byte(BuildFreeSwitchXML(s, logDir)), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(confDir, "freeswitch.xml"))
}

// handsetDomain: the domain the handset signs in to. Blank in settings means any domain is
// accepted (the phone's own domain setting doesn't matter).
func handsetDomain(s Settings) string {
	if d := strings.TrimSpace(s.Handset.Domain); d != "" {
		return d
	}
	return "screener"
}

// ScrubFreeSwitchConfig runs once the engine has read its settings: it rewrites the engine's
// settings file with the passwords taken out, and deletes the copy the engine keeps in its log
// folder, so no password stays readable on disk. The engine keeps what it loaded in memory, and
// the full file is written again (briefly) at the next start.
func ScrubFreeSwitchConfig(s Settings, confDir, logDir string) {
	c := s
	c.Providers = append([]Provider(nil), s.Providers...)
	for i := range c.Providers {
		if c.Providers[i].Password != "" {
			c.Providers[i].Password = "removed"
		}
	}
	if c.Handset.Password != "" {
		c.Handset.Password = "removed"
	}
	tmp := filepath.Join(confDir, "freeswitch.xml.tmp")
	if os.WriteFile(tmp, []byte(BuildFreeSwitchXML(c, logDir)), 0o600) == nil {
		_ = os.Rename(tmp, filepath.Join(confDir, "freeswitch.xml"))
	}
	_ = os.Remove(filepath.Join(logDir, "freeswitch.xml.fsxml"))
}

// dev1Configured reports whether Device 1 is on and has both sound channels chosen.
func dev1Configured(s Settings) bool {
	return s.Audio.Device1.Enabled && strings.TrimSpace(s.Audio.Device1.Output) != "" && strings.TrimSpace(s.Audio.Device1.Input) != ""
}
