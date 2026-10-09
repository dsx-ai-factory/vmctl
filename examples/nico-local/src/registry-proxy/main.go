// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// registry-proxy gives DPF's OCI client a TLS endpoint for the example's local
// plain-HTTP registry. It has no NICo- or firmware-specific behavior.
package main

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"time"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Printf("registry-proxy: %v", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) != 4 {
		return errors.New("usage: registry-proxy LISTEN_ADDRESS UPSTREAM_URL CERT KEY")
	}
	upstream, err := url.Parse(args[1])
	if err != nil {
		return fmt.Errorf("parse upstream registry URL: %w", err)
	}
	if upstream.Scheme != "http" || upstream.Host == "" || upstream.User != nil || upstream.Path != "" {
		return errors.New("upstream registry must be a plain-HTTP origin without credentials or a path")
	}
	proxy := httputil.NewSingleHostReverseProxy(upstream) // #nosec G704 -- The service operator selects and validates the upstream origin at startup; HTTP clients cannot change it.
	proxy.ErrorHandler = func(response http.ResponseWriter, request *http.Request, proxyErr error) {
		log.Printf("registry-proxy request failed: %v", proxyErr)
		http.Error(response, "registry request failed", http.StatusBadGateway)
	}
	server := &http.Server{
		Addr:              args[0],
		Handler:           proxy,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       130 * time.Second,
		WriteTimeout:      130 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	if err := server.ListenAndServeTLS(args[2], args[3]); !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve registry TLS endpoint: %w", err)
	}
	return nil
}
