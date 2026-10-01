// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// ovsdb-proxy adapts modeled Linux device providers, not SFC policy or lifecycle.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		if _, writeErr := fmt.Fprintln(os.Stderr, err); writeErr != nil {
			panic(errors.Join(err, writeErr))
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 2 && args[0] == "probe" {
		connection, err := net.DialTimeout("unix", args[1], time.Second) // #nosec G704 -- This local health-probe CLI explicitly selects a Unix socket; network requests cannot supply the target.
		if err != nil {
			return failure("OVSDB adapter is not listening", args[1], err)
		}
		return closeConnection(connection)
	}
	if len(args) != 2 || !filepath.IsAbs(args[0]) || !filepath.IsAbs(args[1]) ||
		filepath.Clean(args[0]) == filepath.Clean(args[1]) || filepath.Clean(args[0]) == "/" {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "Invalid OVSDB adapter arguments",
			Hint: "Use ovsdb-proxy PRIVATE_SOCKET_DIRECTORY NATIVE_OVS_DIRECTORY."}
	}
	if err := prepareView(args[0], args[1]); err != nil {
		return err
	}
	listener, err := net.Listen("unix", filepath.Join(args[0], "db.sock"))
	if err != nil {
		return failure("Cannot listen for SFC OVSDB requests", args[0], err)
	}
	return serve(ctx, listener, filepath.Join(args[1], "db.sock"), modeledVF)
}

func prepareView(view, native string) error {
	if err := os.MkdirAll(view, 0755); err != nil { // #nosec G301,G703 -- The service selects the private socket-view directory; OVS clients need traversal and only root can write it.
		return failure("Cannot create private OVS socket view", view, err)
	}
	// Both Antrea and native ovs-ofctl use this path. A pathname symlink follows
	// native socket replacement; a socket-file subPath mount would not.
	link, target := filepath.Join(view, "br-sfc.mgmt"), filepath.Join(native, "br-sfc.mgmt")
	if err := os.Symlink(target, link); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return failure("Cannot expose native OpenFlow socket", link, err)
		}
		existing, err := os.Readlink(link)
		if err != nil {
			return failure("Cannot inspect existing OpenFlow socket link", link, err)
		}
		if existing != target {
			return conflict(link)
		}
	}
	socket := filepath.Join(view, "db.sock")
	info, err := os.Lstat(socket) // #nosec G703 -- The service selects the private view and db.sock is a fixed filename.
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return failure("Cannot inspect adapter socket", socket, err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return conflict(socket)
	}
	connection, err := net.DialTimeout("unix", socket, time.Second) // #nosec G704 -- The fixed db.sock in the service-selected private view is probed locally to check whether it is stale.
	if err == nil {
		return errors.Join(conflict(socket), closeConnection(connection))
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return failure("Cannot determine whether adapter socket is stale", socket, err)
	}
	if err := os.Remove(socket); err != nil { // #nosec G703 -- Only the fixed db.sock in the private view is removed, after checking it is a socket and its connect returns ECONNREFUSED.
		return failure("Cannot remove stale private adapter socket", socket, err)
	}
	return nil
}

func closeConnection(connection net.Conn) error {
	if err := connection.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		return failure("Cannot close OVSDB connection", connection.LocalAddr().String(), err)
	}
	return nil
}

func serve(ctx context.Context, listener net.Listener, upstream string, modeled vfLookup) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var workers sync.WaitGroup
	defer workers.Wait()
	stop := context.AfterFunc(ctx, func() {
		if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			log.Printf("warning: %v", failure("Cannot close OVSDB listener", upstream, err))
		}
	})
	defer stop()
	defer func() {
		cancel()
		if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			log.Printf("warning: %v", failure("Cannot close OVSDB listener", upstream, err))
		}
	}()
	for {
		client, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return failure("Cannot accept SFC OVSDB connection", upstream, err)
		}
		workers.Add(1)
		go func() {
			defer workers.Done()
			if err := connect(ctx, client, upstream, modeled); err != nil && ctx.Err() == nil {
				// One failed session is terminal for its client, recoverable for
				// the listener. Native SFC owns reconnect/reconciliation policy.
				log.Printf("warning: OVSDB session closed: %v", err)
			}
		}()
	}
}

func connect(ctx context.Context, client net.Conn, upstream string, modeled vfLookup) (result error) {
	defer func() { result = errors.Join(result, closeConnection(client)) }()
	dialer := net.Dialer{Timeout: 5 * time.Second}
	server, err := dialer.DialContext(ctx, "unix", upstream)
	if err != nil {
		return failure("Cannot connect to native OVSDB", upstream, err)
	}
	defer func() { result = errors.Join(result, closeConnection(server)) }()
	return relay(ctx, client, server, modeled)
}

func relay(ctx context.Context, client, server net.Conn, modeled vfLookup) error {
	results := make(chan error, 2)
	go func() {
		_, err := io.Copy(client, server) // Native replies and monitors are opaque.
		if err != nil {
			err = failure("Cannot forward native OVSDB response", "SFC", err)
		}
		results <- err
	}()
	go func() { results <- requests(client, server, modeled) }()
	var first error
	pending := 1
	select {
	case first = <-results:
	case <-ctx.Done():
		first = ctx.Err()
		pending = 2
	}
	closeErr := errors.Join(closeConnection(client), closeConnection(server))
	for range pending {
		if second := <-results; second != nil && !errors.Is(second, net.ErrClosed) {
			first = errors.Join(first, second)
		}
	}
	return errors.Join(first, closeErr)
}

func requests(source io.Reader, destination io.Writer, modeled vfLookup) error {
	decoder := json.NewDecoder(source)
	for {
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return protocolError(err)
		}
		message, err := rewrite(raw, modeled)
		if err != nil {
			return err
		}
		if _, err := io.Copy(destination, bytes.NewReader(message)); err != nil {
			return failure("Cannot forward SFC OVSDB request", "native OVSDB", err)
		}
	}
}
