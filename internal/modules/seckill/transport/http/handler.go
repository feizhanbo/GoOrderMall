package seckillhttp

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"net/url"
	admin "ordersys/internal/modules/admin/api"
	"ordersys/internal/modules/seckill/api"
	app "ordersys/internal/modules/seckill/application"
	user "ordersys/internal/modules/user/api"
	"ordersys/internal/shared/contract"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var uuid = regexp.MustCompile("^[a-fA-F0-9]{8}(-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12}$")
var stamp = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}\.[0-9]{3}Z$`)

func positive(v string) (uint64, error) {
	n, e := strconv.ParseUint(v, 10, 64)
	if e != nil || n == 0 || strconv.FormatUint(n, 10) != v {
		return 0, api.ErrInvalid
	}
	return n, nil
}
func object(raw []byte, fields string) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	tok, e := d.Token()
	if e != nil || tok != json.Delim('{') {
		return nil, api.ErrInvalid
	}
	m := map[string]json.RawMessage{}
	for d.More() {
		k, e := d.Token()
		name, ok := k.(string)
		if e != nil || !ok || m[name] != nil {
			return nil, api.ErrInvalid
		}
		var value json.RawMessage
		if e = d.Decode(&value); e != nil || string(value) == "null" {
			return nil, api.ErrInvalid
		}
		m[name] = value
	}
	tok, e = d.Token()
	if e != nil || tok != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return nil, api.ErrInvalid
	}
	names := strings.Fields(fields)
	if len(m) != len(names) {
		return nil, api.ErrInvalid
	}
	for _, name := range names {
		data, ok := m[name]
		if !ok {
			return nil, api.ErrInvalid
		}
		switch name {
		case "start_at", "end_at", "version", "session_version", "address_id", "sku_id", "activity_id":
			var s string
			if json.Unmarshal(data, &s) != nil {
				return nil, api.ErrInvalid
			}
			if strings.HasSuffix(name, "_at") {
				if !stamp.MatchString(s) {
					return nil, api.ErrInvalid
				}
			} else if _, e := positive(s); e != nil {
				return nil, e
			}
		}
	}
	return m, nil
}
func decode(raw []byte, op string) (v api.Command, e error) {
	fields := map[string]string{api.Create: "activity_no name start_at end_at reason", api.Edit: "name start_at end_at version reason", api.AddSession: "activity_id session_no start_at end_at items version reason", api.Publish: "version reason", api.Disable: "version reason"}
	m, e := object(raw, fields[op])
	if e != nil || !utf8.Valid(raw) {
		return v, api.ErrInvalid
	}
	if op == api.AddSession {
		var items []json.RawMessage
		if json.Unmarshal(m["items"], &items) != nil {
			return v, api.ErrInvalid
		}
		for _, item := range items {
			if _, e = object(item, "sku_id seckill_price planned_quota per_user_limit"); e != nil {
				return v, e
			}
		}
	}
	if json.Unmarshal(raw, &v) != nil {
		return v, api.ErrInvalid
	}
	return v, nil
}
func fail(c *gin.Context, e error) {
	code := "SYSTEM_BUSY"
	var f *admin.Fault
	var u *user.Fault
	var d api.Denial
	switch {
	case errors.As(e, &u):
		code = u.Code
	case errors.As(e, &d):
		code = string(d)
	case errors.As(e, &f):
		code = f.Code
	case errors.Is(e, api.ErrInvalid):
		code = "VALIDATION_ERROR"
	case errors.Is(e, api.ErrMissing):
		code = "RESOURCE_NOT_FOUND"
	case errors.Is(e, api.ErrIdempotency):
		code = "IDEMPOTENCY_CONFLICT"
	case errors.Is(e, api.ErrConflict), errors.Is(e, api.ErrState):
		code = "SECKILL_STATE_CONFLICT"
	case errors.Is(e, api.ErrVersion):
		code = "SECKILL_VERSION_CONFLICT"
	case errors.Is(e, api.ErrSKU):
		code = "SKU_NOT_AVAILABLE"
	case errors.Is(e, api.ErrAmount):
		code = "AMOUNT_OVERFLOW"
	}
	status, body := contract.ErrorResponse(contract.CommonError(code), c.GetString("request_id"), time.Now().UTC())
	switch code {
	case "SECKILL_LIMIT_EXCEEDED", "SECKILL_SOLD_OUT", "SECKILL_VERSION_CONFLICT", "SECKILL_STATE_CONFLICT", "IDEMPOTENCY_CONFLICT":
		status = 409
	case "RISK_REJECTED":
		status = 403
	case "RATE_LIMITED":
		status = 429
	case "SECKILL_NOT_STARTED", "SECKILL_ENDED", "PRODUCT_OFF_SHELF", "SKU_NOT_AVAILABLE", "AMOUNT_OVERFLOW":
		status = 422
	case "RESOURCE_NOT_FOUND":
		status = 404
	}
	if body.Code != code {
		body.Code = code
		body.Message = code
	}
	c.AbortWithStatusJSON(status, body)
}
func paging(raw string) (uint64, uint64, uint64, error) {
	vals, e := url.ParseQuery(raw)
	if e != nil {
		return 0, 0, 0, api.ErrInvalid
	}
	var page, size *uint64
	for k, v := range vals {
		if len(v) != 1 {
			return 0, 0, 0, api.ErrInvalid
		}
		n, e := positive(v[0])
		if e != nil {
			return 0, 0, 0, e
		}
		switch k {
		case "page":
			page = &n
		case "page_size":
			size = &n
		default:
			return 0, 0, 0, api.ErrInvalid
		}
	}
	p, s, o, e := contract.Pagination(page, size, 100)
	if e != nil {
		return 0, 0, 0, api.ErrInvalid
	}
	return p, s, o, nil
}

// Register requires authenticated USER and ADMIN groups.
func Register(user, management *gin.RouterGroup, s app.Campaigns, auth admin.Service) {
	reports(management, s, auth)
	write := func(op string, status int) gin.HandlerFunc {
		return func(c *gin.Context) {
			ctx := c.Request.Context()
			id, ok := c.Get("admin_identity")
			actor, valid := id.(admin.Identity)
			if !ok || !valid || actor.AdminID == 0 {
				fail(c, admin.Fail("UNAUTHORIZED"))
				return
			}
			if e := auth.Authorize(ctx, actor, "seckill.manage"); e != nil {
				fail(c, e)
				return
			}
			keys := c.Request.Header.Values("Idempotency-Key")
			if len(keys) != 1 || !uuid.MatchString(keys[0]) || c.Request.URL.RawQuery != "" || c.ContentType() != "application/json" {
				fail(c, api.ErrInvalid)
				return
			}
			b, e := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
			if e != nil {
				fail(c, api.ErrInvalid)
				return
			}
			cmd, e := decode(b, op)
			if e != nil {
				fail(c, e)
				return
			}
			if v := c.Param("activity_id"); v != "" {
				cmd.ActivityID, e = positive(v)
				if e != nil {
					fail(c, e)
					return
				}
			}
			a := api.Actor{ID: actor.AdminID, Key: keys[0], Request: c.GetString("request_id"), Trace: c.GetString("trace_id")}
			data, fresh, e := s.Manage(ctx, a, op, cmd)
			if e != nil {
				fail(c, e)
				return
			}
			result := status
			if !fresh {
				result = 200
			}
			c.JSON(result, contract.OK(data, a.Request, time.Now().UTC()))
		}
	}
	management.POST("/seckill/activities", write(api.Create, 201))
	management.PATCH("/seckill/activities/:activity_id", write(api.Edit, 200))
	management.POST("/seckill/activities/:activity_id/publish", write(api.Publish, 202))
	management.POST("/seckill/activities/:activity_id/disable", write(api.Disable, 200))
	management.POST("/seckill/sessions", write(api.AddSession, 201))
	user.GET("/seckill/activities", func(c *gin.Context) {
		p, size, off, e := paging(c.Request.URL.RawQuery)
		if e != nil {
			fail(c, e)
			return
		}
		v, e := s.List(c.Request.Context(), p, size, off)
		if e != nil {
			fail(c, e)
			return
		}
		c.JSON(200, contract.OK(v, c.GetString("request_id"), time.Now().UTC()))
	})
	detail := func(c *gin.Context) {
		id, e := positive(c.Param("id"))
		if e != nil || c.Request.URL.RawQuery != "" {
			fail(c, api.ErrInvalid)
			return
		}
		v, e := s.Detail(c.Request.Context(), id, strings.Contains(c.FullPath(), "/sessions/"))
		if e != nil {
			fail(c, e)
			return
		}
		c.JSON(200, contract.OK(v, c.GetString("request_id"), time.Now().UTC()))
	}
	user.GET("/seckill/activities/:id", detail)
	user.GET("/seckill/sessions/:id", detail)
}
