package paymenthttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"net/url"
	admin "ordersys/internal/modules/admin/api"
	audit "ordersys/internal/modules/audit/api"
	"ordersys/internal/modules/payment/application"
	"ordersys/internal/modules/payment/domain"
	"ordersys/internal/modules/payment/mock"
	user "ordersys/internal/modules/user/api"
	"ordersys/internal/shared/contract"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var uuid = regexp.MustCompile("^[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}$")

func body(c *gin.Context, control bool) (string, mock.Scenario, error) {
	var x mock.Scenario
	keys := c.Request.Header.Values("Idempotency-Key")
	if len(keys) != 1 || !uuid.MatchString(keys[0]) || c.ContentType() != "application/json" {
		return "", x, domain.Invalid
	}
	b, e := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	if e != nil || !utf8.Valid(b) {
		return "", x, domain.Invalid
	}
	d := json.NewDecoder(bytes.NewReader(b))
	if t, e := d.Token(); e != nil || t != json.Delim('{') {
		return "", x, domain.Invalid
	}
	seen := map[string]bool{}
	for d.More() {
		t, e := d.Token()
		k, ok := t.(string)
		if !ok || e != nil || seen[k] {
			return "", x, domain.Invalid
		}
		seen[k] = true
		var raw json.RawMessage
		if d.Decode(&raw) != nil || string(raw) == "null" {
			return "", x, domain.Invalid
		}
		if control {
			switch k {
			case "scenario":
				e = json.Unmarshal(raw, &x.Kind)
			case "reason":
				e = json.Unmarshal(raw, &x.Reason)
			case "delay_ms":
				e = json.Unmarshal(raw, &x.Delay)
				if x.Delay == 0 {
					return "", x, domain.Invalid
				}
			default:
				return "", x, domain.Invalid
			}
		} else {
			var v string
			e = json.Unmarshal(raw, &v)
			if !(k == "channel" && v == "MOCK" || k == "payment_method" && v == "TEST") {
				return "", x, domain.Invalid
			}
		}
		if e != nil {
			return "", x, domain.Invalid
		}
	}
	if _, e = d.Token(); e != nil || d.Decode(new(any)) != io.EOF || len(seen) < 2 {
		return "", x, domain.Invalid
	}
	return keys[0], x, nil
}
func respond(c *gin.Context, status int, data any, e error) {
	req := c.GetString("request_id")
	now := time.Now().UTC()
	if e == nil {
		c.JSON(status, contract.OK(data, req, now))
		return
	}
	code := "SYSTEM_BUSY"
	var a *admin.Fault
	var f domain.Fault
	if errors.As(e, &a) {
		code = a.Code
	} else if errors.As(e, &f) {
		code = f.Error()
	} else if errors.Is(e, context.DeadlineExceeded) {
		code = "DEPENDENCY_TIMEOUT"
	}
	status, b := contract.ErrorResponse(contract.CommonError(code), req, now)
	if code == "SYSTEM_BUSY" {
		b.Code = "SERVICE_UNAVAILABLE"
	}
	if code == "ORDER_STATUS_CONFLICT" {
		status = 409
		b.Code = code
		b.Message = "当前状态不允许此操作"
	}
	c.JSON(status, b)
}
func pagination(raw string) (uint64, uint64, error) {
	p, size := uint64(1), uint64(20)
	q, e := url.ParseQuery(raw)
	if e != nil {
		return 0, 0, domain.Invalid
	}
	for k, v := range q {
		n, e := strconv.ParseUint(v[0], 10, 31)
		if len(v) != 1 || e != nil || n == 0 {
			return 0, 0, domain.Invalid
		}
		switch k {
		case "page":
			p = n
		case "page_size":
			size = n
		default:
			return 0, 0, domain.Invalid
		}
	}
	return p, size, nil
}
func Register(u, a *gin.RouterGroup, s application.Service, auth admin.Service, ch mock.Channel) {
	handle := func(c *gin.Context) {
		ctx := c.Request.Context()
		no := c.Param("order_no")
		if no == "" {
			no = c.Param("payment_no")
		}
		if strings.TrimSpace(no) == "" || utf8.RuneCountInString(no) > 64 || c.Request.URL.RawQuery != "" && (c.Request.Method == "POST" || c.Param("payment_no") != "") {
			respond(c, 0, nil, domain.Invalid)
			return
		}
		if c.FullPath() == "/admin/api/v1/mock/payments/:payment_no/trigger" {
			id := c.MustGet("admin_identity").(admin.Identity)
			if e := auth.Authorize(ctx, id, "mock.payment.trigger"); e != nil {
				respond(c, 0, nil, e)
				return
			}
			key, x, e := body(c, true)
			if e != nil {
				respond(c, 0, nil, e)
				return
			}
			ctx, cancel := context.WithTimeout(ctx, ch.Timeout)
			defer cancel()
			v, fresh, e := ch.Trigger(ctx, mock.Actor{ID: id.AdminID, Request: c.GetString("request_id"), Trace: c.GetString("trace_id")}, no, key, x)
			status := 200
			if e == nil && fresh {
				status = 202
				if x.Kind == "UNKNOWN" || x.Kind == "DELAY" || x.Kind == "DROP" {
					if _, err := s.Verify(ctx, no); err != nil && s.Log != nil {
						s.Log.Log("warn", "mock result pending verification", map[string]any{"payment_no": no})
					}
				}
			}
			respond(c, status, v, e)
			return
		}
		uid := c.MustGet("user_identity").(user.Identity).UserID
		if c.Request.Method == "POST" {
			key, _, e := body(c, false)
			if e != nil {
				respond(c, 0, nil, e)
				return
			}
			v, st, e := s.Create(ctx, uid, no, key)
			respond(c, st, v, e)
			return
		}
		if c.Param("payment_no") != "" {
			v, e := s.Get(ctx, uid, no)
			respond(c, 200, v, e)
			return
		}
		p, size, e := pagination(c.Request.URL.RawQuery)
		if e != nil {
			respond(c, 0, nil, e)
			return
		}
		v, e := s.List(ctx, uid, no, p, size)
		respond(c, 200, v, e)
	}
	a.POST("/mock/refunds/:refund_no/trigger", func(c *gin.Context) {
		ctx := c.Request.Context()
		id := c.MustGet("admin_identity").(admin.Identity)
		if e := auth.Authorize(ctx, id, "refund.manage"); e != nil {
			respond(c, 0, nil, e)
			return
		}
		key, x, e := body(c, true)
		no := c.Param("refund_no")
		if e != nil || strings.TrimSpace(no) == "" || len(no) > 64 || c.Request.URL.RawQuery != "" || strings.TrimSpace(x.Reason) == "" || utf8.RuneCountInString(x.Reason) > 500 {
			respond(c, 0, nil, domain.Invalid)
			return
		}
		op, fresh, e := ch.TriggerRefund(ctx, audit.RefundActor{ID: id.AdminID, Key: key, Trace: c.GetString("trace_id"), Request: c.GetString("request_id")}, no, x)
		st := 200
		if fresh {
			st = 202
		}
		respond(c, st, op, e)
	})
	u.POST("/orders/:order_no/payments", handle)
	u.GET("/orders/:order_no/payments", handle)
	u.GET("/payments/:payment_no", handle)
	a.POST("/mock/payments/:payment_no/trigger", handle)
}
