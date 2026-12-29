package seckillhttp

import (
	"encoding/json"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	risk "ordersys/internal/modules/risk/api"
	"ordersys/internal/modules/seckill/api"
	app "ordersys/internal/modules/seckill/application"
	user "ordersys/internal/modules/user/api"
	"ordersys/internal/platform/clientip"
	"ordersys/internal/shared/contract"
	"strings"
	"time"
)

func parseSubmit(raw []byte) (v api.Submit, e error) {
	if _, e = object(raw, "sku_id quantity address_id session_version"); e != nil {
		return
	}
	if json.Unmarshal(raw, &v) != nil || v.Quantity < 1 || v.Quantity > 999 {
		return v, api.ErrInvalid
	}
	return
}
func RegisterAdmission(g *gin.RouterGroup, s app.Admission, ip *clientip.Resolver) {
	g.POST("/seckill/sessions/:id/requests", func(c *gin.Context) {
		keys := c.Request.Header.Values("Idempotency-Key")
		sid, e := positive(c.Param("id"))
		if e != nil || len(keys) != 1 || !uuid.MatchString(keys[0]) || c.Request.URL.RawQuery != "" || c.ContentType() != "application/json" {
			fail(c, api.ErrInvalid)
			return
		}
		b, e := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
		if e != nil {
			fail(c, api.ErrInvalid)
			return
		}
		v, e := parseSubmit(b)
		if e != nil {
			fail(c, e)
			return
		}
		addr, e := ip.Resolve(c.Request)
		if e != nil {
			fail(c, api.ErrInvalid)
			return
		}
		req := c.GetString("request_id")
		data, status, e := s.Submit(c.Request.Context(), risk.Input{UserID: c.MustGet("user_identity").(user.Identity).UserID, SessionID: sid, IP: addr, TraceID: c.GetString("trace_id"), RequestID: req, RequestKey: strings.ToLower(keys[0])}, v)
		if e != nil {
			fail(c, e)
			return
		}
		c.JSON(status, contract.OK(data, req, time.Now().UTC()))
	})
	g.GET("/seckill/requests/:no", func(c *gin.Context) {
		if c.Request.URL.RawQuery != "" {
			fail(c, api.ErrInvalid)
			return
		}
		v, e := s.Query(c.Request.Context(), c.MustGet("user_identity").(user.Identity).UserID, c.Param("no"))
		if e != nil {
			fail(c, e)
			return
		}
		c.JSON(200, contract.OK(v, c.GetString("request_id"), time.Now().UTC()))
	})
}
