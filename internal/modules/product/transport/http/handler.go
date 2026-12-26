package producthttp

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/gin-gonic/gin"
	"github.com/go-sql-driver/mysql"
	"io"
	"net/http"
	"net/url"
	admin "ordersys/internal/modules/admin/api"
	app "ordersys/internal/modules/product/application"
	"ordersys/internal/modules/product/domain"
	db "ordersys/internal/modules/product/infrastructure"
	"ordersys/internal/shared/contract"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type handler struct {
	s      *app.Service
	admins admin.Service
}

func Register(r *gin.Engine, s *app.Service, admins admin.Service) {
	h := handler{s, admins}
	pub := r.Group("/api/v1", metadata)
	pub.GET("/categories", h.route("category", false))
	pub.GET("/products", h.route("products", false))
	pub.GET("/products/:product_id", h.route("product", false))
	pub.GET("/skus/:sku_id", h.route("sku", false))
	if admins == nil {
		return
	}
	g := r.Group("/admin/api/v1", metadata)
	g.GET("/categories", h.route("category", true))
	g.GET("/categories/:category_id", h.route("category", true))
	g.POST("/categories", h.route("category.create", true))
	g.PATCH("/categories/:category_id", h.route("category.update", true))
	g.GET("/products", h.route("products", true))
	g.GET("/products/:product_id", h.route("product", true))
	g.POST("/products", h.route("product.create", true))
	g.PATCH("/products/:product_id", h.route("product.update", true))
	g.POST("/products/:product_id/publish", h.route("product.publish", true))
	g.POST("/products/:product_id/unpublish", h.route("product.unpublish", true))
	g.GET("/products/:product_id/skus", h.route("skus", true))
	g.POST("/products/:product_id/skus", h.route("sku.create", true))
	g.GET("/skus/:sku_id", h.route("sku", true))
	g.PATCH("/skus/:sku_id", h.route("sku.update", true))
}

var identifier = regexp.MustCompile("^[A-Za-z0-9_.:-]{1,64}$")

func metadata(c *gin.Context) {
	for _, k := range []string{"X-Request-ID", "X-Trace-ID"} {
		v := c.GetHeader(k)
		if v == "" {
			var b [16]byte
			if _, e := rand.Read(b[:]); e != nil {
				fail(c, e)
				return
			}
			v = hex.EncodeToString(b[:])
		}
		if !identifier.MatchString(v) {
			fail(c, domain.Invalid)
			return
		}
		if k == "X-Request-ID" {
			c.Set("request_id", v)
		} else {
			c.Set("trace_id", v)
		}
	}
	c.Header("X-Request-ID", c.GetString("request_id"))
	c.Header("Cache-Control", "no-store")
}
func fail(c *gin.Context, e error) {
	code := "SYSTEM_BUSY"
	var a *admin.Fault
	var m *mysql.MySQLError
	switch {
	case errors.Is(e, domain.Invalid):
		code = "VALIDATION_ERROR"
	case errors.Is(e, sql.ErrNoRows), errors.Is(e, domain.Missing):
		code = "RESOURCE_NOT_FOUND"
	case errors.As(e, &a):
		code = a.Code
	case errors.As(e, &m) && m.Number == 1062:
		code = "CONFLICT"
	case errors.Is(e, domain.State):
		code = "INVALID_STATE"
	}
	status, v := contract.ErrorResponse(contract.CommonError(code), c.GetString("request_id"), time.Now().UTC())
	if code == "CONFLICT" || code == "INVALID_STATE" {
		status = 409
		v.Code = code
		v.Message = "商品状态或编码冲突"
	}
	c.AbortWithStatusJSON(status, v)
}
func (h handler) route(action string, managed bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		write := c.Request.Method != "GET"
		var actor uint64
		if managed {
			values := c.Request.Header.Values("Authorization")
			if len(values) != 1 || !strings.HasPrefix(values[0], "Bearer ") {
				fail(c, admin.Fail("UNAUTHORIZED"))
				return
			}
			identity, e := h.admins.ResolveSession(ctx, strings.TrimPrefix(values[0], "Bearer "))
			if e != nil {
				fail(c, e)
				return
			}
			permission := "product.read"
			if write {
				permission = "product.write"
			}
			if e = h.admins.Authorize(ctx, identity, permission); e != nil {
				fail(c, e)
				return
			}
			actor = identity.AdminID
			c.Set("admin_id", strconv.FormatUint(actor, 10))
		}
		var id uint64
		if len(c.Params) > 0 {
			id = number(c.Params[0].Value)
			if id == 0 {
				fail(c, domain.Invalid)
				return
			}
		}
		f, e := filter(c.Request.URL.RawQuery, action, managed)
		if e != nil {
			fail(c, e)
			return
		}
		status := 200
		request := c.GetString("request_id")
		var data any
		if write {
			fields, reason, err := body(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20), action)
			if err != nil {
				fail(c, err)
				return
			}
			data, e = h.s.Write(ctx, app.Command{Action: action, ID: id, Actor: actor, Reason: reason, Request: request, Trace: c.GetString("trace_id"), Fields: fields})
			if strings.HasSuffix(action, ".create") {
				status = 201
			}
		} else {
			data, e = h.s.Query(ctx, action, id, f)
		}
		if e != nil {
			fail(c, e)
			return
		}
		c.JSON(status, contract.OK(data, request, time.Now().UTC()))
	}
}
func number(s string) uint64 {
	v, e := strconv.ParseUint(s, 10, 64)
	if e != nil || strconv.FormatUint(v, 10) != s {
		return 0
	}
	return v
}
func filter(raw, action string, managed bool) (db.Filter, error) {
	f := db.Filter{Page: 1, Size: 20, Admin: managed}
	values, e := url.ParseQuery(raw)
	if e != nil {
		return f, domain.Invalid
	}
	for k, a := range values {
		if len(a) != 1 || action != "products" && action != "skus" {
			return f, domain.Invalid
		}
		v := a[0]
		switch {
		case k == "page" && number(v) > 0:
			f.Page = number(v)
		case k == "page_size" && number(v) > 0 && number(v) <= 100:
			f.Size = number(v)
		case action == "skus":
			return f, domain.Invalid
		case k == "category_id" && number(v) > 0:
			f.Category = number(v)
		case k == "keyword" && domain.Text(v, 255):
			f.Keyword = v
		case k == "status" && managed && (v == "DRAFT" || v == "ON_SALE"):
			f.Status = v
		case k == "sort" && (v == "created_at_desc" || v == "price_desc" || v == "price_asc"):
			f.Sort = v
		default:
			return f, domain.Invalid
		}
	}
	return f, nil
}
func body(r io.Reader, action string) (json.RawMessage, string, error) {
	raw, e := io.ReadAll(r)
	if e != nil || !utf8.Valid(raw) {
		return nil, "", domain.Invalid
	}
	fields, e := object(raw)
	if e != nil {
		return nil, "", e
	}
	var reason string
	if json.Unmarshal(fields["reason"], &reason) != nil || !domain.Text(reason, 512) {
		return nil, "", domain.Invalid
	}
	delete(fields, "reason")
	var allowed, required string
	switch action {
	case "category.create", "category.update":
		allowed = "parent_id category_code name sort_order status"
		required = "parent_id category_code name"
	case "sku.create", "sku.update":
		allowed = "sku_code sku_name attributes sale_price market_price currency weight_gram status"
		required = "sku_code sku_name sale_price market_price currency"
	case "product.create", "product.update":
		allowed = "category_id name subtitle description images"
		required = "category_id name images"
	}
	if strings.HasSuffix(action, ".create") {
		for _, k := range strings.Fields(required) {
			if fields[k] == nil {
				return nil, "", domain.Invalid
			}
		}
	}
	if allowed != "" && len(fields) == 0 {
		return nil, "", domain.Invalid
	}
	for k, v := range fields {
		if k == "" || strings.Contains(k, " ") || !strings.Contains(" "+allowed+" ", " "+k+" ") {
			return nil, "", domain.Invalid
		}
		if string(v) == "null" {
			switch k {
			case "parent_id", "subtitle", "description", "attributes", "weight_gram":
				continue
			}
			return nil, "", domain.Invalid
		}
		if k == "parent_id" || k == "category_id" {
			var id string
			if json.Unmarshal(v, &id) != nil || number(id) == 0 {
				return nil, "", domain.Invalid
			}
		}
		if k == "attributes" {
			if _, e := object(v); e != nil {
				return nil, "", e
			}
		}
	}
	b, e := json.Marshal(fields)
	return b, reason, e
}
func object(raw []byte) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	t, e := d.Token()
	if e != nil || t != json.Delim('{') {
		return nil, domain.Invalid
	}
	m := map[string]json.RawMessage{}
	for d.More() {
		k, e := d.Token()
		key, ok := k.(string)
		var v json.RawMessage
		if e != nil || !ok || m[key] != nil || d.Decode(&v) != nil {
			return nil, domain.Invalid
		}
		m[key] = v
	}
	if _, e = d.Token(); e != nil || d.Decode(new(any)) != io.EOF {
		return nil, domain.Invalid
	}
	return m, nil
}
