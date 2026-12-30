package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// notifyRunContext cancels on Ctrl+C, termination and a closed terminal (SIGHUP),
// so work in progress can stop its child processes and restore what it replaced.
// SIGPIPE is caught so writing to a terminal or pipe that is gone returns an
// error instead of killing macup mid-transaction. It is caught, not ignored, so
// child processes keep the default behaviour.
func notifyRunContext(parent context.Context) (context.Context, context.CancelFunc) {
	sigs := []os.Signal{syscall.SIGINT, syscall.SIGTERM}
	// Under nohup SIGHUP arrives ignored; leave it that way.
	if !signal.Ignored(syscall.SIGHUP) {
		sigs = append(sigs, syscall.SIGHUP)
	}
	brokenPipe := make(chan os.Signal, 1)
	signal.Notify(brokenPipe, syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(parent, sigs...)
	return ctx, func() {
		stop()
		signal.Stop(brokenPipe)
	}
}
