package inventoryhttp

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"net/url"
	admin "ordersys/internal/modules/admin/api"
	"ordersys/internal/modules/inventory/api"
	"ordersys/internal/shared/contract"
	"strconv"
	"time"
	"unicode/utf8"
)

// Register requires the authenticated ADMIN group supplied by bootstrap.
func Register(g *gin.RouterGroup, svc api.Management, auth admin.Service) {
	handle := func(c *gin.Context) {
		ctx := c.Request.Context()
		identity, ok := c.Get("admin_identity")
		actor, valid := identity.(admin.Identity)
		if !ok || !valid || actor.AdminID == 0 {
			fail(c, admin.Fail("UNAUTHORIZED"))
			return
		}
		write := c.Request.Method == http.MethodPost
		permission := "inventory.read"
		if write {
			permission = "inventory.adjust"
		}
		if e := auth.Authorize(ctx, actor, permission); e != nil {
			fail(c, e)
			return
		}
		req := c.GetString("request_id")
		var data any
		status := 200
		var err error
		if write {
			if c.Request.URL.RawQuery != "" || c.ContentType() != "application/json" {
				fail(c, api.ErrInvalid)
				return
			}
			body, e := decode(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
			if e != nil {
				fail(c, e)
				return
			}
			fresh, e := svc.Adjust(ctx, api.Actor{AdminID: actor.AdminID, RequestID: req, TraceID: c.GetString("trace_id")}, body)
			if e != nil {
				fail(c, e)
				return
			}
			if fresh {
				status = 201
			}
			data = body
		} else {
			stock := c.FullPath() == "/admin/api/v1/inventory/stocks"
			f, e := filter(c.Request.URL.RawQuery, stock)
			if e != nil {
				fail(c, e)
				return
			}
			if stock {
				data, err = svc.Stocks(ctx, f)
			} else {
				data, err = svc.Reservations(ctx, f)
			}
			if err != nil {
				fail(c, err)
				return
			}
		}
		c.JSON(status, contract.OK(data, req, time.Now().UTC()))
	}
	g.GET("/inventory/stocks", handle)
	g.GET("/inventory/reservations", handle)
	g.POST("/inventory/adjustments", handle)
}

func fail(c *gin.Context, e error) {
	var f *admin.Fault
	code := "SYSTEM_BUSY"
	switch {
	case errors.As(e, &f):
		code = f.Code
	case errors.Is(e, api.ErrInvalid):
		code = "VALIDATION_ERROR"
	case errors.Is(e, api.ErrConflict):
		code = "IDEMPOTENCY_CONFLICT"
	}
	status, body := contract.ErrorResponse(contract.CommonError(code), c.GetString("request_id"), time.Now().UTC())
	if errors.Is(e, api.ErrInsufficient) {
		status = 409
		body.Code = "INVENTORY_INSUFFICIENT"
		body.Message = "可用库存不足"
	}
	if errors.Is(e, api.ErrOverflow) {
		status = 422
		body.Code = "INVENTORY_OVERFLOW"
		body.Message = "库存数量越界"
	}
	c.AbortWithStatusJSON(status, body)
}
func positive(v string) (uint64, error) {
	n, e := strconv.ParseUint(v, 10, 64)
	if e != nil || n == 0 || strconv.FormatUint(n, 10) != v {
		return 0, api.ErrInvalid
	}
	return n, nil
}
func filter(raw string, stock bool) (api.Filter, error) {
	f := api.Filter{Page: 1, PageSize: 20}
	values, e := url.ParseQuery(raw)
	if e != nil {
		return f, api.ErrInvalid
	}
	for k, v := range values {
		if len(v) != 1 || v[0] == "" {
			return f, api.ErrInvalid
		}
		switch {
		case k == "page":
			f.Page, e = positive(v[0])
		case k == "page_size":
			f.PageSize, e = positive(v[0])
		case stock && k == "sku_id":
			f.SKU, e = positive(v[0])
		case stock && k == "warehouse_code" && v[0] == api.DefaultWarehouse:
		case !stock && k == "order_no":
			f.Order = v[0]
		default:
			return f, api.ErrInvalid
		}
		if e != nil {
			return f, e
		}
	}
	return f, nil
}

// Read exactly the named fields once. encoding/json alone accepts duplicates and case aliases.
func object(d *json.Decoder, fields map[string]any) bool {
	if v, e := d.Token(); e != nil || v != json.Delim('{') {
		return false
	}
	for d.More() {
		k, e := d.Token()
		if e != nil {
			return false
		}
		name, ok := k.(string)
		dst := fields[name]
		if !ok || dst == nil || d.Decode(dst) != nil {
			return false
		}
		delete(fields, name)
	}
	v, e := d.Token()
	return len(fields) == 0 && e == nil && v == json.Delim('}')
}
func decode(r io.Reader) (api.Adjustment, error) {
	var a api.Adjustment
	raw, e := io.ReadAll(r)
	if e != nil || !utf8.Valid(raw) {
		return a, api.ErrInvalid
	}
	var lines []json.RawMessage
	d := json.NewDecoder(bytes.NewReader(raw))
	if !object(d, map[string]any{"adjustment_no": &a.No, "reason": &a.Reason, "items": &lines}) || d.Decode(new(any)) != io.EOF {
		return a, api.ErrInvalid
	}
	for _, line := range lines {
		var x api.Change
		var id string
		if !object(json.NewDecoder(bytes.NewReader(line)), map[string]any{"sku_id": &id, "warehouse_code": &x.Warehouse, "delta": &x.Delta}) {
			return a, api.ErrInvalid
		}
		x.SKU, e = positive(id)
		if e != nil {
			return a, e
		}
		a.Items = append(a.Items, x)
	}
	return a, nil
}
