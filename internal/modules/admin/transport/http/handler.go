package adminhttp

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"ordersys/internal/modules/admin/api"
	audit "ordersys/internal/modules/audit/api"
	"ordersys/internal/platform/clientip"
	"ordersys/internal/shared/contract"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type Handler struct {
	service api.Service
	ip      *clientip.Resolver
}

func Register(r *gin.Engine, s api.Service, resolver *clientip.Resolver, audits audit.Service) {
	h := &Handler{s, resolver}
	g := r.Group("/admin/api/v1")
	g.Use(h.metadata)
	g.POST("/auth/login", h.login)
	g.POST("/auth/refresh", h.refresh)
	g.POST("/auth/logout", h.auth, h.logout)
	g.GET("/audit-logs", h.auth, func(c *gin.Context) {
		if e := s.Authorize(c.Request.Context(), identity(c), "audit.read"); e != nil {
			writeError(c, e)
			return
		}
		q := audit.Query{Page: 1, PageSize: 20}
		values := c.Request.URL.Query()
		for k, v := range values {
			if len(v) != 1 {
				writeError(c, api.Fail("VALIDATION_ERROR"))
				return
			}
			switch k {
			case "operator_id":
				q.OperatorID = v[0]
			case "target_id":
				q.TargetID = v[0]
			case "module":
				q.Module = v[0]
			case "page", "page_size":
				n, e := strconv.ParseUint(v[0], 10, 64)
				if e != nil {
					writeError(c, api.Fail("VALIDATION_ERROR"))
					return
				}
				if k == "page" {
					q.Page = n
				} else {
					q.PageSize = n
				}
			case "created_from", "created_to":
				var at contract.Timestamp
				raw, _ := json.Marshal(v[0])
				if json.Unmarshal(raw, &at) != nil {
					writeError(c, api.Fail("VALIDATION_ERROR"))
					return
				}
				if k == "created_from" {
					q.From = &at.Time
				} else {
					q.To = &at.Time
				}
			default:
				writeError(c, api.Fail("VALIDATION_ERROR"))
				return
			}
		}
		page, e := audits.List(c.Request.Context(), q)
		if e != nil {
			if errors.Is(e, audit.ErrInvalid) {
				e = api.Fail("VALIDATION_ERROR")
			}
			writeError(c, e)
			return
		}
		ok(c, 200, page)
	})
}

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)

func identifier(v string) (string, error) {
	if v != "" {
		if !idPattern.MatchString(v) {
			return "", api.Fail("VALIDATION_ERROR")
		}
		return v, nil
	}
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		return "", api.Fail("SYSTEM_BUSY")
	}
	return hex.EncodeToString(b[:]), nil
}
func (h *Handler) metadata(c *gin.Context) {
	req, e := identifier(c.GetHeader("X-Request-ID"))
	if e != nil {
		writeError(c, e)
		return
	}
	c.Set("request_id", req)
	trace, e := identifier(c.GetHeader("X-Trace-ID"))
	if e != nil {
		writeError(c, e)
		return
	}
	c.Set("trace_id", trace)
	c.Header("X-Request-ID", req)
	c.Header("Cache-Control", "no-store")
	c.Next()
}
func requestID(c *gin.Context) string { return c.GetString("request_id") }
func writeError(c *gin.Context, e error) {
	code := "SYSTEM_BUSY"
	var f *api.Fault
	if errors.As(e, &f) {
		code = f.Code
	}
	status := 503
	message := "系统繁忙"
	switch code {
	case "VALIDATION_ERROR":
		status = 400
		message = "请求参数错误"
	case "UNAUTHORIZED":
		status = 401
		message = "未认证"
	case "CONFLICT":
		status = 409
		message = "用户名已被占用"
	case "FORBIDDEN", "RISK_REJECTED":
		status = 403
		message = "请求被拒绝"
	case "RATE_LIMITED":
		status = 429
		message = "请求过于频繁"
		if f != nil {
			seconds := (f.RetryAfter + time.Second - 1) / time.Second
			if seconds < 1 {
				seconds = 1
			}
			c.Header("Retry-After", strconv.FormatInt(int64(seconds), 10))
		}
	case "SYSTEM_BUSY":
	default:
		code = "INTERNAL_ERROR"
		status = 500
		message = "内部错误"
	}
	c.AbortWithStatusJSON(status, contract.Failure{Code: code, Message: message, Details: map[string]interface{}{}, RequestID: requestID(c), Timestamp: contract.Timestamp{Time: time.Now().UTC()}})
}
func ok(c *gin.Context, status int, data interface{}) {
	c.JSON(status, contract.OK(data, requestID(c), time.Now().UTC()))
}

// Object decoding rejects duplicate/unknown fields, trailing JSON and non-object bodies.
func object(c *gin.Context, allowed ...string) (map[string]json.RawMessage, error) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16*1024)
	raw, readErr := io.ReadAll(c.Request.Body)
	if readErr != nil || !utf8.Valid(raw) {
		return nil, api.Fail("VALIDATION_ERROR")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	first, e := d.Token()
	if e != nil || first != json.Delim('{') {
		return nil, api.Fail("VALIDATION_ERROR")
	}
	out := map[string]json.RawMessage{}
	for d.More() {
		key, e := d.Token()
		if e != nil {
			return nil, api.Fail("VALIDATION_ERROR")
		}
		name, yes := key.(string)
		valid := false
		for _, a := range allowed {
			if name == a {
				valid = true
			}
		}
		if !yes || !valid {
			return nil, api.Fail("VALIDATION_ERROR")
		}
		if _, exists := out[name]; exists {
			return nil, api.Fail("VALIDATION_ERROR")
		}
		var raw json.RawMessage
		if d.Decode(&raw) != nil {
			return nil, api.Fail("VALIDATION_ERROR")
		}
		out[name] = raw
	}
	if _, e = d.Token(); e != nil {
		return nil, api.Fail("VALIDATION_ERROR")
	}
	if d.Decode(new(interface{})) != io.EOF {
		return nil, api.Fail("VALIDATION_ERROR")
	}
	return out, nil
}
func str(obj map[string]json.RawMessage, key string) (string, error) {
	raw, ok := obj[key]
	if !ok || len(raw) == 0 || raw[0] != '"' {
		return "", api.Fail("VALIDATION_ERROR")
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", api.Fail("VALIDATION_ERROR")
	}
	return s, nil
}
func (h *Handler) meta(c *gin.Context) (api.Meta, error) {
	ip, e := h.ip.Resolve(c.Request)
	if e != nil {
		return api.Meta{}, api.Fail("VALIDATION_ERROR")
	}
	return api.Meta{IP: ip, RequestID: requestID(c), TraceID: c.GetString("trace_id")}, nil
}
func parseCredentials(c *gin.Context) (api.Credentials, error) {
	o, e := object(c, "account", "password")
	if e != nil {
		return api.Credentials{}, e
	}
	a, e := str(o, "account")
	if e != nil {
		return api.Credentials{}, e
	}
	p, e := str(o, "password")
	return api.Credentials{Account: a, Password: p}, e
}
func (h *Handler) login(c *gin.Context) {
	v, e := parseCredentials(c)
	if e != nil {
		writeError(c, e)
		return
	}
	m, e := h.meta(c)
	if e != nil {
		writeError(c, e)
		return
	}
	tokens, e := h.service.Login(c.Request.Context(), v, m)
	if e != nil {
		writeError(c, e)
		return
	}
	ok(c, 200, tokens)
}
func (h *Handler) refresh(c *gin.Context) {
	o, e := object(c, "refresh_token")
	if e != nil {
		writeError(c, e)
		return
	}
	v, e := str(o, "refresh_token")
	if e != nil {
		writeError(c, e)
		return
	}
	m, e := h.meta(c)
	if e != nil {
		writeError(c, e)
		return
	}
	tokens, e := h.service.Refresh(c.Request.Context(), v, m)
	if e != nil {
		writeError(c, e)
		return
	}
	ok(c, 200, tokens)
}
func (h *Handler) auth(c *gin.Context) {
	values := c.Request.Header.Values("Authorization")
	if len(values) != 1 || !strings.HasPrefix(values[0], "Bearer ") {
		writeError(c, api.Fail("UNAUTHORIZED"))
		return
	}
	raw := strings.TrimPrefix(values[0], "Bearer ")
	id, e := h.service.ResolveSession(c.Request.Context(), raw)
	if e != nil {
		writeError(c, e)
		return
	}
	c.Set("admin_identity", id)
	c.Set("admin_id", strconv.FormatUint(id.AdminID, 10))
	c.Next()
}
func identity(c *gin.Context) api.Identity { return c.MustGet("admin_identity").(api.Identity) }
func (h *Handler) logout(c *gin.Context) {
	if e := h.service.Logout(c.Request.Context(), identity(c)); e != nil {
		writeError(c, e)
		return
	}
	ok(c, 200, struct{}{})
}

// Authenticated applies the same identity and request metadata checks as admin routes.
func Authenticated(r *gin.Engine, s api.Service) *gin.RouterGroup {
	h := &Handler{service: s}
	return r.Group("/admin/api/v1", h.metadata, h.auth)
}
