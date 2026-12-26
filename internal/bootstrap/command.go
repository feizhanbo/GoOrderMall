package bootstrap

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/gin-gonic/gin"
	"ordersys/internal/config"
	"ordersys/internal/platform/logger"
)

// Main owns process signals; application runners accept a caller-owned context.
func Main(service string, args []string, out io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return command(ctx, service, args, out)
}

func command(ctx context.Context, service string, args []string, out io.Writer) int {
	flags := flag.NewFlagSet(service, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("config", "", "optional YAML configuration file")
	log := logger.New(out, "info", service)
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintf(out, "Usage: ordersys-%s [-config path.yaml]\n", service)
			return 0
		}
		log.Log("error", "invalid command arguments", nil)
		return 1
	}
	if flags.NArg() != 0 {
		log.Log("error", "unexpected positional arguments", nil)
		return 1
	}
	cfg, err := config.Load(*path, service)
	if err != nil {
		log.Log("error", "configuration failed", map[string]interface{}{"error": err.Error()})
		return 1
	}
	log = logger.New(out, cfg.Log.Level, service)
	// Set once, before constructing any engine; no global Gin default logger.
	gin.SetMode(gin.ReleaseMode)
	if service == "api" {
		err = RunAPI(ctx, cfg, log)
	} else {
		err = RunWorker(ctx, cfg, log)
	}
	if err != nil {
		log.Log("error", "service failed", map[string]interface{}{"error": err.Error()})
		return 1
	}
	return 0
}
