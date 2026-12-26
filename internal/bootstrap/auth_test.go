package bootstrap

import (
	"context"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"testing"
)

func TestAuthDisabledHasNoBusinessRoutes(t *testing.T) {
	cfg := testConfig()
	a := newAPIServer(cfg, quietLog())
	if e := attachAuth(context.Background(), cfg, nil, a.server.Handler.(*gin.Engine), quietLog()); e != nil {
		t.Fatal(e)
	}
	for _, path := range []string{"/api/v1/auth/register", "/api/v1/auth/login", "/api/v1/auth/refresh", "/api/v1/auth/logout", "/api/v1/users/me"} {
		w := httptest.NewRecorder()
		a.server.Handler.ServeHTTP(w, httptest.NewRequest("POST", path, nil))
		if w.Code != 404 {
			t.Fatal(path, w.Code)
		}
	}
}
