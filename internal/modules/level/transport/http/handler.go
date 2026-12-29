package levelhttp

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	admin "ordersys/internal/modules/admin/api"
	"ordersys/internal/modules/level"
	"ordersys/internal/modules/level/api"
	user "ordersys/internal/modules/user/api"
	"ordersys/internal/shared/contract"
	"strings"
	"time"
	"unicode/utf8"
)

func reply(c *gin.Context, v any, e error) {
	now := time.Now().UTC()
	req := c.GetString("request_id")
	if e == nil {
		c.JSON(200, contract.OK(v, req, now))
		return
	}
	code := "SYSTEM_BUSY"
	var f *admin.Fault
	switch {
	case errors.As(e, &f):
		code = f.Code
	case errors.Is(e, api.Invalid):
		code = "VALIDATION_ERROR"
	case errors.Is(e, api.Conflict):
		code = "IDEMPOTENCY_CONFLICT"
	}
	status, body := contract.ErrorResponse(contract.CommonError(code), req, now)
	if e == api.Conflict {
		status = 409
		body.Code = "LEVEL_VERSION_CONFLICT"
		body.Message = "规则版本或幂等键冲突"
	}
	c.AbortWithStatusJSON(status, body)
}
func Register(g *gin.RouterGroup, s api.Reader) {
	get := func(c *gin.Context) {
		x, _ := c.Get("user_identity")
		u, ok := x.(user.Identity)
		if !ok || u.UserID == 0 {
			reply(c, nil, admin.Fail("UNAUTHORIZED"))
			return
		}
		if c.Request.URL.RawQuery != "" {
			reply(c, nil, api.Invalid)
			return
		}
		if c.FullPath() == g.BasePath()+"/levels/me" {
			v, e := s.Current(c.Request.Context(), u.UserID)
			reply(c, v, e)
			return
		}
		v, e := s.Rules(c.Request.Context())
		reply(c, v, e)
	}
	g.GET("/levels/me", get)
	g.GET("/levels/rules", get)
}
func RegisterAdmin(g *gin.RouterGroup, s level.Service, auth level.Permission) {
	g.POST("/levels/rules/publish", func(c *gin.Context) {
		x, _ := c.Get("admin_identity")
		u, ok := x.(admin.Identity)
		if !ok {
			reply(c, nil, admin.Fail("UNAUTHORIZED"))
			return
		}
		keys := c.Request.Header.Values("Idempotency-Key")
		if len(keys) != 1 || c.ContentType() != "application/json" || c.Request.URL.RawQuery != "" {
			reply(c, nil, api.Invalid)
			return
		}
		raw, e := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 16384))
		var p api.Publish
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if e != nil || !utf8.Valid(raw) || !uniqueFields(raw) || dec.Decode(&p) != nil || dec.Decode(new(any)) != io.EOF {
			reply(c, nil, api.Invalid)
			return
		}
		v, e := s.Publish(c.Request.Context(), auth, u, api.Actor{ID: u.AdminID, Key: keys[0], Request: c.GetString("request_id"), Trace: c.GetString("trace_id")}, p)
		reply(c, v, e)
	})
}

// Reject ambiguous duplicate keys before interpreting a privileged write.
func uniqueFields(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value func(int) bool
	value = func(depth int) bool {
		if depth > 4 {
			return false
		}
		t, e := d.Token()
		if e != nil {
			return false
		}
		if t != json.Delim('{') && t != json.Delim('[') {
			return t != nil
		}
		keys := map[string]bool{}
		for d.More() {
			if t == json.Delim('{') {
				k, e := d.Token()
				s, ok := k.(string)
				if e != nil || !ok || keys[s] || s != strings.ToLower(s) {
					return false
				}
				keys[s] = true
			}
			if !value(depth + 1) {
				return false
			}
		}
		_, e = d.Token()
		return e == nil
	}
	return value(0)
}
