package seckillhttp

import (
	"github.com/gin-gonic/gin"
	"net/url"
	admin "ordersys/internal/modules/admin/api"
	"ordersys/internal/modules/seckill/api"
	app "ordersys/internal/modules/seckill/application"
	"ordersys/internal/modules/seckill/domain"
	"ordersys/internal/shared/contract"
	"time"
)

func reports(g *gin.RouterGroup, s app.Campaigns, auth admin.Service) {
	protect := func(c *gin.Context) {
		id, ok := c.Get("admin_identity")
		actor, valid := id.(admin.Identity)
		if !ok || !valid {
			fail(c, admin.Fail("UNAUTHORIZED"))
			return
		}
		if err := auth.Authorize(c.Request.Context(), actor, "seckill.manage"); err != nil {
			fail(c, err)
			return
		}
		c.Next()
	}
	g.GET("/seckill/sessions/:id/metrics", protect, func(c *gin.Context) {
		id, e := positive(c.Param("id"))
		if e != nil || c.Request.URL.RawQuery != "" {
			fail(c, api.ErrInvalid)
			return
		}
		out, e := s.Metrics(c.Request.Context(), id)
		if e != nil {
			fail(c, e)
			return
		}
		c.JSON(200, contract.OK(out, c.GetString("request_id"), time.Now().UTC()))
	})
	g.GET("/seckill/requests", protect, func(c *gin.Context) {
		f, e := parseFilter(c.Request.URL.RawQuery)
		if e != nil {
			fail(c, e)
			return
		}
		out, e := s.Requests(c.Request.Context(), f)
		if e != nil {
			fail(c, e)
			return
		}
		c.JSON(200, contract.OK(out, c.GetString("request_id"), time.Now().UTC()))
	})
}
func parseFilter(raw string) (f app.Filter, e error) {
	vals, e := url.ParseQuery(raw)
	if e != nil {
		return f, api.ErrInvalid
	}
	for k, v := range vals {
		if len(v) != 1 {
			return f, api.ErrInvalid
		}
		switch k {
		case "session_id":
			f.Session, e = positive(v[0])
			if e != nil {
				return f, e
			}
		case "request_no":
			if !domain.Number(v[0]) {
				return f, api.ErrInvalid
			}
			f.Request = v[0]
		case "status":
			switch v[0] {
			case "ACCEPTED", "PROCESSING", "ORDER_CREATED", "FAILED", "COMPENSATED":
				f.Status = v[0]
			default:
				return f, api.ErrInvalid
			}
		default:
			continue
		}
		vals.Del(k)
	}
	f.Page, f.Size, f.Offset, e = paging(vals.Encode())
	return
}
