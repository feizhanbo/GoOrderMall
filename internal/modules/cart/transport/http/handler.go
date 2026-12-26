package carthttp

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"ordersys/internal/modules/cart/api"
	"ordersys/internal/modules/cart/application"
	"ordersys/internal/modules/cart/domain"
	user "ordersys/internal/modules/user/api"
	"ordersys/internal/shared/contract"
	"strconv"
	"time"
	"unicode/utf8"
)

type handler struct{ s *application.Service }

// Register receives the same authenticated group as the user's own resources.
func Register(g *gin.RouterGroup, s *application.Service) {
	h := handler{s}
	g.GET("/cart", h.handle)
	g.POST("/cart/items", h.handle)
	g.PATCH("/cart/items/:item_id", h.handle)
	g.DELETE("/cart/items/:item_id", h.handle)
}
func fail(c *gin.Context, e error) {
	code := "SYSTEM_BUSY"
	message := ""
	switch {
	case errors.Is(e, api.ErrInvalid):
		code = "VALIDATION_ERROR"
	case errors.Is(e, api.ErrMissing):
		code = "RESOURCE_NOT_FOUND"
	case errors.Is(e, domain.ErrLimit):
		code = "CART_LIMIT_EXCEEDED"
		message = "购物车种类或数量超限"
	case errors.Is(e, domain.ErrUnavailable):
		code = "PRODUCT_UNAVAILABLE"
		message = "商品不可售"
	}
	status, v := contract.ErrorResponse(contract.CommonError(code), c.GetString("request_id"), time.Now().UTC())
	if message != "" {
		status = 409
		v.Code = code
		v.Message = message
	}
	c.AbortWithStatusJSON(status, v)
}
func id(s string) uint64 {
	v, e := strconv.ParseUint(s, 10, 64)
	if e != nil || strconv.FormatUint(v, 10) != s {
		return 0
	}
	return v
}

type input struct {
	sku      uint64
	q        *int
	selected *bool
}

func decode(r io.Reader, add bool) (input, error) {
	var v input
	raw, e := io.ReadAll(r)
	if e != nil || !utf8.Valid(raw) {
		return v, api.ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, e := d.Token(); e != nil || tok != json.Delim('{') {
		return v, api.ErrInvalid
	}
	for d.More() {
		k, e := d.Token()
		if e != nil {
			return v, api.ErrInvalid
		}
		switch {
		case k == "sku_id" && add && v.sku == 0:
			var s string
			if d.Decode(&s) != nil || id(s) == 0 {
				return v, api.ErrInvalid
			}
			v.sku = id(s)
		case k == "quantity" && v.q == nil:
			if d.Decode(&v.q) != nil || v.q == nil || !domain.Valid(*v.q) {
				return v, api.ErrInvalid
			}
		case k == "selected" && !add && v.selected == nil:
			if d.Decode(&v.selected) != nil || v.selected == nil {
				return v, api.ErrInvalid
			}
		default:
			return v, api.ErrInvalid
		}
	}
	if _, e = d.Token(); e != nil || d.Decode(new(any)) != io.EOF || v.q == nil && v.selected == nil || add && v.sku == 0 {
		return v, api.ErrInvalid
	}
	return v, nil
}
func (h handler) handle(c *gin.Context) {
	ctx := c.Request.Context()
	uid := c.MustGet("user_identity").(user.Identity).UserID
	method := c.Request.Method
	item := id(c.Param("item_id"))
	if c.Request.URL.RawQuery != "" || (method == "PATCH" || method == "DELETE") && item == 0 {
		fail(c, api.ErrInvalid)
		return
	}
	var data any
	var e error
	switch method {
	case "GET":
		var lines []application.Line
		lines, e = h.s.List(ctx, uid)
		items := make([]response, len(lines))
		for i, l := range lines {
			items[i] = present(l)
		}
		data = gin.H{"items": items}
	case "DELETE":
		e = h.s.Delete(ctx, uid, item)
		data = struct{}{}
	default:
		v, err := decode(http.MaxBytesReader(c.Writer, c.Request.Body, 16384), method == "POST")
		if err != nil {
			fail(c, err)
			return
		}
		var line application.Line
		if method == "POST" {
			line, e = h.s.Add(ctx, uid, v.sku, *v.q)
		} else {
			line, e = h.s.Patch(ctx, uid, item, v.q, v.selected)
		}
		data = present(line)
	}
	if e != nil {
		fail(c, e)
		return
	}
	c.JSON(200, contract.OK(data, c.GetString("request_id"), time.Now().UTC()))
}

type response struct {
	api.Item
	Available bool    `json:"available"`
	Reason    *string `json:"unavailable_reason"`
	Product   gin.H   `json:"product"`
	SKU       gin.H   `json:"sku"`
}

func present(l application.Line) response {
	v := l.View
	r := response{Item: l.Item, Available: v.Available}
	if !v.Available {
		reason := "PRODUCT_UNAVAILABLE"
		r.Reason = &reason
	}
	if v.SKUID == 0 {
		return r
	}
	pid := strconv.FormatUint(v.ProductID, 10)
	r.Product = gin.H{"product_id": pid, "spu_no": v.SPUNo, "category_id": strconv.FormatUint(v.CategoryID, 10), "name": v.ProductName, "subtitle": v.Subtitle, "description": v.Description, "images": v.Images, "status": v.ProductStatus}
	r.SKU = gin.H{"product_id": pid, "sku_id": strconv.FormatUint(v.SKUID, 10), "sku_no": v.SKUNo, "sku_code": v.SKUCode, "sku_name": v.SKUName, "attributes": v.Attributes, "sale_price": v.SalePrice, "market_price": v.MarketPrice, "currency": v.Currency, "weight_gram": v.WeightGram, "status": v.SKUStatus}
	return r
}
