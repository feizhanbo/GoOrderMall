package pointhttp

import (
	"errors"
	"github.com/gin-gonic/gin"
	"net/url"
	"ordersys/internal/modules/point/api"
	user "ordersys/internal/modules/user/api"
	"ordersys/internal/shared/contract"
	"strconv"
	"time"
)

func Register(g *gin.RouterGroup, s api.Reader) {
	handle := func(c *gin.Context) {
		req := c.GetString("request_id")
		fail := func(code string) {
			status, body := contract.ErrorResponse(contract.CommonError(code), req, time.Now().UTC())
			c.AbortWithStatusJSON(status, body)
		}
		raw, _ := c.Get("user_identity")
		id, ok := raw.(user.Identity)
		if !ok || id.UserID == 0 {
			fail("UNAUTHORIZED")
			return
		}
		ctx := c.Request.Context()
		var data any
		var e error
		if c.FullPath() == g.BasePath()+"/points/account" {
			if c.Request.URL.RawQuery != "" {
				fail("VALIDATION_ERROR")
				return
			}
			data, e = s.Account(ctx, id.UserID)
		} else {
			q, err := url.ParseQuery(c.Request.URL.RawQuery)
			if err != nil {
				fail("VALIDATION_ERROR")
				return
			}
			page, size := 1, 20
			for k, values := range q {
				x, err := strconv.Atoi(values[0])
				if err != nil || len(values) != 1 || strconv.Itoa(x) != values[0] || x < 1 {
					fail("VALIDATION_ERROR")
					return
				}
				switch k {
				case "page":
					page = x
				case "page_size":
					size = x
				default:
					fail("VALIDATION_ERROR")
					return
				}
			}
			data, e = s.Ledgers(ctx, id.UserID, page, size)
		}
		if errors.Is(e, api.ErrInvalid) {
			fail("VALIDATION_ERROR")
			return
		}
		if e != nil {
			fail("SYSTEM_BUSY")
			return
		}
		c.JSON(200, contract.OK(data, req, time.Now().UTC()))
	}
	g.GET("/points/account", handle)
	g.GET("/points/ledgers", handle)
}
