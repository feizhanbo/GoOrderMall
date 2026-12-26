package paymenthttp

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"ordersys/internal/modules/payment/domain"
	db "ordersys/internal/modules/payment/infrastructure"
	"ordersys/internal/shared/contract"
	"strings"
	"time"
	"unicode/utf8"
)

const layout = "2006-01-02T15:04:05.000Z"

func parseNotice(raw []byte) (domain.Notice, error) {
	var n domain.Notice
	if !utf8.Valid(raw) {
		return n, domain.Invalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, e := d.Token(); e != nil || t != json.Delim('{') {
		return n, domain.Invalid
	}
	seen := map[string]bool{}
	for d.More() {
		k, e := d.Token()
		name, ok := k.(string)
		if e != nil || !ok || seen[name] {
			return n, domain.Invalid
		}
		seen[name] = true
		if name == "amount" {
			if d.Decode(&n.Amount) != nil || n.Amount == 0 {
				return n, domain.Invalid
			}
			continue
		}
		var v string
		if d.Decode(&v) != nil || strings.TrimSpace(v) == "" || utf8.RuneCountInString(v) > 64 {
			return n, domain.Invalid
		}
		switch name {
		case "channel_event_id":
			n.Event = v
		case "payment_no":
			n.Payment = v
		case "order_no":
			n.Order = v
		case "channel_trade_no":
			n.Trade = v
		case "environment":
			n.Env = v
		case "merchant_no":
			n.Merchant = v
		case "app_id":
			n.App = v
		case "currency":
			n.Currency = v
		case "status":
			if v != "PROCESSING" && v != "SUCCEEDED" && v != "FAILED" {
				return n, domain.Invalid
			}
			n.Status = v
		case "occurred_at":
			n.At.Time, e = time.Parse(layout, v)
			if e != nil || n.At.Year() < 1000 {
				return n, domain.Invalid
			}
		default:
			return n, domain.Invalid
		}
	}
	if _, e := d.Token(); e != nil || len(seen) != 11 || d.Decode(new(any)) != io.EOF {
		return n, domain.Invalid
	}
	return n, nil
}
func Callback(r *gin.Engine, s db.Store, key string) {
	r.POST(domain.Path, func(c *gin.Context) {
		var id [16]byte
		if _, e := rand.Read(id[:]); e != nil {
			c.AbortWithStatus(503)
			return
		}
		fail := func(st int, code string) {
			_, b := contract.ErrorResponse(contract.CommonError("VALIDATION_ERROR"), hex.EncodeToString(id[:]), domain.Now())
			b.Code = code
			b.Message = "支付通知未受理"
			c.JSON(st, b)
		}
		raw, e := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 65536))
		if e != nil || c.ContentType() != "application/json" || c.Request.URL.RawQuery != "" {
			fail(400, "VALIDATION_ERROR")
			return
		}
		stamp := c.GetHeader("X-Mock-Timestamp")
		if _, e = time.Parse(layout, stamp); e != nil || len(c.Request.Header.Values("X-Mock-Timestamp")) != 1 || len(c.Request.Header.Values("X-Mock-Signature")) != 1 || !hmac.Equal([]byte(domain.Sign(key, stamp, raw)), []byte(c.GetHeader("X-Mock-Signature"))) {
			fail(401, "INVALID_SIGNATURE")
			return
		}
		n, e := parseNotice(raw)
		if e != nil {
			fail(400, "VALIDATION_ERROR")
			return
		}
		e = s.Callback(c.Request.Context(), n)
		switch {
		case e == nil:
			c.JSON(200, gin.H{"code": "SUCCESS"})
		case errors.Is(e, domain.Missing):
			fail(404, "RESOURCE_NOT_FOUND")
		case errors.Is(e, domain.Mismatch), errors.Is(e, domain.Collision):
			fail(409, e.Error())
		default:
			fail(503, "SERVICE_UNAVAILABLE")
		}
	})
}
