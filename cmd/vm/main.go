package main

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/awrenn/vm/internal/cli"
)

func main() {
	profiler, err := startProfilerFromEnvironment(os.Args[1:], os.Stderr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "vm: start pprof server: %v\n", err)
		os.Exit(2)
	}

	code := cli.ExitCode()
	if profiler != nil {
		fmt.Fprintf(os.Stderr, "vm: command completed with exit status %d; blocking to allow pprof connection; send SIGINT or SIGTERM to exit\n", code)
		signals := make(chan os.Signal, 1)
		signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
		<-signals
		signal.Stop(signals)
		_ = profiler.Close()
	}
	os.Exit(code)
}
