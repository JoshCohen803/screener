package main

// User accounts (0.3.0). Everyone signs in with a username and password. The role decides
// what they can do: Screener, Host or Admin. The built-in "admin" account always exists once
// set up and can't be removed or demoted. Passwords are kept as bcrypt hashes only.

import (
	"errors"
	"regexp"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

const (
	RoleScreener = "screener"
	RoleHost     = "host"
	RoleAdmin    = "admin"
	adminUser    = "admin"
)

type User struct {
	Name    string `json:"name"`
	Role    string `json:"role"`
	Hash    string `json:"hash"`
	Builtin bool   `json:"builtin,omitempty"`
	// Gen goes up when the password or role changes or the user is removed, which signs
	// that user out everywhere.
	Gen int `json:"gen"`
}

var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("not a real password"), bcrypt.DefaultCost)

var userNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._'-]{0,29}$`)

func validRole(r string) bool { return r == RoleScreener || r == RoleHost || r == RoleAdmin }

func roleLabel(r string) string {
	switch r {
	case RoleAdmin:
		return "Admin"
	case RoleHost:
		return "Host"
	}
	return "Screener"
}

// migrateUsers turns the pre-0.3.0 Admin password into the built-in admin user.
func migrateUsers(s *Settings) bool {
	if s.HostHash == "" && s.ScreenerHash == "" && (s.AdminHash == "" || findUser(s.Users, adminUser) >= 0) {
		return false
	}
	if findUser(s.Users, adminUser) < 0 && s.AdminHash != "" {
		s.Users = append([]User{{Name: adminUser, Role: RoleAdmin, Hash: s.AdminHash, Builtin: true}}, s.Users...)
	}
	s.HostHash, s.ScreenerHash = "", ""
	syncAdminHash(s)
	return true
}

// syncAdminHash keeps the pre-0.3.0 Admin password field equal to the built-in admin's
// password, so going back to an older version keeps the admin password working.
func syncAdminHash(s *Settings) {
	if i := findUser(s.Users, adminUser); i >= 0 {
		s.AdminHash = s.Users[i].Hash
	}
}

func findUser(us []User, name string) int {
	for i, u := range us {
		if strings.EqualFold(u.Name, strings.TrimSpace(name)) {
			return i
		}
	}
	return -1
}

func hashPassword(pw string) (string, error) {
	if len(pw) < 4 {
		return "", errors.New("Use a password of at least 4 characters.")
	}
	if len(pw) > 72 {
		return "", errors.New("Use a password of at most 72 characters.")
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	return string(h), err
}

// checkUser returns the user if name and password match.
func checkUser(us []User, name, pw string) (User, bool) {
	i := findUser(us, name)
	if i < 0 {
		// Same work as a real check, so a wrong name can't be told apart by timing.
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(pw))
		return User{}, false
	}
	if bcrypt.CompareHashAndPassword([]byte(us[i].Hash), []byte(pw)) != nil {
		return User{}, false
	}
	return us[i], true
}

// UserView is what the Users window shows (never the hash).
type UserView struct {
	Name    string `json:"name"`
	Role    string `json:"role"`
	Builtin bool   `json:"builtin"`
}

func userViews(us []User) []UserView {
	out := make([]UserView, 0, len(us))
	for _, u := range us {
		out = append(out, UserView{u.Name, u.Role, u.Builtin})
	}
	return out
}

// applyUserChange adds, edits or removes a user. oldName is empty to add.
func applyUserChange(s *Settings, action, oldName, name, role, password string) error {
	name = strings.TrimSpace(name)
	switch action {
	case "add":
		if !userNameRe.MatchString(name) {
			return errors.New("Use a username of 1 to 30 letters, numbers, spaces or . _ ' -")
		}
		if findUser(s.Users, name) >= 0 {
			return errors.New("That username is already taken.")
		}
		if !validRole(role) {
			return errors.New("Choose a role.")
		}
		h, err := hashPassword(password)
		if err != nil {
			return err
		}
		s.Users = append(s.Users, User{Name: name, Role: role, Hash: h})
	case "edit":
		i := findUser(s.Users, oldName)
		if i < 0 {
			return errors.New("That user no longer exists.")
		}
		u := s.Users[i]
		if !u.Builtin && name != "" && !strings.EqualFold(name, u.Name) {
			if !userNameRe.MatchString(name) {
				return errors.New("Use a username of 1 to 30 letters, numbers, spaces or . _ ' -")
			}
			if findUser(s.Users, name) >= 0 {
				return errors.New("That username is already taken.")
			}
			u.Name, u.Gen = name, u.Gen+1
		} else if !u.Builtin && name != "" {
			u.Name = name // only the capitals changed
		}
		if role != "" && role != u.Role {
			if u.Builtin {
				return errors.New("The admin account always has the Admin role.")
			}
			if !validRole(role) {
				return errors.New("Choose a role.")
			}
			u.Role, u.Gen = role, u.Gen+1
		}
		if password != "" {
			h, err := hashPassword(password)
			if err != nil {
				return err
			}
			u.Hash, u.Gen = h, u.Gen+1
		}
		s.Users[i] = u
	case "delete":
		i := findUser(s.Users, oldName)
		if i < 0 {
			return nil
		}
		if s.Users[i].Builtin {
			return errors.New("The admin account can't be removed.")
		}
		s.Users = append(s.Users[:i], s.Users[i+1:]...)
	default:
		return errors.New("unknown action")
	}
	return nil
}
