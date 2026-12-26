package infrastructure

import (
	"errors"
	"github.com/golang-jwt/jwt/v5"
	"strconv"
	"time"
)

type claims struct {
	Session string `json:"sid"`
	Realm   string `json:"realm"`
	jwt.RegisteredClaims
}
type Tokens struct{ key []byte }

func NewTokens(key []byte) (*Tokens, error) {
	if len(key) < 32 {
		return nil, errors.New("JWT key must contain at least 32 bytes")
	}
	return &Tokens{append([]byte(nil), key...)}, nil
}
func (t *Tokens) Sign(user, session uint64, now, expires time.Time, jti string) (string, error) {
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims{strconv.FormatUint(session, 10), "ADMIN", jwt.RegisteredClaims{Issuer: "ordersys", Subject: strconv.FormatUint(user, 10), Audience: jwt.ClaimStrings{"ordersys-admin"}, ExpiresAt: jwt.NewNumericDate(expires), IssuedAt: jwt.NewNumericDate(now), ID: jti}}).SignedString(t.key)
}
func (t *Tokens) Verify(raw string) (uint64, uint64, error) {
	if len(raw) == 0 || len(raw) > 4096 {
		return 0, 0, errors.New("invalid access token")
	}
	c := &claims{}
	token, e := jwt.ParseWithClaims(raw, c, func(token *jwt.Token) (interface{}, error) { return t.key, nil }, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer("ordersys"), jwt.WithAudience("ordersys-admin"), jwt.WithExpirationRequired(), jwt.WithIssuedAt())
	if e != nil || !token.Valid || c.Realm != "ADMIN" || c.IssuedAt == nil || c.ExpiresAt == nil || c.ID == "" || len(c.ID) > 64 || !c.ExpiresAt.After(c.IssuedAt.Time) || c.ExpiresAt.Sub(c.IssuedAt.Time) > 15*time.Minute || len(c.Audience) != 1 {
		return 0, 0, errors.New("invalid access token")
	}
	u, e1 := strconv.ParseUint(c.Subject, 10, 64)
	s, e2 := strconv.ParseUint(c.Session, 10, 64)
	if e1 != nil || e2 != nil || u == 0 || s == 0 || strconv.FormatUint(u, 10) != c.Subject || strconv.FormatUint(s, 10) != c.Session {
		return 0, 0, errors.New("invalid token identity")
	}
	return u, s, nil
}
