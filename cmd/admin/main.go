package main

import (
	"context"
	"fmt"
	"golang.org/x/term"
	"ordersys/internal/bootstrap"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	code := bootstrap.AdminCommand(ctx, os.Args[1:], os.Stdout, func(prompt string) (string, error) {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			return "", fmt.Errorf("terminal required")
		}
		fmt.Fprint(os.Stderr, prompt)
		b, e := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if e != nil {
			return "", e
		}
		defer func() {
			for i := range b {
				b[i] = 0
			}
		}()
		return string(b), nil
	})
	os.Exit(code)
}
