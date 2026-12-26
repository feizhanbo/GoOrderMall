package domain

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

type Admin struct {
	ID                     uint64
	Username, Hash, Status string
	Roles                  []string
	Deleted                bool
}
type Session struct {
	ID, AdminID uint64
	Expires     time.Time
	Revoked     bool
}
type Refresh struct {
	ID, SessionID, AdminID uint64
	Used                   bool
}

var account = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{3,31}$`)

func Account(v string) (string, bool) { ok := account.MatchString(v); return strings.ToLower(v), ok }
func Password(v string) bool {
	return utf8.ValidString(v) && utf8.RuneCountInString(v) >= 12 && utf8.RuneCountInString(v) <= 64 && len(v) <= 72
}
func Active(u Admin, s Session, now time.Time) bool {
	return !u.Deleted && u.Status == "NORMAL" && u.ID == s.AdminID && !s.Revoked && now.Before(s.Expires)
}
