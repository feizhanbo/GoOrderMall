package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"ordersys/internal/config"
	"ordersys/internal/platform/logger"
)

type apiServer struct {
	server *http.Server
	ready  atomic.Bool
	log    *logger.Logger
	check  func(context.Context) error
}

func newAPIServer(cfg config.Config, log *logger.Logger) *apiServer {
	a := &apiServer{log: log}
	r := gin.New()
	// Empty configuration does not trust forwarded IPs; Validate checks the CIDRs.
	_ = r.SetTrustedProxies(cfg.HTTP.TrustedProxies)
	r.Use(func(c *gin.Context) {
		start := time.Now()
		completed := false
		defer func() {
			// Go 1.20 recover() also returns nil for panic(nil).
			if recovered := recover(); recovered != nil || !completed {
				log.Log("error", "HTTP handler panic", nil)
				c.AbortWithStatus(http.StatusInternalServerError)
			}
			path := c.FullPath()
			if path == "" {
				path = "(unmatched)"
			}
			log.Log("info", "HTTP request", map[string]interface{}{"method": c.Request.Method, "path": path, "status": c.Writer.Status(), "duration_ms": time.Since(start).Milliseconds(), "request_id": c.GetString("request_id"), "trace_id": c.GetString("trace_id"), "user_id": c.GetString("user_id"), "admin_id": c.GetString("admin_id")})
		}()
		c.Next()
		completed = true
	})
	r.GET("/health", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) })
	r.GET("/ready", func(c *gin.Context) {
		if !a.ready.Load() {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not_ready"})
			return
		}
		if a.check != nil && a.check(c.Request.Context()) != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not_ready"})
			return
		}
		if !a.ready.Load() {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not_ready"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ready"})
	})
	a.server = &http.Server{Addr: cfg.HTTP.Addr, Handler: r, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	return a
}

func RunAPI(ctx context.Context, cfg config.Config, log *logger.Logger) error {
	if err := cfg.Validate("api"); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return nil
	}
	deps, err := openDependencies(ctx, cfg)
	if err != nil {
		return err
	}
	defer deps.Close()
	a := newAPIServer(cfg, log)
	if err := attachAuth(ctx, cfg, deps, a.server.Handler.(*gin.Engine), log); err != nil {
		return err
	}
	a.check = func(ctx context.Context) error { return deps.Check(ctx, cfg.DependencyTimeout) }
	ln, err := net.Listen("tcp", cfg.HTTP.Addr)
	if err != nil {
		return fmt.Errorf("listen API: %w", err)
	}
	return a.serve(ctx, ln, cfg.ShutdownTimeout)
}

func (a *apiServer) serve(ctx context.Context, ln net.Listener, timeout time.Duration) error {
	done := make(chan error, 1)
	a.ready.Store(true)
	go func() { done <- a.server.Serve(ln) }()
	a.log.Log("info", "API started", map[string]interface{}{"addr": ln.Addr().String(), "readiness_scope": "process_and_enabled_dependencies"})
	select {
	case err := <-done:
		a.ready.Store(false)
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve API: %w", err)
	case <-ctx.Done():
	}
	a.ready.Store(false)
	start := time.Now()
	a.log.Log("info", "API stopping", nil)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := a.server.Shutdown(shutdownCtx); err != nil {
		closeErr := a.server.Close()
		<-done
		return errors.Join(fmt.Errorf("shutdown API: %w", err), closeErr)
	}
	err := <-done
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve API: %w", err)
	}
	a.log.Log("info", "API stopped", map[string]interface{}{"duration_ms": time.Since(start).Milliseconds()})
	return nil
}
