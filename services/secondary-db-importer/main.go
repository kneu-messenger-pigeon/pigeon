//go:build !test

package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT)
	code := handleExitError(os.Stderr, runApp(ctx, os.Stdout))
	stop()
	os.Exit(code)
}
