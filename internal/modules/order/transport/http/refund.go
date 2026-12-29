package orderhttp

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"net/url"
	admin "ordersys/internal/modules/admin/api"
	audit "ordersys/internal/modules/audit/api"
	"ordersys/internal/modules/order/application"
	"ordersys/internal/modules/order/domain"
	user "ordersys/internal/modules/user/api"
	"ordersys/internal/shared/contract"
	"strings"
	"time"
	"unicode/utf8"
)

type RefundOperator interface {
	Manual(context.Context, audit.RefundActor, string, string, string) (bool, error)
}

func refundBody(c *gin.Context, action string) (string, domain.Apply, application.Decision, error) {
	var a domain.Apply
	var d application.Decision
	bad := func() (string, domain.Apply, application.Decision, error) { return "", a, d, domain.Invalid }
	keys := c.Request.Header.Values("Idempotency-Key")
	if len(keys) != 1 || !keyPattern.MatchString(keys[0]) || c.Request.URL.RawQuery != "" || c.ContentType() != "application/json" {
		return bad()
	}
	b, e := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	if e != nil || !utf8.Valid(b) {
		return bad()
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if t, e := dec.Token(); e != nil || t != json.Delim('{') {
		return bad()
	}
	seen := map[string]bool{}
	for dec.More() {
		t, e := dec.Token()
		k, ok := t.(string)
		if e != nil || !ok || seen[k] {
			return bad()
		}
		seen[k] = true
		if k == "items" && action == "apply" {
			if t, e = dec.Token(); e != nil || t != json.Delim('[') {
				return bad()
			}
			a.Items = []domain.RefundLine{}
			for dec.More() {
				if t, e = dec.Token(); e != nil || t != json.Delim('{') || len(a.Items) >= 200 {
					return bad()
				}
				var x domain.RefundLine
				for dec.More() {
					key, e := dec.Token()
					if e != nil {
						return bad()
					}
					switch key {
					case "order_item_id":
						var raw string
						if x.ID != 0 || dec.Decode(&raw) != nil {
							return bad()
						}
						x.ID = domain.ID(raw)
						if x.ID == 0 {
							return bad()
						}
					case "quantity":
						if x.Qty != 0 || dec.Decode(&x.Qty) != nil || x.Qty == 0 {
							return bad()
						}
					default:
						return bad()
					}
				}
				if _, e = dec.Token(); e != nil {
					return bad()
				}
				a.Items = append(a.Items, x)
			}
			if _, e = dec.Token(); e != nil {
				return bad()
			}
			continue
		}
		var v string
		max := 500
		if k == "internal_remark" {
			max = 1000
		}
		if dec.Decode(&v) != nil || strings.TrimSpace(v) == "" || utf8.RuneCountInString(v) > max {
			return bad()
		}
		switch {
		case action == "apply" && k == "refund_type":
			a.Type = v
		case action != "reject" && k == "reason":
			a.Reason = v
			d.Reason = v
		case action == "reject" && k == "reject_reason_code":
			switch v {
			case "INSUFFICIENT_EVIDENCE", "INVALID_REFUND_REASON", "AMOUNT_MISMATCH", "DUPLICATE_APPLICATION", "OTHER":
				d.Code = v
			default:
				return bad()
			}
		case action == "reject" && k == "reject_reason":
			d.Reject = v
		case action == "reject" && k == "internal_remark":
			d.Remark = v
		default:
			return bad()
		}
	}
	if _, e = dec.Token(); e != nil || dec.Decode(new(any)) != io.EOF {
		return bad()
	}
	if action == "apply" && a.Validate() != nil || action == "reject" && (d.Code == "" || d.Reject == "") || action != "reject" && d.Reason == "" {
		return bad()
	}
	return keys[0], a, d, nil
}
func refundFilter(raw string, uid uint64, no string) (application.RefundFilter, error) {
	f := application.RefundFilter{UID: uid, Order: no, Page: 1, Size: 20}
	q, e := url.ParseQuery(raw)
	if e != nil {
		return f, domain.Invalid
	}
	for k, v := range q {
		if len(v) != 1 || !validNo(v[0]) {
			return f, domain.Invalid
		}
		switch k {
		case "page":
			f.Page = domain.ID(v[0])
		case "page_size":
			f.Size = domain.ID(v[0])
		default:
			if uid != 0 {
				return f, domain.Invalid
			}
			switch k {
			case "status":
				switch v[0] {
				case "PENDING_REVIEW", "REJECTED", "PENDING", "PROCESSING", "UNKNOWN", "FAILED", "SUCCEEDED":
					f.Status = v[0]
				default:
					return f, domain.Invalid
				}
			case "order_no":
				f.Order = v[0]
			case "refund_no":
				f.No = v[0]
			default:
				return f, domain.Invalid
			}
		}
	}
	if f.Page == 0 || f.Page > 2147483647 || f.Size == 0 || f.Size > 100 {
		return f, domain.Invalid
	}
	return f, nil
}
func RegisterRefunds(u, g *gin.RouterGroup, s application.RefundService, auth admin.Service, ops RefundOperator) {
	handle := func(action string) gin.HandlerFunc {
		return func(c *gin.Context) {
			ctx := c.Request.Context()
			var uid uint64
			var actor audit.RefundActor
			if strings.HasPrefix(c.FullPath(), "/admin/") {
				id := c.MustGet("admin_identity").(admin.Identity)
				if e := auth.Authorize(ctx, id, "refund.manage"); e != nil {
					fail(c, e)
					return
				}
				actor = audit.RefundActor{ID: id.AdminID, Request: c.GetString("request_id"), Trace: c.GetString("trace_id")}
			} else {
				uid = c.MustGet("user_identity").(user.Identity).UserID
				if uid == 0 {
					fail(c, domain.Invalid)
					return
				}
			}
			order, no := c.Param("order_no"), c.Param("refund_no")
			if no != "" && !validNo(no) || order != "" && !validNo(order) {
				fail(c, domain.Invalid)
				return
			}
			var data any
			var e error
			st := 200
			switch action {
			case "get":
				if c.Request.URL.RawQuery != "" {
					fail(c, domain.Invalid)
					return
				}
				data, e = s.Refund(ctx, uid, no)
			case "list":
				f, err := refundFilter(c.Request.URL.RawQuery, uid, order)
				if err != nil {
					fail(c, err)
					return
				}
				data, e = s.ListRefunds(ctx, f)
			default:
				key, a, d, err := refundBody(c, action)
				if err != nil {
					fail(c, err)
					return
				}
				actor.Key = key
				switch action {
				case "apply":
					data, st, e = s.Apply(ctx, uid, order, key, c.GetString("trace_id"), a)
				case "approve", "reject":
					data, st, e = s.Review(ctx, actor, no, action, d)
				default:
					if action == "retry" {
						v, err := s.Refund(ctx, 0, no)
						if err == nil && v.Kind != "SYSTEM" {
							fail(c, domain.Fail("ORDER_STATUS_CONFLICT"))
							return
						}
						if err != nil && err.Error() != "RESOURCE_NOT_FOUND" {
							fail(c, err)
							return
						}
					}
					fresh, err := ops.Manual(ctx, actor, no, action, d.Reason)
					if err != nil {
						switch err.Error() {
						case "ORDER_STATUS_CONFLICT", "IDEMPOTENCY_CONFLICT", "RESOURCE_NOT_FOUND":
							err = domain.Fail(err.Error())
						}
						fail(c, err)
						return
					}
					if fresh {
						st = 202
					}
					if e = s.Sync(ctx, no); e == nil {
						data, e = s.Refund(ctx, 0, no)
					}
				}
			}
			if e != nil {
				fail(c, e)
				return
			}
			c.JSON(st, contract.OK(data, c.GetString("request_id"), time.Now().UTC()))
		}
	}
	u.POST("/orders/:order_no/refunds", handle("apply"))
	u.GET("/orders/:order_no/refunds", handle("list"))
	u.GET("/refunds/:refund_no", handle("get"))
	g.GET("/refunds", handle("list"))
	for _, op := range []string{"approve", "reject", "query", "retry"} {
		g.POST("/refunds/:refund_no/"+op, handle(op))
	}
}
