package orderhttp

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
	"ordersys/internal/modules/order/application"
	"ordersys/internal/modules/order/domain"
	risk "ordersys/internal/modules/risk/api"
	user "ordersys/internal/modules/user/api"
	"ordersys/internal/platform/clientip"
	"ordersys/internal/shared/contract"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

var keyPattern = regexp.MustCompile("^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$")

func Register(g *gin.RouterGroup, s application.Service, ip *clientip.Resolver) {
	handle := func(c *gin.Context) {
		uid := c.MustGet("user_identity").(user.Identity).UserID
		req := c.GetString("request_id")
		ctx := c.Request.Context()
		var data any
		var e error
		status := 200
		raw := c.Request.URL.RawQuery
		if strings.HasSuffix(c.FullPath(), "/cancel") {
			key, reason, err := cancellation(c)
			if err != nil {
				fail(c, err)
				return
			}
			data, status, e = s.Cancel(ctx, uid, c.Param("order_no"), key, reason, c.GetString("trace_id"))
		} else if c.Request.Method == http.MethodPost {
			create := c.FullPath() == "/api/v1/orders"
			if raw != "" || c.ContentType() != "application/json" {
				fail(c, domain.Invalid)
				return
			}
			r, err := decode(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20), create)
			if err != nil {
				fail(c, domain.Invalid)
				return
			}
			if create {
				keys := c.Request.Header.Values("Idempotency-Key")
				if len(keys) != 1 || !keyPattern.MatchString(keys[0]) {
					fail(c, domain.Invalid)
					return
				}
				addr, err := ip.Resolve(c.Request)
				if err != nil {
					fail(c, domain.Invalid)
					return
				}
				data, status, e = s.Submit(ctx, risk.Input{IP: addr, UserID: uid, RequestID: req, TraceID: c.GetString("trace_id")}, keys[0], r)
			} else {
				data, e = s.Preview(ctx, uid, r)
			}
		} else if no := c.Param("order_no"); no != "" {
			if raw != "" || strings.TrimSpace(no) == "" || utf8.RuneCountInString(no) > 64 {
				fail(c, domain.Invalid)
				return
			}
			data, e = s.Detail(ctx, uid, no, strings.HasSuffix(c.FullPath(), "/status"))
		} else {
			f, err := filter(raw)
			if err != nil {
				fail(c, domain.Invalid)
				return
			}
			data, e = s.List(ctx, uid, f)
		}
		if e != nil {
			fail(c, e)
			return
		}
		c.JSON(status, contract.OK(data, req, time.Now().UTC()))
	}
	g.POST("/cart/checkout-preview", handle)
	g.POST("/orders", handle)
	g.POST("/orders/:order_no/cancel", handle)
	g.GET("/orders", handle)
	g.GET("/orders/:order_no", handle)
	g.GET("/orders/:order_no/status", handle)
}
func fail(c *gin.Context, e error) {
	var a *admin.Fault
	var f *domain.Fault
	var u *user.Fault
	code := "SYSTEM_BUSY"
	if errors.As(e, &a) {
		code = a.Code
	} else if errors.As(e, &f) {
		code = f.Code
	} else if errors.As(e, &u) && u.Code == "RESOURCE_NOT_FOUND" {
		code = u.Code
	} else if errors.Is(e, context.DeadlineExceeded) {
		code = "DEPENDENCY_TIMEOUT"
	}
	status, b := contract.ErrorResponse(contract.CommonError(code), c.GetString("request_id"), time.Now().UTC())
	switch code {
	case "REFUND_IN_PROGRESS", "REFUND_EXPIRED":
		status = 409
		b.Message = "退款处理中或申请期限已过"
	case "REFUND_AMOUNT_EXCEEDED":
		status = 422
		b.Message = "超出可退金额或件数"
	case "ORDER_STATUS_CONFLICT":
		status = 409
		b.Message = "当前状态不允许取消"
	case "RISK_REJECTED":
		status = 403
		b.Message = "风控拒绝"
	case "POINT_LIMIT":
		status = 422
		b.Message = "积分超过抵扣上限"
	case "POINT_INSUFFICIENT":
		status = 409
		b.Message = "积分不足"
	case "QUOTE_EXPIRED", "QUOTE_MISMATCH", "QUOTE_USED", "PRICE_INCREASED", "INVENTORY_INSUFFICIENT":
		status = 409
		b.Message = "请重新确认报价或库存"
	case "SKU_NOT_AVAILABLE", "INVALID_TRADE", "AMOUNT_OVERFLOW":
		status = 422
		b.Message = "商品或金额不可用"
	}
	if code == "SYSTEM_BUSY" {
		code = "SERVICE_UNAVAILABLE"
	}
	b.Code = code
	if f != nil && f.Details != nil {
		b.Details = f.Details
	}
	c.AbortWithStatusJSON(status, b)
}
func filter(raw string) (domain.Filter, error) {
	f := domain.Filter{Page: 1, Size: 20}
	q, e := url.ParseQuery(raw)
	if e != nil {
		return f, e
	}
	for k, v := range q {
		if len(v) != 1 || v[0] == "" {
			return f, domain.Invalid
		}
		x := v[0]
		switch k {
		case "page":
			f.Page = domain.ID(x)
		case "page_size":
			f.Size = domain.ID(x)
		case "order_type":
			f.Type = x
			if x != "NORMAL" && x != "SECKILL" {
				return f, domain.Invalid
			}
		case "status":
			switch x {
			case "CREATING", "CREATE_FAILED", "PENDING_PAYMENT", "CLOSING", "PAID", "CLOSED", "REFUNDING", "PARTIALLY_REFUNDED", "REFUNDED":
				f.Status = x
			default:
				return f, domain.Invalid
			}
		case "created_from", "created_to":
			if _, e = time.Parse("2006-01-02T15:04:05.000Z", x); e != nil {
				return f, e
			}
			if k == "created_from" {
				f.From = x
			} else {
				f.To = x
			}
		default:
			return f, domain.Invalid
		}
	}
	if f.Page == 0 || f.Page > 2147483647 || f.Size == 0 || f.Size > 100 || f.To != "" && f.From >= f.To {
		return f, domain.Invalid
	}
	return f, nil
}

// Check field spelling and duplicates before encoding/json's case-insensitive binding.
func object(d *json.Decoder, create, line bool) error {
	if t, e := d.Token(); e != nil || t != json.Delim('{') {
		return domain.Invalid
	}
	seen := map[string]bool{}
	for d.More() {
		t, e := d.Token()
		k, ok := t.(string)
		if e != nil || !ok || seen[k] {
			return domain.Invalid
		}
		seen[k] = true
		if !line && k == "items" {
			if t, e = d.Token(); e != nil || t != json.Delim('[') {
				return domain.Invalid
			}
			for d.More() {
				if e = object(d, false, true); e != nil {
					return e
				}
			}
			if _, e = d.Token(); e != nil {
				return e
			}
			continue
		}
		v, e := d.Token()
		if e != nil || v == nil {
			return domain.Invalid
		}
		if line {
			if k != "quantity" && k != "sku_id" {
				return domain.Invalid
			}
		} else {
			switch k {
			case "address_id", "points_to_use":
			case "quote_id", "remark", "order_type":
				if !create || v == "" {
					return domain.Invalid
				}
			case "cart_item_ids":
				if v != json.Delim('[') {
					return domain.Invalid
				}
				for d.More() {
					if _, e = d.Token(); e != nil {
						return e
					}
				}
				if _, e = d.Token(); e != nil {
					return e
				}
				continue
			default:
				return domain.Invalid
			}
		}
		if k == "sku_id" || k == "address_id" {
			id, ok := v.(string)
			if !ok || domain.ID(id) == 0 {
				return domain.Invalid
			}
		}
	}
	_, e := d.Token()
	return e
}
func decode(reader io.Reader, create bool) (domain.Request, error) {
	var r domain.Request
	b, e := io.ReadAll(reader)
	if e != nil || !utf8.Valid(b) || object(json.NewDecoder(bytes.NewReader(b)), create, false) != nil || json.Unmarshal(b, &r) != nil {
		return r, domain.Invalid
	}
	return r, r.Normalize(create)
}
