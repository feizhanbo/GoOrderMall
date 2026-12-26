package application

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"golang.org/x/crypto/bcrypt"
	risk "ordersys/internal/modules/risk/api"
	"ordersys/internal/modules/user/api"
	"ordersys/internal/modules/user/domain"
	"ordersys/internal/shared/contract"
	"strconv"
	"time"
)

type Service struct {
	store   Store
	codec   TokenCodec
	risk    risk.Service
	timeout time.Duration
	dummy   []byte
}

func New(ctx context.Context, store Store, codec TokenCodec, riskService risk.Service, timeout time.Duration) (*Service, error) {
	if store == nil || codec == nil || riskService == nil || timeout <= 0 {
		return nil, errors.New("invalid user dependencies")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if e := store.Check(ctx); e != nil {
		return nil, e
	}
	dummy, e := bcrypt.GenerateFromPassword([]byte("non-account-placeholder-password"), 12)
	if e != nil {
		return nil, e
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	return &Service{store, codec, riskService, timeout, dummy}, nil
}
func view(u domain.User) api.User {
	return api.User{ID: contract.ID(strconv.FormatUint(u.ID, 10)), Username: u.Username, Nickname: u.Nickname, AvatarURL: u.AvatarURL}
}
func random(n int) ([]byte, error) {
	b := make([]byte, n)
	_, e := rand.Read(b)
	if e != nil {
		return nil, &api.Fault{Code: "SYSTEM_BUSY", Cause: e}
	}
	return b, nil
}
func (s *Service) check(ctx context.Context, scene, account string, m api.Meta) (risk.Attempt, error) {
	d, e := s.risk.Check(ctx, risk.Input{Scene: scene, Realm: "USER", Account: account, IP: m.IP, RequestID: m.RequestID, TraceID: m.TraceID})
	return d.Attempt, riskError(d, e)
}
func riskError(d risk.Decision, e error) error {
	if e != nil {
		code := "SYSTEM_BUSY"
		if errors.Is(e, risk.InvalidInput) {
			code = "VALIDATION_ERROR"
		}
		return &api.Fault{Code: code, Cause: e}
	}
	if !d.Allowed() {
		return &api.Fault{Code: d.Code, RetryAfter: d.RetryAfter}
	}
	return nil
}
func credentials(c api.Credentials) (string, error) {
	name, ok := domain.Account(c.Account)
	if !ok || !domain.Password(c.Password) {
		return "", api.Fail("VALIDATION_ERROR")
	}
	return name, nil
}
func (s *Service) Register(ctx context.Context, c api.Credentials, m api.Meta) (api.User, error) {
	name, e := credentials(c)
	if e != nil {
		return api.User{}, e
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	if _, e = s.check(ctx, "REGISTER", "", m); e != nil {
		return api.User{}, e
	}
	hash, e := bcrypt.GenerateFromPassword([]byte(c.Password), 12)
	if e != nil {
		return api.User{}, &api.Fault{Code: "SYSTEM_BUSY", Cause: e}
	}
	no, e := random(16)
	if e != nil {
		return api.User{}, e
	}
	var u domain.User
	e = s.store.Within(ctx, func(tx Tx) error {
		var e error
		u, e = tx.Create("USR"+hex.EncodeToString(no), name, string(hash))
		return e
	})
	if e != nil {
		return api.User{}, e
	}
	return view(u), nil
}
func (s *Service) Login(ctx context.Context, c api.Credentials, m api.Meta) (api.Tokens, error) {
	name, e := credentials(c)
	if e != nil {
		return api.Tokens{}, e
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	attempt, e := s.check(ctx, "LOGIN", name, m)
	if e != nil {
		return api.Tokens{}, e
	}
	u, e := s.store.Find(ctx, name)
	missing := false
	if e != nil {
		var f *api.Fault
		if !errors.As(e, &f) || f.Code != "UNAUTHORIZED" {
			return api.Tokens{}, e
		}
		missing = true
	}
	hash := []byte(u.Hash)
	if missing {
		hash = s.dummy
	}
	passwordOK := bcrypt.CompareHashAndPassword(hash, []byte(c.Password)) == nil && !missing
	d, e := s.risk.RecordPasswordResult(ctx, attempt, passwordOK)
	if e = riskError(d, e); e != nil {
		return api.Tokens{}, e
	}
	if !passwordOK {
		return api.Tokens{}, api.Fail("UNAUTHORIZED")
	}
	raw, jti, e := materials()
	if e != nil {
		return api.Tokens{}, e
	}
	var out api.Tokens
	e = s.store.Within(ctx, func(tx Tx) error {
		locked, e := tx.User(u.ID)
		if e != nil {
			return e
		}
		if locked.Deleted || locked.Status != "NORMAL" || locked.Hash != u.Hash {
			return api.Fail("UNAUTHORIZED")
		}
		now, e := tx.Now()
		if e != nil {
			return e
		}
		sess, e := tx.NewSession(u.ID, now, now.Add(7*24*time.Hour))
		if e != nil {
			return e
		}
		if e = tx.InsertRefresh(sess.ID, digest(raw), now); e != nil {
			return e
		}
		if e = tx.LoginAt(u.ID, now); e != nil {
			return e
		}
		out, e = s.issue(locked, sess, now, raw, jti)
		return e
	})
	if e != nil {
		return api.Tokens{}, e
	}
	return out, nil
}
func materials() (string, string, error) {
	b, e := random(32)
	if e != nil {
		return "", "", e
	}
	j, e := random(16)
	return base64.RawURLEncoding.EncodeToString(b), hex.EncodeToString(j), e
}
func digest(raw string) []byte { h := sha256.Sum256([]byte(raw)); return h[:] }
func (s *Service) issue(u domain.User, session domain.Session, now time.Time, raw, jti string) (api.Tokens, error) {
	ttl := int64(session.Expires.Sub(now) / time.Second)
	if ttl > 900 {
		ttl = 900
	}
	if ttl < 1 {
		return api.Tokens{}, api.Fail("UNAUTHORIZED")
	}
	expires := now.Truncate(time.Second).Add(time.Duration(ttl) * time.Second)
	access, e := s.codec.Sign(u.ID, session.ID, now, expires, jti)
	if e != nil {
		return api.Tokens{}, &api.Fault{Code: "SYSTEM_BUSY", Cause: e}
	}
	return api.Tokens{AccessToken: access, RefreshToken: raw, TokenType: "Bearer", ExpiresIn: ttl, SessionExpiresAt: contract.Timestamp{Time: session.Expires}, User: view(u)}, nil
}
func (s *Service) Refresh(ctx context.Context, token string, m api.Meta) (api.Tokens, error) {
	if len(token) == 0 || len(token) > 512 {
		return api.Tokens{}, api.Fail("VALIDATION_ERROR")
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	if _, e := s.check(ctx, "REFRESH", "", m); e != nil {
		return api.Tokens{}, e
	}
	bytes, e := base64.RawURLEncoding.Strict().DecodeString(token)
	if e != nil || len(bytes) != 32 || base64.RawURLEncoding.EncodeToString(bytes) != token {
		return api.Tokens{}, api.Fail("UNAUTHORIZED")
	}
	hash := digest(token)
	located, e := s.store.Locate(ctx, hash)
	if e != nil {
		return api.Tokens{}, e
	}
	raw, jti, e := materials()
	if e != nil {
		return api.Tokens{}, e
	}
	var out api.Tokens
	replayed := false
	e = s.store.Within(ctx, func(tx Tx) error {
		u, e := tx.User(located.UserID)
		if e != nil {
			return e
		}
		sess, e := tx.Session(located.SessionID)
		if e != nil {
			return e
		}
		now, e := tx.Now()
		if e != nil {
			return e
		}
		if !domain.Active(u, sess, now) {
			return api.Fail("UNAUTHORIZED")
		}
		r, e := tx.Refresh(hash)
		if e != nil {
			return e
		}
		if r.SessionID != sess.ID {
			return api.Fail("UNAUTHORIZED")
		}
		if r.Used {
			if e = tx.Revoke(sess.ID, now, "REFRESH_REPLAY"); e != nil {
				return e
			}
			replayed = true
			return nil
		}
		if e = tx.UseRefresh(r.ID, now); e != nil {
			return e
		}
		if e = tx.InsertRefresh(sess.ID, digest(raw), now); e != nil {
			return e
		}
		out, e = s.issue(u, sess, now, raw, jti)
		return e
	})
	if e != nil {
		return api.Tokens{}, e
	}
	if replayed {
		return api.Tokens{}, api.Fail("UNAUTHORIZED")
	}
	return out, nil
}
func active(tx Tx, id api.Identity) (domain.User, domain.Session, time.Time, error) {
	u, e := tx.User(id.UserID)
	if e != nil {
		return u, domain.Session{}, time.Time{}, e
	}
	s, e := tx.Session(id.SessionID)
	if e != nil {
		return u, s, time.Time{}, e
	}
	now, e := tx.Now()
	if e != nil {
		return u, s, now, e
	}
	if !domain.Active(u, s, now) {
		return u, s, now, api.Fail("UNAUTHORIZED")
	}
	return u, s, now, nil
}
func (s *Service) ResolveSession(ctx context.Context, token string) (api.Identity, error) {
	u, sid, e := s.codec.Verify(token)
	if e != nil {
		return api.Identity{}, api.Fail("UNAUTHORIZED")
	}
	id := api.Identity{UserID: u, SessionID: sid}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	e = s.store.Within(ctx, func(tx Tx) error { _, _, _, e := active(tx, id); return e })
	if e != nil {
		return api.Identity{}, e
	}
	return id, nil
}
func (s *Service) Logout(ctx context.Context, id api.Identity) error {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	return s.store.Within(ctx, func(tx Tx) error {
		_, sess, now, e := active(tx, id)
		if e != nil {
			return e
		}
		return tx.Revoke(sess.ID, now, "LOGOUT")
	})
}
func (s *Service) Profile(ctx context.Context, id api.Identity) (api.User, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	var u domain.User
	e := s.store.Within(ctx, func(tx Tx) error { var e error; u, _, _, e = active(tx, id); return e })
	if e != nil {
		return api.User{}, e
	}
	return view(u), nil
}
func (s *Service) UpdateProfile(ctx context.Context, id api.Identity, p api.Patch) (api.User, error) {
	if (!p.NicknameSet && !p.AvatarSet) || !domain.Nickname(p.Nickname) || !domain.Avatar(p.AvatarURL) {
		return api.User{}, api.Fail("VALIDATION_ERROR")
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	var u domain.User
	e := s.store.Within(ctx, func(tx Tx) error {
		var e error
		u, _, _, e = active(tx, id)
		if e != nil {
			return e
		}
		if p.NicknameSet {
			u.Nickname = p.Nickname
		}
		if p.AvatarSet {
			u.AvatarURL = p.AvatarURL
		}
		return tx.Profile(u.ID, u.Nickname, u.AvatarURL)
	})
	if e != nil {
		return api.User{}, e
	}
	return view(u), nil
}
func (s *Service) SetStatus(ctx context.Context, id uint64, status string) error {
	if id == 0 || (status != "NORMAL" && status != "DISABLED" && status != "LOCKED") {
		return api.Fail("VALIDATION_ERROR")
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	return s.store.Within(ctx, func(tx Tx) error {
		if _, e := tx.User(id); e != nil {
			return e
		}
		now, e := tx.Now()
		if e != nil {
			return e
		}
		return tx.Status(id, status, now)
	})
}
