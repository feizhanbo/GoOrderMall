package orderhttp

import (
	"bytes"
	"encoding/json"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	admin "ordersys/internal/modules/admin/api"
	"ordersys/internal/modules/order/application"
	"ordersys/internal/modules/order/domain"
	"ordersys/internal/shared/contract"
	"strings"
	"time"
	"unicode/utf8"
)

func validNo(no string) bool {
	return strings.TrimSpace(no) != "" && utf8.ValidString(no) && utf8.RuneCountInString(no) <= 64
}
func cancellation(c *gin.Context) (string, string, error) {
	keys := c.Request.Header.Values("Idempotency-Key")
	if len(keys) != 1 || !keyPattern.MatchString(keys[0]) || !validNo(c.Param("order_no")) || c.Request.URL.RawQuery != "" {
		return "", "", domain.Invalid
	}
	b, e := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 16384))
	if e != nil || !utf8.Valid(b) {
		return "", "", domain.Invalid
	}
	if len(b) == 0 {
		return keys[0], "", nil
	}
	if c.ContentType() != "application/json" {
		return "", "", domain.Invalid
	}
	d := json.NewDecoder(bytes.NewReader(b))
	if t, e := d.Token(); e != nil || t != json.Delim('{') {
		return "", "", domain.Invalid
	}
	var reason string
	if d.More() {
		if t, e := d.Token(); e != nil || t != "reason" || d.Decode(&reason) != nil || strings.TrimSpace(reason) == "" || utf8.RuneCountInString(reason) > 500 {
			return "", "", domain.Invalid
		}
	}
	if t, e := d.Token(); e != nil || t != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return "", "", domain.Invalid
	}
	return keys[0], reason, nil
}

func RegisterAdmin(g *gin.RouterGroup, s application.Recovery, auth admin.Service) {
	g.GET("/orders/:order_no/exceptions", func(c *gin.Context) {
		ctx := c.Request.Context()
		if e := auth.Authorize(ctx, c.MustGet("admin_identity").(admin.Identity), "order.exceptions.read"); e != nil {
			fail(c, e)
			return
		}
		no := c.Param("order_no")
		f, e := filter(c.Request.URL.RawQuery)
		if !validNo(no) || e != nil || f.Status != "" || f.From != "" || f.To != "" || c.Request.URL.Query().Has("order_type") {
			fail(c, domain.Invalid)
			return
		}
		p, e := s.Exceptions(ctx, no, f)
		if e != nil {
			fail(c, e)
			return
		}
		c.JSON(200, contract.OK(p, c.GetString("request_id"), time.Now().UTC()))
	})
}
