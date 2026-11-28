package main

// Settings backup: one file to export and import (Admin > Settings backup).
// It holds the settings, the directory and, if asked, the call history. SIP logins are only
// included when the admin types a backup password; they are then encrypted with that password
// (scrypt + AES-256-GCM), so the file works on another PC. Without a password the file has no logins.

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/scrypt"
)

const backupFormat = "screener-backup"

type BackupFile struct {
	Format    string   `json:"format"`
	Version   int      `json:"version"`
	App       string   `json:"app"`
	Created   string   `json:"created"`
	Settings  Settings `json:"settings"`
	Logins    string   `json:"logins,omitempty"`    // encrypted with the backup password
	Directory string   `json:"directory,omitempty"` // directory.txt as it is
	History   string   `json:"history,omitempty"`   // call-history.txt as it is (optional)
}

type backupLogins struct {
	Providers map[string]loginSecret `json:"providers"` // by account name
	Handset   string                 `json:"handset"`
}

func backupKey(password string, salt []byte) ([]byte, error) {
	return scrypt.Key([]byte(password), salt, 1<<15, 8, 1, 32)
}

func encryptWithPassword(password string, plain []byte) (string, error) {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	key, err := backupKey(password, salt)
	if err != nil {
		return "", err
	}
	blk, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(blk)
	nonce := make([]byte, gcm.NonceSize())
	_, _ = rand.Read(nonce)
	out := append(append(salt, nonce...), gcm.Seal(nil, nonce, plain, nil)...)
	return base64.StdEncoding.EncodeToString(out), nil
}

func decryptWithPassword(password, data string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil || len(raw) < 16+12+16 {
		return nil, errors.New("the logins in the backup are damaged")
	}
	key, err := backupKey(password, raw[:16])
	if err != nil {
		return nil, err
	}
	blk, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(blk)
	plain, err := gcm.Open(nil, raw[16:28], raw[28:], nil)
	if err != nil {
		return nil, errors.New("wrong backup password")
	}
	return plain, nil
}

// MakeBackup builds the backup file.
func (a *App) MakeBackup(password string, withHistory bool) ([]byte, error) {
	s := a.settings.Get()
	b := BackupFile{Format: backupFormat, Version: 1, App: appTitle + " " + Version, Created: time.Now().Format("2006-01-02 15:04")}
	lg := backupLogins{Providers: map[string]loginSecret{}, Handset: s.Handset.Password}
	clean := s
	clean.Providers = make([]Provider, len(s.Providers))
	for i, p := range s.Providers {
		lg.Providers[p.Name] = loginSecret{U: p.Username, A: p.AuthUser, P: p.Password}
		p.Username, p.AuthUser, p.Password, p.Secret = "", "", "", ""
		clean.Providers[i] = p
	}
	clean.Handset.Password, clean.Handset.Secret = "", ""
	clean.ESLPassword = ""
	clean.AdminHash, clean.HostHash, clean.ScreenerHash = "", "", ""
	clean.Users = nil // logins to the screen stay on each PC
	b.Settings = clean
	if password != "" {
		if len(password) < 6 {
			return nil, errors.New("Use a backup password of at least 6 characters.")
		}
		pj, _ := json.Marshal(lg)
		enc, err := encryptWithPassword(password, pj)
		if err != nil {
			return nil, err
		}
		b.Logins = enc
	}
	if d, err := os.ReadFile(a.engine.callers.dirF); err == nil {
		b.Directory = string(d)
	}
	if withHistory {
		if h, err := os.ReadFile(a.engine.callers.histF); err == nil {
			b.History = string(h)
		}
	}
	a.log.System("Settings backup made (logins %v, call history %v)", password != "", withHistory)
	return json.MarshalIndent(b, "", " ")
}

func parseBackup(data []byte) (*BackupFile, error) {
	var b BackupFile
	if err := json.Unmarshal(data, &b); err != nil || b.Format != backupFormat {
		return nil, errors.New("This isn't a Screener backup file.")
	}
	if b.Version > 1 {
		return nil, errors.New("This backup was made by a newer Screener. Update Screener first.")
	}
	return &b, nil
}

// BackupSummary describes a backup before it is used.
func BackupSummary(b *BackupFile) map[string]any {
	accts := []string{}
	for _, p := range b.Settings.Providers {
		accts = append(accts, fmt.Sprintf("%s (%d line%s)", p.Name, p.Lines, map[bool]string{true: "", false: "s"}[p.Lines == 1]))
	}
	count := func(s string) int {
		n := 0
		for _, l := range strings.Split(s, "\n") {
			if strings.TrimSpace(l) != "" {
				n++
			}
		}
		if n > 0 {
			n-- // header line
		}
		return n
	}
	return map[string]any{"created": b.Created, "app": b.App, "accounts": accts, "hasLogins": b.Logins != "",
		"directory": count(b.Directory), "history": count(b.History)}
}

// RestoreBackup puts a backup's settings (and directory / history if chosen) on this PC.
// This PC's user logins and its phones on/off state are kept.
// Logins come from the backup when its password is given; otherwise an account keeps this PC's
// login if it has the same name, or starts with no login.
func (a *App) RestoreBackup(b *BackupFile, password string, useDirectory, useHistory bool) error {
	var lg *backupLogins
	if password != "" {
		if b.Logins == "" {
			return errors.New("This backup has no logins in it. Leave the backup password blank.")
		}
		plain, err := decryptWithPassword(password, b.Logins)
		if err != nil {
			return errors.New("Wrong backup password.")
		}
		lg = &backupLogins{}
		if err := json.Unmarshal(plain, lg); err != nil {
			return errors.New("The logins in the backup are damaged.")
		}
	}
	total := 0
	for _, p := range b.Settings.Providers {
		if p.ID == "" || p.Name == "" || p.Lines < 1 {
			return errors.New("The backup's SIP accounts are damaged.")
		}
		total += p.Lines
	}
	if total > 12 {
		return errors.New("The backup has more than 12 lines.")
	}
	cur := a.settings.Get()
	byName := map[string]Provider{}
	for _, p := range cur.Providers {
		byName[strings.ToLower(p.Name)] = p
	}
	err := a.settings.Update(func(s *Settings) {
		n := b.Settings
		n.AdminHash, n.HostHash, n.ScreenerHash = s.AdminHash, "", ""
		n.Users, n.ScreenerNoDevice1 = s.Users, s.ScreenerNoDevice1
		n.LogoVer = s.LogoVer // the logo picture itself stays on each PC
		n.Dock = s.Dock
		n.ESLPassword, n.PhonesOff, n.WebPort = s.ESLPassword, s.PhonesOff, s.WebPort
		n.Version = s.Version
		n.Providers = make([]Provider, len(b.Settings.Providers))
		for i, p := range b.Settings.Providers {
			p.Secret = ""
			if lg != nil {
				l := lg.Providers[p.Name]
				p.Username, p.AuthUser, p.Password = l.U, l.A, l.P
			} else if old, ok := byName[strings.ToLower(p.Name)]; ok {
				p.Username, p.AuthUser, p.Password = old.Username, old.AuthUser, old.Password
			}
			n.Providers[i] = p
		}
		n.Handset.Secret = ""
		if lg != nil {
			n.Handset.Password = lg.Handset
		} else {
			n.Handset.Password = s.Handset.Password
		}
		*s = n
	})
	if err != nil {
		return err
	}
	c := a.engine.callers
	if useDirectory && b.Directory != "" {
		if err := c.replaceFile(c.dirF, b.Directory); err != nil {
			return err
		}
	}
	if useHistory && b.History != "" {
		if err := c.replaceFile(c.histF, b.History); err != nil {
			return err
		}
	}
	a.log.System("Settings restored from a backup made %s by %s (logins %v, directory %v, history %v)", b.Created, b.App, lg != nil, useDirectory, useHistory)
	a.engine.RefreshFlags()
	a.engine.Restart("settings restored from a backup")
	return nil
}

// replaceFile swaps in a new directory or history file (the old one is kept as .bak) and reloads.
func (c *CallerStore) replaceFile(path, content string) error {
	c.mu.Lock()
	if _, err := os.Stat(path); err == nil {
		_ = os.Rename(path, path+".bak")
	}
	defer c.mu.Unlock()
	err := os.WriteFile(path, []byte(content), 0o644)
	c.hist, c.counts, c.dir = nil, map[string]int{}, map[string]DirEntry{}
	_ = c.loadHistory()
	_ = c.loadDirectory()
	return err
}
