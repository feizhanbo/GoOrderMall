package level

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	admin "ordersys/internal/modules/admin/api"
	audit "ordersys/internal/modules/audit/api"
	"ordersys/internal/modules/level/api"
	"ordersys/internal/modules/level/domain"
	"ordersys/internal/shared/contract"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

var keyPattern = regexp.MustCompile("^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$")

type Permission interface {
	Authorize(context.Context, admin.Identity, string) error
}

func (s Service) Publish(ctx context.Context, auth Permission, identity admin.Identity, a api.Actor, p api.Publish) (api.Rules, error) {
	var result api.Rules
	if identity.AdminID == 0 || identity.AdminID != a.ID {
		return result, admin.Fail("UNAUTHORIZED")
	}
	if e := auth.Authorize(ctx, identity, "level.publish"); e != nil {
		return result, e
	}
	if !domain.Valid(p.Rules) || !keyPattern.MatchString(a.Key) || len(a.Request) == 0 || len(a.Request) > 64 || strings.TrimSpace(p.Reason) == "" || utf8.RuneCountInString(p.Reason) > 500 || !audit.ID(p.Expected) {
		return result, api.Invalid
	}
	raw, e := json.Marshal(p)
	if e != nil {
		return result, e
	}
	digest := sha256.Sum256(raw)
	e = s.within(ctx, func(ctx context.Context, t *sql.Tx) error {
		var lock uint64
		if e := t.QueryRowContext(ctx, "SELECT id FROM level_rule_version WHERE id=1 FOR UPDATE").Scan(&lock); e != nil {
			return e
		}
		var hash []byte
		var versionNo string
		e := t.QueryRowContext(ctx, "SELECT version_code,digest FROM level_rule_version WHERE publisher=? AND publish_key=?", a.ID, a.Key).Scan(&versionNo, &hash)
		if e == nil {
			if !bytes.Equal(hash, digest[:]) {
				return api.Conflict
			}
			result = api.Rules{Version: versionNo, Rules: p.Rules}
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		var prev uint64
		var code string
		var start, at time.Time
		if e = t.QueryRowContext(ctx, "SELECT id,version_code,effective_from FROM level_rule_version WHERE active_key=1 FOR UPDATE").Scan(&prev, &code, &start); e != nil {
			return e
		}
		if code != p.Expected {
			return api.Conflict
		}
		if e = t.QueryRowContext(ctx, "SELECT UTC_TIMESTAMP(3)").Scan(&at); e != nil {
			return e
		}
		if !at.After(start) {
			return api.Conflict
		}
		if e = one(t.ExecContext(ctx, "UPDATE level_rule_version SET status='RETIRED',effective_to=? WHERE id=? AND active_key=1", at, prev)); e != nil {
			return e
		}
		v := version{ID: prev + 1, Rules: api.Rules{Version: id(prev + 1), Rules: p.Rules}}
		if e = one(t.ExecContext(ctx, "INSERT INTO level_rule_version(id,version_code,status,effective_from,publisher,publish_key,digest,reason) VALUES(?,?,'ACTIVE',?,?,?,?,?)", v.ID, v.Version, at, a.ID, a.Key, digest[:], p.Reason)); e != nil {
			return e
		}
		for i, r := range p.Rules {
			if e = one(t.ExecContext(ctx, "INSERT INTO level_rule(rule_version_id,level_code,level_name,min_contribution_amount,weight,sort_order) VALUES(?,?,?,?,?,?)", v.ID, r.Code, r.Name, r.Minimum*100, r.Weight, i+1)); e != nil {
				return e
			}
		}
		// The exclusive version lock blocks contribution writers during the atomic switch.
		var after uint64
		for {
			var u, n uint64
			var old string
			e = t.QueryRowContext(ctx, "SELECT user_id,contribution_amount,level_code FROM level_user WHERE user_id>? ORDER BY user_id LIMIT 1 FOR UPDATE", after).Scan(&u, &n, &old)
			if e == sql.ErrNoRows {
				break
			}
			if e != nil {
				return e
			}
			if e = s.save(ctx, t, v, u, n, old); e != nil {
				return e
			}
			after = u
		}
		actor := contract.ID(id(a.ID))
		snap, e := json.Marshal(map[string]string{"version": v.Version})
		if e != nil {
			return e
		}
		payload := audit.Payload{OperatorType: "ADMIN", OperatorID: &actor, Module: "level", Action: "level.publish", TargetType: "LevelRuleVersion", TargetID: contract.ID(v.Version), RequestID: a.Request, Reason: p.Reason, After: snap}
		result = v.Rules
		return s.event(ctx, t, "AdminOperationRecorded", "LevelRuleVersion", v.Version, "audit.operation.recorded.v1", a.Trace, payload)
	})
	if e != nil {
		return api.Rules{}, e
	}
	return result, nil
}
