package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"ordersys/internal/config"
	"ordersys/internal/platform/migrate"
	mysqlplatform "ordersys/internal/platform/mysql"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout)) }
func run(args []string, out io.Writer) int {
	flags := flag.NewFlagSet("migrate", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("config", "", "configuration file")
	dir := flags.String("dir", "migrations", "migration directory")
	timeout := flags.Duration("timeout", 2*time.Minute, "whole command timeout")
	if flags.Parse(args) != nil || flags.NArg() != 1 || *timeout <= 0 {
		fmt.Fprintln(out, "usage: migrate [-config file] [-dir directory] [-timeout 2m] up|down|status|version")
		return 1
	}
	command := flags.Arg(0)
	if command != "up" && command != "down" && command != "status" && command != "version" {
		fmt.Fprintln(out, "unsupported migration command")
		return 1
	}
	cfg, err := config.Load(*path, "worker")
	if err != nil || !cfg.MySQL.Enabled {
		fmt.Fprintln(out, "migration requires valid enabled mysql configuration")
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	db, err := mysqlplatform.Open(ctx, cfg.MySQL)
	if err != nil {
		fmt.Fprintln(out, err)
		return 1
	}
	defer db.Close()
	if err = migrate.Run(ctx, db.DB, *dir, command, out); err != nil {
		fmt.Fprintln(out, err)
		return 1
	}
	return 0
}
