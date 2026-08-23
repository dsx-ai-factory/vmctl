// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	registryserver "github.com/google/go-containerregistry/pkg/registry"
)

func TestAuthenticatedRegistry(t *testing.T) {
	server := httptest.NewServer(authenticatedRegistry(registryserver.New(), "builder", "test-password"))
	t.Cleanup(server.Close)

	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/v2/", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if closeErr := response.Body.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d, want %d", response.StatusCode, http.StatusUnauthorized)
	}
	if response.Header.Get("WWW-Authenticate") == "" {
		t.Fatal("anonymous response omitted an authentication challenge")
	}

	request, err = http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/v2/", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.SetBasicAuth("builder", "test-password")
	response, err = server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if closeErr := response.Body.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("authenticated status = %d, want %d", response.StatusCode, http.StatusOK)
	}
}
