package userhttp

import (
	"encoding/json"
	"github.com/gin-gonic/gin"
	"ordersys/internal/modules/user/api"
	"strconv"
)

func parseAddress(c *gin.Context) (api.AddressInput, error) {
	var p api.AddressInput
	m, e := object(c, "recipient_name", "phone", "province", "city", "district", "detail", "postal_code", "is_default")
	if e != nil || len(m) == 0 {
		return p, api.Fail("VALIDATION_ERROR")
	}
	for k, dest := range map[string]**string{"recipient_name": &p.RecipientName, "phone": &p.Phone, "province": &p.Province, "city": &p.City, "district": &p.District, "detail": &p.Detail, "postal_code": &p.PostalCode} {
		raw, exists := m[k]
		if !exists {
			continue
		}
		if k == "postal_code" {
			p.PostalSet = true
			if string(raw) == "null" {
				continue
			}
		}
		v, e := str(m, k)
		if e != nil {
			return p, e
		}
		*dest = &v
	}
	if raw, exists := m["is_default"]; exists {
		if json.Unmarshal(raw, &p.Default) != nil || p.Default == nil {
			return p, api.Fail("VALIDATION_ERROR")
		}
	}
	return p, nil
}
func addressID(c *gin.Context) (uint64, error) {
	raw := c.Param("address_id")
	n, e := strconv.ParseUint(raw, 10, 64)
	if e != nil || n == 0 || strconv.FormatUint(n, 10) != raw {
		return 0, api.Fail("VALIDATION_ERROR")
	}
	return n, nil
}
func (h *Handler) addressRoutes(g *gin.RouterGroup) {
	g.GET("", func(c *gin.Context) {
		list, e := h.service.ListAddresses(c.Request.Context(), identity(c))
		if e != nil {
			writeError(c, e)
			return
		}
		ok(c, 200, list)
	})
	g.POST("", func(c *gin.Context) {
		p, e := parseAddress(c)
		if e != nil {
			writeError(c, e)
			return
		}
		a, e := h.service.CreateAddress(c.Request.Context(), identity(c), p)
		if e != nil {
			writeError(c, e)
			return
		}
		ok(c, 201, a)
	})
	g.GET("/:address_id", func(c *gin.Context) {
		key, e := addressID(c)
		if e != nil {
			writeError(c, e)
			return
		}
		a, e := h.service.GetAddress(c.Request.Context(), identity(c), key)
		if e != nil {
			writeError(c, e)
			return
		}
		ok(c, 200, a)
	})
	g.PATCH("/:address_id", h.updateAddress)
	g.PUT("/:address_id/default", h.updateAddress)
	g.DELETE("/:address_id", func(c *gin.Context) {
		key, e := addressID(c)
		if e != nil {
			writeError(c, e)
			return
		}
		if e = h.service.DeleteAddress(c.Request.Context(), identity(c), key); e != nil {
			writeError(c, e)
			return
		}
		ok(c, 200, struct{}{})
	})
}
func (h *Handler) updateAddress(c *gin.Context) {
	key, e := addressID(c)
	if e != nil {
		writeError(c, e)
		return
	}
	yes := true
	p := api.AddressInput{Default: &yes}
	if c.Request.Method == "PATCH" {
		p, e = parseAddress(c)
		if e != nil {
			writeError(c, e)
			return
		}
	}
	a, e := h.service.UpdateAddress(c.Request.Context(), identity(c), key, p)
	if e != nil {
		writeError(c, e)
		return
	}
	ok(c, 200, a)
}
