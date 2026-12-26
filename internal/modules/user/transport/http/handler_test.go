package userhttp

import (
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStrictObject(t *testing.T) {
	for _, body := range []string{`null`, `[]`, `{"password":"a","password":"b"}`, `{"unexpected":1}`, `{} {}`, `{"password":`, string([]byte{'{', '"', 'p', 'a', 's', 's', 'w', 'o', 'r', 'd', '"', ':', '"', 255, '"', '}'}), `{"password":"` + strings.Repeat("x", 17000) + `"}`} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/", strings.NewReader(body))
		if _, e := object(c, "password"); e == nil {
			t.Fatal("bad JSON accepted")
		}
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/", strings.NewReader(`{"password":"valid"}`))
	o, e := object(c, "password")
	if e != nil {
		t.Fatal(e)
	}
	if v, e := str(o, "password"); e != nil || v != "valid" {
		t.Fatal(e)
	}
}
