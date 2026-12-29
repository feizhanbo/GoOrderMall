package recovery

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	admin "ordersys/internal/modules/admin/api"
	"ordersys/internal/shared/contract"
)

var locator = regexp.MustCompile("^[TO][1-9][0-9]{0,19}$")
var uuid = regexp.MustCompile("^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$")

func reason(c *gin.Context) (string, bool) {
	if c.ContentType() != "application/json" {
		return "", false
	}
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 8192))
	if err != nil || !utf8.Valid(raw) {
		return "", false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, e := dec.Token(); e != nil || t != json.Delim('{') {
		return "", false
	}
	if t, e := dec.Token(); e != nil || t != "reason" {
		return "", false
	}
	var v string
	if dec.Decode(&v) != nil || dec.More() || strings.TrimSpace(v) == "" || utf8.RuneCountInString(v) > 500 {
		return "", false
	}
	t, e := dec.Token()
	return v, e == nil && t == json.Delim('}') && dec.Decode(new(any)) == io.EOF
}

func filter(raw string) (uint64, uint64, uint64, string, error) {
	invalid := admin.Fail("VALIDATION_ERROR")
	q, err := url.ParseQuery(raw)
	if err != nil {
		return 0, 0, 0, "", invalid
	}
	var page, size *uint64
	for k, vs := range q {
		if len(vs) != 1 {
			return 0, 0, 0, "", invalid
		}
		if k == "source" && (vs[0] == "WORKER" || vs[0] == "CONSUMER" || vs[0] == "OUTBOX") {
			continue
		}
		n, e := strconv.ParseUint(vs[0], 10, 64)
		if e != nil {
			return 0, 0, 0, "", invalid
		}
		switch k {
		case "page":
			page = &n
		case "page_size":
			size = &n
		default:
			return 0, 0, 0, "", invalid
		}
	}
	p, s, offset, e := contract.Pagination(page, size, 100)
	if e != nil {
		return 0, 0, 0, "", invalid
	}
	return p, s, offset, q.Get("source"), nil
}

func Register(g *gin.RouterGroup, s Store, auth admin.Service) {
	handle := func(c *gin.Context) {
		ctx := c.Request.Context()
		req := c.GetString("request_id")
		fail := func(err error) {
			code := "SYSTEM_BUSY"
			var f *admin.Fault
			switch {
			case errors.As(err, &f):
				code = f.Code
			case errors.Is(err, sql.ErrNoRows):
				code = "RESOURCE_NOT_FOUND"
			case errors.Is(err, ErrConflict), errors.Is(err, ErrBlocked):
				code = "IDEMPOTENCY_CONFLICT"
			}
			status, body := contract.ErrorResponse(contract.CommonError(code), req, time.Now().UTC())
			if errors.Is(err, ErrBlocked) {
				status = 409
				body.Code = "TASK_RETRY_FORBIDDEN"
				body.Message = "任务不可重试"
				if c.Param("issue_id") != "" {
					body.Code = "INSPECTION_CONFLICT"
					body.Message = "当前状态不可申请复核"
				}
			}
			c.JSON(status, body)
		}
		value, _ := c.Get("admin_identity")
		id, ok := value.(admin.Identity)
		if !ok || id.AdminID == 0 {
			fail(admin.Fail("UNAUTHORIZED"))
			return
		}
		if e := auth.Authorize(ctx, id, "tasks.manage"); e != nil {
			fail(e)
			return
		}
		if c.FullPath() == "/admin/api/v1/inspections" || c.Param("issue_id") != "" {
			s.inspectionHTTP(c, id, fail)
			return
		}
		no := c.Param("task_no")
		var data any
		var err error
		status := 200
		if no == "" {
			p, size, off, source, e := filter(c.Request.URL.RawQuery)
			if e != nil {
				fail(e)
				return
			}
			data, err = s.List(ctx, p, size, off, source)
		} else if !locator.MatchString(no) || c.Request.URL.RawQuery != "" {
			fail(admin.Fail("VALIDATION_ERROR"))
			return
		} else if c.Request.Method == "GET" {
			data, err = s.Detail(ctx, no)
		} else {
			keys := c.Request.Header.Values("Idempotency-Key")
			v, ok := reason(c)
			if !ok || len(keys) != 1 || !uuid.MatchString(keys[0]) {
				fail(admin.Fail("VALIDATION_ERROR"))
				return
			}
			var fresh bool
			fresh, err = s.Retry(ctx, no, Actor{id.AdminID, keys[0], v, req, c.GetString("trace_id")})
			if fresh {
				status = 202
			}
			data = gin.H{"task_no": no, "accepted": true}
		}
		if err != nil {
			fail(err)
			return
		}
		c.JSON(status, contract.OK(data, req, time.Now().UTC()))
	}
	g.GET("/inspections", handle)
	g.GET("/inspections/:issue_id", handle)
	g.POST("/inspections/:issue_id/recheck", handle)
	g.GET("/tasks", handle)
	g.GET("/tasks/:task_no", handle)
	g.POST("/tasks/:task_no/retry", handle)
}
