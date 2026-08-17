package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	httppprof "net/http/pprof"
	"os"
	"strings"
)

const pprofAddressEnvironment = "VM_PPROF_ADDR"

type profilerServer struct {
	listener net.Listener
	server   *http.Server
}

func startProfilerFromEnvironment(args []string, stderr io.Writer) (*profilerServer, error) {
	address := strings.TrimSpace(os.Getenv(pprofAddressEnvironment))
	if address == "" || isInternalCommand(args) {
		return nil, nil
	}
	return startProfiler(address, stderr)
}

func startProfiler(address string, stderr io.Writer) (*profilerServer, error) {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	tcpAddress, ok := listener.Addr().(*net.TCPAddr)
	if !ok || !tcpAddress.IP.IsLoopback() {
		_ = listener.Close()
		return nil, fmt.Errorf("address %q must resolve to a loopback interface", address)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", httppprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", httppprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", httppprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", httppprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", httppprof.Trace)
	server := &http.Server{Handler: mux}
	profiler := &profilerServer{listener: listener, server: server}
	fmt.Fprintf(stderr, "vm: pprof listening on http://%s/debug/pprof/\n", listener.Addr())
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(stderr, "vm: pprof server: %v\n", err)
		}
	}()
	return profiler, nil
}

func (p *profilerServer) Close() error {
	return p.server.Close()
}

func isInternalCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	return args[0] == "_vsock-connect" || args[0] == "_tap-open" || args[0] == "_network-anchor"
}
