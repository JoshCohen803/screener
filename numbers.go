package main

import (
	"errors"
	"strings"
)

func digitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// InboundNumber applies the Number Rules to an incoming caller ID (strip +1).
func InboundNumber(raw string, stripPlusOne bool, withheld string) string {
	r := strings.TrimSpace(raw)
	l := strings.ToLower(r)
	if r == "" || l == "anonymous" || l == "restricted" || l == "unavailable" || l == "unknown" || l == "private" || l == "0000000000" {
		return "Withheld"
	}
	for _, w := range strings.Split(withheld, ",") {
		if w = strings.TrimSpace(w); w != "" && digitsOnly(w) == digitsOnly(r) {
			return "Withheld"
		}
	}
	d := digitsOnly(r)
	if d == "" {
		return r
	}
	if stripPlusOne && len(d) == 11 && d[0] == '1' {
		d = d[1:]
	}
	return d
}

// DialString turns what the producer typed into the digits sent to the provider.
func DialString(typed string, p Provider, loc LocationSettings) (string, error) {
	d := digitsOnly(typed)
	switch {
	case d == "":
		return "", errors.New("Type a phone number to call.")
	case d == "911" || d == "933" || strings.HasPrefix(d, "911") && len(d) <= 4:
		return "", errors.New("Emergency numbers can't be dialed from Screener. Use a regular phone.")
	case strings.HasPrefix(d, "011") || (loc.InternationalCode != "" && strings.HasPrefix(d, loc.InternationalCode) && len(d) > 11):
		return "", errors.New("International calls are turned off in this version.")
	}
	if len(d) == 7 && loc.LocalAreaCode != "" {
		d = loc.LocalAreaCode + d
	}
	if len(d) == 11 && d[0] == '1' {
		d = d[1:]
	}
	if len(d) != 10 {
		return "", errors.New("Use a 10-digit US number, for example 803 555 0123.")
	}
	if strings.HasPrefix(d, "900") || strings.HasPrefix(d[3:], "976") {
		return "", errors.New("Premium-rate numbers (900, 976) are blocked.")
	}
	if d[0] == '0' || d[0] == '1' {
		return "", errors.New("That isn't a valid US number.")
	}
	if p.AddOneTo10Digits {
		return "1" + d, nil
	}
	return d, nil
}

// LocationFor gives a rough location from the area code (caller ID only, no outside lookups).
func LocationFor(number string) string {
	d := digitsOnly(number)
	if len(d) == 11 && d[0] == '1' {
		d = d[1:]
	}
	if len(d) != 10 {
		return ""
	}
	return areaCodes[d[:3]]
}
