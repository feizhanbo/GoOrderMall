package application

import (
	"context"
	"encoding/hex"
	"errors"
	"golang.org/x/crypto/bcrypt"
	"ordersys/internal/modules/admin/api"
	"ordersys/internal/modules/admin/domain"
	"sort"
)

func (s *Service) Manage(ctx context.Context, token string, c api.Change) (api.Admin, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	if c.RequestID == "" {
		b, e := random(16)
		if e != nil {
			return api.Admin{}, e
		}
		c.RequestID = hex.EncodeToString(b)
	}
	if len(c.RequestID) > 64 {
		return api.Admin{}, api.Fail("VALIDATION_ERROR")
	}
	var identity api.Identity
	var err error
	if c.Operation != "bootstrap" {
		identity, err = s.ResolveSession(ctx, token)
		if err != nil {
			return api.Admin{}, err
		}
	}
	if c.Operation != "bootstrap" {
		if e := s.Authorize(ctx, identity, "admin.manage"); e != nil {
			return api.Admin{}, e
		}
	}
	var name, hash string
	switch c.Operation {
	case "bootstrap", "create":
		name, err = credentials(c.Credentials)
		if err != nil {
			return api.Admin{}, err
		}
		b, e := bcrypt.GenerateFromPassword([]byte(c.Credentials.Password), 12)
		if e != nil {
			return api.Admin{}, e
		}
		hash = string(b)
		if c.Operation == "bootstrap" {
			c.Roles = []string{"SUPER_ADMIN"}
		}
	case "roles-set", "status-set":
		if c.TargetID == 0 {
			return api.Admin{}, api.Fail("VALIDATION_ERROR")
		}
	default:
		return api.Admin{}, api.Fail("VALIDATION_ERROR")
	}
	c.Roles = append([]string(nil), c.Roles...)
	sort.Strings(c.Roles)
	if c.Operation != "status-set" {
		if len(c.Roles) < 1 || len(c.Roles) > 4 {
			return api.Admin{}, api.Fail("VALIDATION_ERROR")
		}
		for i, r := range c.Roles {
			if (r != "SUPER_ADMIN" && r != "INVENTORY_OPERATOR" && r != "PRODUCT_OPERATOR" && r != "AUDITOR") || (i > 0 && c.Roles[i-1] == r) {
				return api.Admin{}, api.Fail("VALIDATION_ERROR")
			}
		}
	} else if c.Status != "NORMAL" && c.Status != "DISABLED" && c.Status != "LOCKED" {
		return api.Admin{}, api.Fail("VALIDATION_ERROR")
	}
	var result domain.Admin
	err = s.store.Within(ctx, func(tx Tx) error {
		if e := tx.Guard(); e != nil {
			return e
		}
		var actor *uint64
		if c.Operation == "bootstrap" {
			n, e := tx.Count()
			if e != nil {
				return e
			}
			if n != 0 {
				return api.Fail("CONFLICT")
			}
		} else {
			allowed, e := tx.Permission(identity.AdminID, "admin.manage")
			if e != nil {
				return e
			}
			if !allowed {
				return api.Fail("FORBIDDEN")
			}
			// All identity changes hold Guard; lock both accounts in ID order before session.
			if c.TargetID != 0 && c.TargetID < identity.AdminID {
				if _, e := tx.User(c.TargetID); e != nil {
					return targetError(e)
				}
			}
			if _, e := tx.User(identity.AdminID); e != nil {
				return e
			}
			if c.TargetID > identity.AdminID {
				if _, e := tx.User(c.TargetID); e != nil {
					return targetError(e)
				}
			}
			if _, _, _, e := active(tx, identity); e != nil {
				return e
			}
			allowed, e = tx.Permission(identity.AdminID, "admin.manage")
			if e != nil {
				return e
			}
			if !allowed {
				return api.Fail("FORBIDDEN")
			}
			actor = &identity.AdminID
		}
		now, e := tx.Now()
		if e != nil {
			return e
		}
		var before *domain.Admin
		action := "admin.create"
		reason := "创建管理员"
		if c.Operation == "bootstrap" {
			reason = "初始化管理员"
		}
		if c.Operation == "bootstrap" || c.Operation == "create" {
			result, e = tx.Create(name, hash)
			if e != nil {
				return e
			}
			if e = tx.Roles(result.ID, c.Roles); e != nil {
				return e
			}
		} else {
			u, e := tx.User(c.TargetID)
			if e != nil {
				return e
			}
			if u.Deleted {
				return api.Fail("RESOURCE_NOT_FOUND")
			}
			before = &u
			result = u
			if c.Operation == "roles-set" {
				action = "admin.roles.set"
				reason = "调整管理员角色"
				e = tx.Roles(u.ID, c.Roles)
			} else {
				action = "admin.status.set"
				switch c.Status {
				case "NORMAL":
					reason = "启用管理员"
				case "DISABLED":
					reason = "停用管理员"
				case "LOCKED":
					reason = "锁定管理员"
				}
				e = tx.Status(u.ID, c.Status, now)
			}
			if e != nil {
				return e
			}
		}
		result, e = tx.User(result.ID)
		if e != nil {
			return e
		}
		n, e := tx.SuperCount()
		if e != nil {
			return e
		}
		if n < 1 {
			return api.Fail("INVALID_STATE")
		}
		return tx.Audit(action, actor, result, before, reason, c.RequestID, now)
	})
	if err != nil {
		return api.Admin{}, err
	}
	return view(result), nil
}

func targetError(e error) error {
	var f *api.Fault
	if errors.As(e, &f) && f.Code == "UNAUTHORIZED" {
		return api.Fail("RESOURCE_NOT_FOUND")
	}
	return e
}
