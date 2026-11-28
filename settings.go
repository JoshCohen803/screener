package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Provider is one SIP account. The user adds it by name and number of lines.
type Provider struct {
	ID        string `json:"id"`        // internal id, used as the FreeSWITCH gateway name
	Name      string `json:"name"`      // account name shown to the user
	LineLabel string `json:"lineLabel"` // label shown on the line boxes
	Lines     int    `json:"lines"`
	Enabled   bool   `json:"enabled"`

	Server       string `json:"server"`       // SIP server (registrar), host or host:port
	Proxy        string `json:"proxy"`        // outbound proxy, optional
	Username     string `json:"username"`     // account / user
	AuthUser     string `json:"authUser"`     // auth username, optional (defaults to Username)
	Password     string `json:"password"`     // never sent to the screen
	Domain       string `json:"domain"`       // realm / from-domain, optional (defaults to Server)
	CallerID     string `json:"callerId"`     // outbound caller ID number, optional
	PhoneNumber  string `json:"phoneNumber"`  // this number's own DID, optional, used to recognise inbound calls
	Register     bool   `json:"register"`     // sign in (register) to the server
	RegisterSecs int    `json:"registerSecs"` // re-register interval
	MaxJitterMs  int    `json:"maxJitterMs"`

	AddOneTo10Digits    bool `json:"addOneTo10Digits"`    // Number Rules: prefix 1 when dialing 10+ digit numbers
	StripPlusOneInbound bool `json:"stripPlusOneInbound"` // Number Rules: strip +1 from incoming numbers

	ClosedLines []int `json:"closedLines,omitempty"` // lines (1 = first of this account) closed to new calls

	// Secret holds Username, AuthUser and Password encrypted, in the settings file only.
	Secret string `json:"secret,omitempty"`
}

type HandsetSettings struct {
	Enabled    bool   `json:"enabled"`
	AutoAnswer bool   `json:"autoAnswer"`
	User       string `json:"user"`
	Domain     string `json:"domain"`
	Password   string `json:"password"` // optional; blank = the handset signs in without a password
	LocalPort  int    `json:"localPort"`
	ExternalIP string `json:"externalIp"`
	Secret     string `json:"secret,omitempty"` // Password encrypted, in the settings file only
}

type DeviceSettings struct {
	Enabled bool   `json:"enabled"`
	Output  string `json:"output"` // Windows sound device name (part of it is enough), e.g. "Livewire Out 01"
	Input   string `json:"input"`  // e.g. "Livewire In 01" (mix-minus)
}

type AudioSettings struct {
	Device1      DeviceSettings `json:"device1"`
	MusicOnHold  string         `json:"musicOnHold"` // input device for program, e.g. "Livewire In 02"
	SampleRate   int            `json:"sampleRate"`
	PacketMs     int            `json:"packetMs"`
	RTPPortStart int            `json:"rtpPortStart"`
	RTPPortEnd   int            `json:"rtpPortEnd"`
	LocalSIPPort int            `json:"localSipPort"`
	LocalIP      string         `json:"localIp"`    // office network card address; blank = automatic
	ExternalIP   string         `json:"externalIp"` // NAT/Firewall, optional
}

type LocationSettings struct {
	CountryCode       string `json:"countryCode"`
	InternationalCode string `json:"internationalCode"`
	LongDistanceCode  string `json:"longDistanceCode"`
	LocalAreaCode     string `json:"localAreaCode"`
	MinDigits         int    `json:"minDigits"`
	WithheldNumbers   string `json:"withheldNumbers"` // comma separated, shown as "Withheld"
}

type Settings struct {
	Version int `json:"version"`
	WebPort int `json:"webPort"`
	// Before 0.3.0: one Admin password and optional shared Host/Screener passwords. The Admin
	// password becomes the built-in "admin" user; the shared ones are no longer used.
	AdminHash    string `json:"adminHash,omitempty"`
	HostHash     string `json:"hostHash,omitempty"`
	ScreenerHash string `json:"screenerHash,omitempty"`

	// Users sign in to the screen with a username and password (0.3.0+).
	Users []User `json:"users"`
	// ScreenerNoDevice1 stops Screener logins from putting callers on Device 1 (allowed by
	// default: the screener is usually also the producer).
	ScreenerNoDevice1 bool `json:"screenerNoDevice1"`

	Providers []Provider       `json:"providers"`
	Handset   HandsetSettings  `json:"handset"`
	Audio     AudioSettings    `json:"audio"`
	Location  LocationSettings `json:"location"`

	LogDays int `json:"logDays"`

	// NoAutoSaveCallers turns off saving a caller's name, location and point to their number
	// when a call ends (on by default).
	NoAutoSaveCallers bool `json:"noAutoSaveCallers"`

	// Accent is the screen's accent colour (#rrggbb); empty means the standard blue.
	Accent string `json:"accent"`
	// Style is the screen's look: "" (Classic), "studio", "tiles" or "desk".
	Style string `json:"style"`
	// LogoVer changes each time the station logo (data folder, public/logo) is replaced; 0 = none.
	LogoVer int64 `json:"logoVer"`
	// Dock = the Screener window on this PC is docked to the top of the screen:
	// "" (not docked), "small", "medium" or "large".
	Dock string `json:"dock,omitempty"`

	// PhonesOff = the phone engine is stopped on purpose (for example so other phone software
	// can use the SIP ports). A fresh install starts this way.
	PhonesOff bool `json:"phonesOff"`

	ESLPassword string `json:"eslPassword"` // internal, random, local only
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// DefaultSettings: no SIP accounts, no logins, nothing specific to one station.
func DefaultSettings() Settings {
	return Settings{
		Version:   2,
		WebPort:   8080,
		Providers: []Provider{},
		Handset:   HandsetSettings{Enabled: true, AutoAnswer: true, User: "handset", LocalPort: 5061},
		Audio: AudioSettings{
			Device1:      DeviceSettings{Enabled: true},
			SampleRate:   48000,
			PacketMs:     20,
			RTPPortStart: 5070,
			RTPPortEnd:   5099,
			LocalSIPPort: 5060,
		},
		Location:    LocationSettings{CountryCode: "1", InternationalCode: "011", LongDistanceCode: "1", MinDigits: 7},
		LogDays:     90,
		PhonesOff:   true,
		ESLPassword: randomHex(16),
	}
}

// NewProvider makes a blank account with the usual North American number rules.
func NewProvider(name string, lines int) Provider {
	return Provider{ID: "a" + randomHex(4), Name: name, LineLabel: name, Lines: lines, Enabled: true, Register: true,
		RegisterSecs: 60, MaxJitterMs: 20, AddOneTo10Digits: true, StripPlusOneInbound: true}
}

type SettingsStore struct {
	mu   sync.Mutex
	path string
	s    Settings
}

func LoadSettings(path string) (*SettingsStore, bool, error) {
	st := &SettingsStore{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		st.s = DefaultSettings()
		return st, true, st.saveLocked()
	}
	if err != nil {
		return nil, false, err
	}
	s := DefaultSettings()
	if err := json.Unmarshal(data, &s); err != nil {
		// Keep the broken file for inspection and start from defaults (engine stays stopped).
		_ = os.Rename(path, path+".broken-"+time.Now().Format("20060102-150405"))
		st.s = DefaultSettings()
		return st, true, st.saveLocked()
	}
	plain := decryptLogins(&s)
	if s.ESLPassword == "" {
		s.ESLPassword = randomHex(16)
	}
	if s.WebPort == 0 {
		s.WebPort = 8080
	}
	if s.LogDays <= 0 {
		s.LogDays = 90
	}
	migrated := migrateUsers(&s)
	st.s = s
	if migrated {
		_ = st.saveLocked()
	}
	if plain {
		// Logins were stored readable (older file): save them encrypted now, and the backup too.
		if err := st.saveLocked(); err == nil {
			_ = copyFile(path, path+".bak")
		}
	}
	return st, false, nil
}

func (st *SettingsStore) Get() Settings {
	st.mu.Lock()
	defer st.mu.Unlock()
	c := st.s
	c.Providers = append([]Provider(nil), st.s.Providers...)
	c.Users = append([]User(nil), st.s.Users...)
	return c
}

func (st *SettingsStore) Update(fn func(s *Settings)) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	fn(&st.s)
	return st.saveLocked()
}

func (st *SettingsStore) saveLocked() error {
	disk, err := encryptLogins(st.s)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(st.path), 0o700); err != nil {
		return err
	}
	tmp := st.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	// Keep the previous version as a backup.
	if _, err := os.Stat(st.path); err == nil {
		_ = copyFile(st.path, st.path+".bak")
	}
	return os.Rename(tmp, st.path)
}

func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o600)
}
