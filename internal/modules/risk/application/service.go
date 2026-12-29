package application

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"ordersys/internal/modules/risk/api"
	"ordersys/internal/modules/risk/domain"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Subjects struct {
	IP, Account, Device string
	UserID              uint64
}
type Rejection struct {
	Input      api.Input
	Hashes     Subjects
	Rule, Code string
}
type Store interface {
	Rules(context.Context) ([]domain.Rule, error)
	Blocked(context.Context, api.Input) (bool, error)
	Log(context.Context, Rejection) error
}
type Counter interface {
	Check(context.Context, api.Input, Subjects, string) (string, time.Duration, error)
	Record(context.Context, api.Input, Subjects, string, bool) (string, time.Duration, error)
}
type Logger interface {
	Log(string, string, map[string]interface{})
}
type Service struct {
	store   Store
	counter Counter
	secret  []byte
	timeout time.Duration
	logger  Logger
}

func New(ctx context.Context, store Store, counter Counter, secret []byte, timeout time.Duration, logger Logger) (*Service, error) {
	if store == nil || counter == nil || logger == nil || len(secret) < 32 || timeout <= 0 {
		return nil, errors.New("invalid risk dependencies or configuration")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	rules, e := store.Rules(ctx)
	if e != nil {
		return nil, errors.New("risk: load rules failed")
	}
	if e = domain.Validate(rules); e != nil {
		return nil, e
	}
	return &Service{store, counter, append([]byte(nil), secret...), timeout, logger}, nil
}

var accountPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{3,31}$`)
var identifierPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)

func normalize(in api.Input) (api.Input, error) {
	if (in.Realm != "USER" && in.Realm != "ADMIN") || (in.Scene != "REGISTER" && in.Scene != "LOGIN" && in.Scene != "REFRESH" && !(in.Scene == "SECKILL" && in.Realm == "USER" && in.UserID > 0 && in.SessionID > 0 && len(in.RequestKey) == 36) && !(in.Scene == "ORDER_CREATE" && in.Realm == "USER" && in.UserID > 0)) || (in.Scene == "REGISTER" && in.Realm == "ADMIN") {
		return in, api.InvalidInput
	}
	ip, e := netip.ParseAddr(in.IP)
	if e != nil || ip.Zone() != "" {
		return in, api.InvalidInput
	}
	in.IP = ip.Unmap().String()
	if !identifierPattern.MatchString(in.RequestID) || (in.TraceID != "" && !identifierPattern.MatchString(in.TraceID)) || len(in.DeviceID) > 128 {
		return in, api.InvalidInput
	}
	in.Account = strings.ToLower(in.Account)
	if in.Scene == "LOGIN" {
		if !accountPattern.MatchString(in.Account) {
			return in, api.InvalidInput
		}
	} else if in.Account != "" {
		return in, api.InvalidInput
	}
	return in, nil
}
func (s *Service) hash(kind, value string) string {
	if value == "" {
		return ""
	}
	h := hmac.New(sha256.New, s.secret)
	h.Write([]byte(kind + "\x00" + value))
	return hex.EncodeToString(h.Sum(nil))
}
func (s *Service) subjects(in api.Input) Subjects {
	return Subjects{s.hash("ip", in.IP), s.hash("account:"+in.Realm, in.Account), s.hash("device", in.DeviceID), in.UserID}
}
func (s *Service) failure(in api.Input, stage string) (api.Decision, error) {
	s.logger.Log("error", "risk dependency failed", map[string]interface{}{"stage": stage, "request_id": in.RequestID, "trace_id": in.TraceID})
	return api.Decision{}, api.Unavailable
}
func (s *Service) decision(ctx context.Context, in api.Input, h Subjects, rule string, wait time.Duration) (api.Decision, error) {
	code := "RATE_LIMITED"
	if rule == "BLACKLIST" {
		code = "RISK_REJECTED"
	}
	if e := s.store.Log(ctx, Rejection{in, h, rule, code}); e != nil {
		return s.failure(in, "rejection_log")
	}
	return api.Decision{Code: code, RetryAfter: wait}, nil
}
func (s *Service) Check(ctx context.Context, in api.Input) (api.Decision, error) {
	in, e := normalize(in)
	if e != nil {
		return api.Decision{}, e
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	blocked, e := s.store.Blocked(ctx, in)
	if e != nil {
		return s.failure(in, "blacklist")
	}
	h := s.subjects(in)
	if blocked {
		return s.decision(ctx, in, h, "BLACKLIST", 0)
	}
	var b [24]byte
	if _, e = rand.Read(b[:]); e != nil {
		return s.failure(in, "random")
	}
	id := hex.EncodeToString(b[:])
	rule, wait, e := s.counter.Check(ctx, in, h, id)
	if e != nil {
		return s.failure(in, "admission")
	}
	if rule != "" {
		return s.decision(ctx, in, h, rule, wait)
	}
	d := api.Decision{}
	if in.Scene == "LOGIN" {
		d.Attempt = api.Attempt{ID: id, Input: in}
	}
	return d, nil
}
func (s *Service) RecordPasswordResult(ctx context.Context, a api.Attempt, success bool) (api.Decision, error) {
	in, e := normalize(a.Input)
	if e != nil || in.Scene != "LOGIN" || len(a.ID) != 48 {
		return api.Decision{}, api.InvalidInput
	}
	if _, e = hex.DecodeString(a.ID); e != nil {
		return api.Decision{}, api.InvalidInput
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	h := s.subjects(in)
	rule, wait, e := s.counter.Record(ctx, in, h, a.ID, success)
	if e != nil {
		return s.failure(in, "password_result")
	}
	if rule == "INVALID_ATTEMPT" {
		return api.Decision{}, api.InvalidInput
	}
	if rule != "" {
		return s.decision(ctx, in, h, rule, wait)
	}
	return api.Decision{}, nil
}

// Binding prevents a caller from changing identity or attribution on an issued attempt.
func Binding(in api.Input, h Subjects) string {
	b, _ := json.Marshal([]string{in.Realm, h.Account, h.IP, strconv.FormatUint(in.UserID, 10), h.Device, in.RequestID, in.TraceID})
	return string(b)
}
