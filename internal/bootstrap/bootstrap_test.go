package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"ordersys/internal/config"
	"ordersys/internal/platform/logger"
)

func TestMain(m *testing.M) { gin.SetMode(gin.ReleaseMode); os.Exit(m.Run()) }
func testConfig() config.Config {
	c := config.Config{Env: "test", ShutdownTimeout: time.Second}
	c.HTTP.Addr = "127.0.0.1:8080"
	c.Log.Level = "info"
	return c
}
func quietLog() *logger.Logger { return logger.New(io.Discard, "info", "api") }

func TestProbesAndRecovery(t *testing.T) {
	var logs bytes.Buffer
	a := newAPIServer(testConfig(), logger.New(&logs, "info", "api"))
	r := a.server.Handler.(*gin.Engine)
	r.GET("/panic", func(c *gin.Context) { panic("private panic payload") })
	r.GET("/panic-nil", func(c *gin.Context) { panic(nil) })
	for _, tt := range []struct {
		path   string
		ready  bool
		code   int
		status string
	}{
		{"/health", false, 200, "ok"}, {"/ready", false, 503, "not_ready"},
		{"/ready", true, 200, "ready"}, {"/ready", false, 503, "not_ready"},
		{"/missing/private", true, 404, ""}, {"/panic", true, 500, ""}, {"/panic-nil", true, 500, ""},
	} {
		a.ready.Store(tt.ready)
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", tt.path+"?token=private-query", nil)
		req.Header.Set("Authorization", "Bearer private-token")
		r.ServeHTTP(w, req)
		if w.Code != tt.code {
			t.Fatalf("%s got %d", tt.path, w.Code)
		}
		if tt.status != "" {
			var body map[string]string
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body["status"] != tt.status {
				t.Fatal(w.Body.String())
			}
		}
	}
	if strings.Contains(logs.String(), "private") {
		t.Fatal("HTTP logging leaked private request/panic data")
	}
}

func receive(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("runner did not stop")
		return nil
	}
}

func TestGracefulDrainAndForcedShutdown(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(map[bool]string{false: "drain", true: "deadline"}[force], func(t *testing.T) {
			a := newAPIServer(testConfig(), quietLog())
			entered := make(chan struct{})
			release := make(chan struct{})
			handlerDone := make(chan struct{})
			a.server.Handler.(*gin.Engine).GET("/slow", func(c *gin.Context) { defer close(handlerDone); close(entered); <-release; c.String(200, "finished") })
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			addr := ln.Addr().String()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			result := make(chan error, 1)
			timeout := time.Second
			if force {
				timeout = 50 * time.Millisecond
			}
			go func() { result <- a.serve(ctx, ln, timeout) }()
			clientResult := make(chan error, 1)
			go func() {
				client := http.Client{Timeout: 2 * time.Second}
				resp, err := client.Get("http://" + addr + "/slow")
				if err == nil {
					defer resp.Body.Close()
					b, e := io.ReadAll(resp.Body)
					err = e
					if !force && (resp.StatusCode != 200 || string(b) != "finished") {
						err = errors.New("drained response lost")
					}
				}
				clientResult <- err
			}()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("request never entered")
			}
			cancel()
			// Wait on lifecycle state, not a guessed sleep duration.
			limit := time.After(time.Second)
			for a.ready.Load() {
				select {
				case <-limit:
					t.Fatal("readiness not withdrawn")
				default:
					time.Sleep(time.Millisecond)
				}
			}
			if !force {
				select {
				case err := <-result:
					t.Fatalf("returned before request drained: %v", err)
				default:
				}
				close(release)
			}
			err = receive(t, result)
			if force {
				close(release)
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("expected shutdown deadline, got %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if err := receive(t, clientResult); !force && err != nil {
				t.Fatal(err)
			}
			select {
			case <-handlerDone:
			case <-time.After(time.Second):
				t.Fatal("handler leaked")
			}
			rebound, err := net.Listen("tcp", addr)
			if err != nil {
				t.Fatalf("port not released: %v", err)
			}
			rebound.Close()
		})
	}
}

func TestBindFailureAndCanceledStart(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cfg := testConfig()
	cfg.HTTP.Addr = ln.Addr().String()
	if err := RunAPI(context.Background(), cfg, quietLog()); err == nil {
		t.Fatal("occupied port accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := RunAPI(ctx, cfg, quietLog()); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var logs bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- RunWorker(ctx, testConfig(), logger.New(&logs, "info", "worker")) }()
	select {
	case err := <-done:
		t.Fatalf("worker exited without cancellation: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	cancel()
	if err := receive(t, done); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "no business tasks registered") || !strings.Contains(logs.String(), "Worker stopped") {
		t.Fatal(logs.String())
	}
}

func TestCommandExitCodes(t *testing.T) {
	for _, key := range []string{"ORDERSYS_ENV", "ORDERSYS_LOG_LEVEL", "ORDERSYS_SHUTDOWN_TIMEOUT", "ORDERSYS_HTTP_ADDR"} {
		t.Setenv(key, map[string]string{"ORDERSYS_ENV": "test", "ORDERSYS_LOG_LEVEL": "info", "ORDERSYS_SHUTDOWN_TIMEOUT": "1s", "ORDERSYS_HTTP_ADDR": "127.0.0.1:8080"}[key])
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tt := range []struct {
		args []string
		code int
	}{{nil, 0}, {[]string{"-h"}, 0}, {[]string{"-bad"}, 1}, {[]string{"extra"}, 1}, {[]string{"-config", "missing-file.yaml"}, 1}} {
		var out bytes.Buffer
		if code := command(ctx, "worker", tt.args, &out); code != tt.code {
			t.Fatalf("args %v: code %d, logs %s", tt.args, code, out.String())
		}
	}
	t.Setenv("ORDERSYS_LOG_LEVEL", "")
	if code := command(ctx, "worker", nil, io.Discard); code != 1 {
		t.Fatal("empty level did not fail startup")
	}
}
