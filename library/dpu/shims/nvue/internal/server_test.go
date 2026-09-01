// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvue

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestShutdownContextOutlivesCanceledServiceContext(t *testing.T) {
	type contextKey struct{}
	serviceContext, cancelService := context.WithCancel(
		context.WithValue(t.Context(), contextKey{}, "service-value"),
	)
	cancelService()

	shutdownContext, cancelShutdown := newShutdownContext(serviceContext)
	defer cancelShutdown()
	if err := shutdownContext.Err(); err != nil {
		t.Fatalf("shutdown context inherited service cancellation: %v", err)
	}
	if value := shutdownContext.Value(contextKey{}); value != "service-value" {
		t.Fatalf("shutdown context value = %v", value)
	}
	deadline, present := shutdownContext.Deadline()
	if !present || time.Until(deadline) <= 0 || time.Until(deadline) > 10*time.Second {
		t.Fatalf("shutdown context deadline = %v, present = %t", deadline, present)
	}
}

func TestReadyFilesCoverServiceAndVMProbeLifecycles(t *testing.T) {
	directory := t.TempDir()
	paths := []string{filepath.Join(directory, "shim-ready"), filepath.Join(directory, "vm-ready")}
	if err := writeReadyFiles(paths); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("ready file %s: %v", path, err)
		}
	}
	if err := removeReadyFiles(paths); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("ready file %s still exists: %v", path, err)
		}
	}
}

func TestNVUERevisionWorkflowPersistsAndAppliesRealAgentIntent(t *testing.T) {
	config := testConfig(t)
	dataplane := &fakeDataplane{}
	service := &Service{
		Config: config, Store: NewStore(filepath.Join(t.TempDir(), "state.json")),
		Dataplane: dataplane,
		Logger:    log.New(io.Discard, "", 0),
	}
	created := request(t, service, http.MethodPost, "/nvue_v1/revision", nil, basicAuthorization(config))
	if created.Code != http.StatusOK || created.Body.String() != "{\"1\":{}}\n" {
		t.Fatalf("create revision response: %d %s", created.Code, created.Body.String())
	}
	payload := []byte(`{"bridge":{"domain":{"br_default":{"vlan":{"101":{"vni":{"5001":{}}}}}}},"interface":{"pf0hpf_if":{"bridge":{"domain":{"br_default":{"access":101}}}}}}`)
	patched := request(t, service, http.MethodPatch, "/nvue_v1/?rev=1", payload, basicAuthorization(config))
	if patched.Code != http.StatusOK {
		t.Fatalf("patch revision response: %d %s", patched.Code, patched.Body.String())
	}
	applied := request(t, service, http.MethodPatch, "/nvue_v1/revision/1", nil, basicAuthorization(config))
	if applied.Code != http.StatusOK || applied.Body.String() != "{\"state\":\"applied\"}\n" {
		t.Fatalf("apply revision response: %d %s", applied.Code, applied.Body.String())
	}
	if dataplane.projection == nil || dataplane.projection.VLAN != 101 || dataplane.projection.VNI != 5001 {
		t.Fatalf("dataplane did not receive revision: %+v", dataplane)
	}
	current := request(t, service, http.MethodGet, revisionPath, nil, basicAuthorization(config))
	if current.Code != http.StatusOK || current.Body.String() != "{\"state\":\"applied\"}\n" {
		t.Fatalf("applied revision response: %d %s", current.Code, current.Body.String())
	}
	projection, present, err := service.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !present || projection == nil || projection.VLAN != 101 || projection.VNI != 5001 {
		t.Fatalf("applied projection was not persisted: %+v present=%t", projection, present)
	}
}

func TestNVUERejectsMissingCredentials(t *testing.T) {
	config := testConfig(t)
	service := &Service{
		Config: config, Store: NewStore(filepath.Join(t.TempDir(), "state.json")),
		Dataplane: &fakeDataplane{},
		Logger:    log.New(io.Discard, "", 0),
	}
	response := request(t, service, http.MethodGet, "/nvue_v1/system", nil, "")
	if response.Code != http.StatusUnauthorized || response.Body.String() != "{\"error\":\"authentication required\"}\n" {
		t.Fatalf("unauthorized response: %d %s", response.Code, response.Body.String())
	}
}

func TestNVUEReportsSimulatedFabricPeersEstablished(t *testing.T) {
	config := testConfig(t)
	service := &Service{
		Config: config, Store: NewStore(filepath.Join(t.TempDir(), "state.json")),
		Dataplane: &fakeDataplane{},
		Logger:    log.New(io.Discard, "", 0),
	}
	for _, target := range []string{
		"/nvue_v1/vrf/default/router/bgp/neighbor",
		"/nvue_v1/vrf/default/router/bgp/neighbor?include=%2F*%2Fstate",
	} {
		t.Run(target, func(t *testing.T) {
			response := request(t, service, http.MethodGet, target, nil, basicAuthorization(config))
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
			}
			var peers map[string]struct {
				State string `json:"state"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &peers); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"p0_if", "p1_if"} {
				if peers[name].State != "established" {
					t.Fatalf("%s state = %q, want established", name, peers[name].State)
				}
			}
		})
	}
}

func TestNVUEApplyWithdrawsWhenRealAgentSendsEmptyIntent(t *testing.T) {
	config := testConfig(t)
	dataplane := &fakeDataplane{}
	service := &Service{
		Config: config, Store: NewStore(filepath.Join(t.TempDir(), "state.json")),
		Dataplane: dataplane,
		Logger:    log.New(io.Discard, "", 0),
	}
	created := request(t, service, http.MethodPost, "/nvue_v1/revision", nil, basicAuthorization(config))
	if created.Code != http.StatusOK {
		t.Fatalf("create revision response: %d %s", created.Code, created.Body.String())
	}
	patched := request(t, service, http.MethodPatch, "/nvue_v1/?rev=1", []byte(`{}`), basicAuthorization(config))
	if patched.Code != http.StatusOK {
		t.Fatalf("patch revision response: %d %s", patched.Code, patched.Body.String())
	}
	applied := request(t, service, http.MethodPatch, "/nvue_v1/revision/1", nil, basicAuthorization(config))
	if applied.Code != http.StatusOK {
		t.Fatalf("apply revision response: %d %s", applied.Code, applied.Body.String())
	}
	if dataplane.called != 1 || dataplane.projection != nil {
		t.Fatalf("released DPU applied agent intent: %+v", dataplane)
	}
	projection, present, err := service.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !present || projection != nil {
		t.Fatalf("released DPU projection was not retained: %+v present=%t", projection, present)
	}
}

func request(t *testing.T, service *Service, method, target string, body []byte, authorization string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	response := httptest.NewRecorder()
	service.Handler().ServeHTTP(response, req)
	return response
}

func basicAuthorization(config Config) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(config.NVUEUsername+":"+config.NVUEPassword))
}

func testConfig(t *testing.T) Config {
	t.Helper()
	config, err := ConfigFromEnvironment(func(name string) string { return validEnvironment()[name] })
	if err != nil {
		t.Fatal(err)
	}
	return config
}

type fakeDataplane struct {
	projection *Projection
	called     int
	err        error
}

func (d *fakeDataplane) Apply(_ context.Context, projection *Projection) error {
	d.projection = projection
	d.called++
	return d.err
}
