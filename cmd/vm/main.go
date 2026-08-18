package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/awrenn/vm/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	profiler, err := startProfilerFromEnvironment(os.Args[1:], os.Stderr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "vm: start pprof server: %v\n", err)
		os.Exit(2)
	}

	code := cli.ExitCode(ctx)
	if profiler != nil {
		fmt.Fprintf(os.Stderr, "vm: command completed with exit status %d; blocking to allow pprof connection; send SIGINT or SIGTERM to exit\n", code)
		<-ctx.Done()
		_ = profiler.Close()
	}
	os.Exit(code)
}
