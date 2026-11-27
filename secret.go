package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
)

// Logins (SIP user names and passwords, the handset password) are kept readable only in memory.
// In the settings file they are encrypted: on Windows with DPAPI, tied to the Windows account the
// Screener service runs as, so a copy of the file is useless on another PC or account.

type loginSecret struct {
	U string `json:"u,omitempty"`
	A string `json:"a,omitempty"`
	P string `json:"p,omitempty"`
}

func sealJSON(v any) (string, error) {
	b, _ := json.Marshal(v)
	enc, err := protect(b)
	if err != nil {
		return "", fmt.Errorf("couldn't encrypt the logins: %w", err)
	}
	return secretPrefix + base64.StdEncoding.EncodeToString(enc), nil
}

func openJSON(s string, v any) error {
	if len(s) < len(secretPrefix) || s[:len(secretPrefix)] != secretPrefix {
		return fmt.Errorf("unknown encryption")
	}
	raw, err := base64.StdEncoding.DecodeString(s[len(secretPrefix):])
	if err != nil {
		return err
	}
	b, err := unprotect(raw)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// encryptLogins returns a copy for the settings file: logins moved into Secret, readable fields blank.
func encryptLogins(s Settings) (Settings, error) {
	out := s
	out.Providers = make([]Provider, len(s.Providers))
	for i, p := range s.Providers {
		p.Secret = ""
		if p.Username != "" || p.AuthUser != "" || p.Password != "" {
			sec, err := sealJSON(loginSecret{U: p.Username, A: p.AuthUser, P: p.Password})
			if err != nil {
				return out, err
			}
			p.Secret = sec
		}
		p.Username, p.AuthUser, p.Password = "", "", ""
		out.Providers[i] = p
	}
	out.Handset.Secret = ""
	if s.Handset.Password != "" {
		sec, err := sealJSON(loginSecret{P: s.Handset.Password})
		if err != nil {
			return out, err
		}
		out.Handset.Secret = sec
	}
	out.Handset.Password = ""
	return out, nil
}

// decryptLogins fills the readable fields from Secret. It reports true if the file had readable logins.
// A login that can't be decrypted (file from another PC) is left blank, so that account shows "Not set up".
func decryptLogins(s *Settings) (hadPlain bool) {
	for i := range s.Providers {
		p := &s.Providers[i]
		if p.Username != "" || p.AuthUser != "" || p.Password != "" {
			hadPlain = true
		}
		if p.Secret != "" {
			var ls loginSecret
			if openJSON(p.Secret, &ls) == nil {
				p.Username, p.AuthUser, p.Password = ls.U, ls.A, ls.P
			}
		}
		p.Secret = ""
	}
	if s.Handset.Password != "" {
		hadPlain = true
	}
	if s.Handset.Secret != "" {
		var ls loginSecret
		if openJSON(s.Handset.Secret, &ls) == nil {
			s.Handset.Password = ls.P
		}
	}
	s.Handset.Secret = ""
	return hadPlain
}
