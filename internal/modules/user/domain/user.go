package domain

import (
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

type User struct {
	ID                     uint64
	Username, Hash, Status string
	Nickname, AvatarURL    *string
	Deleted                bool
}
type Session struct {
	ID, UserID uint64
	Expires    time.Time
	Revoked    bool
}
type Refresh struct {
	ID, SessionID, UserID uint64
	Used                  bool
}

var account = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{3,31}$`)

func Account(v string) (string, bool) { ok := account.MatchString(v); return strings.ToLower(v), ok }
func Password(v string) bool {
	return utf8.ValidString(v) && utf8.RuneCountInString(v) >= 12 && utf8.RuneCountInString(v) <= 64 && len(v) <= 72
}
func Nickname(v *string) bool {
	return v == nil || (utf8.ValidString(*v) && utf8.RuneCountInString(*v) >= 1 && utf8.RuneCountInString(*v) <= 64)
}
func Avatar(v *string) bool {
	if v == nil {
		return true
	}
	if !utf8.ValidString(*v) || utf8.RuneCountInString(*v) > 512 || !strings.HasPrefix(*v, "https://") {
		return false
	}
	u, e := url.Parse(*v)
	return e == nil && u.Scheme == "https" && u.Host != ""
}
func Active(u User, s Session, now time.Time) bool {
	return !u.Deleted && u.Status == "NORMAL" && u.ID == s.UserID && !s.Revoked && now.Before(s.Expires)
}
