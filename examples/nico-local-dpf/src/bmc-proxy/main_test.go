// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestDPFProvisioningSelection(t *testing.T) {
	t.Parallel()
	valid := `{"Targets":["/redfish/v1/UpdateService/FirmwareInventory/DPU_OS"],"TransferProtocol":"HTTP","ImageURI":"192.168.50.250:32662/bfb/??nico.bfb,bfcfg/node/bf.cfg?/bfb-to-install"}`
	want := dpfSelection{
		bfbURL:    "http://192.168.50.250:32662/bfb/nico.bfb",
		configURL: "http://192.168.50.250:32662/bfb/bfcfg/node/bf.cfg",
	}
	got, selected, err := dpfProvisioningSelection([]byte(valid))
	if err != nil {
		t.Fatalf("dpfProvisioningSelection() error = %v", err)
	}
	if !selected || got != want {
		t.Fatalf("dpfProvisioningSelection() = %#v, %t; want %#v, true", got, selected, want)
	}
}

func TestDPFProvisioningSelectionIgnoresOtherFirmware(t *testing.T) {
	t.Parallel()
	body := `{"Targets":["/redfish/v1/UpdateService/FirmwareInventory/BMC"],"TransferProtocol":"HTTPS","ImageURI":"example.test/fw"}`
	got, selected, err := dpfProvisioningSelection([]byte(body))
	if err != nil {
		t.Fatalf("dpfProvisioningSelection() error = %v", err)
	}
	if selected || got != (dpfSelection{}) {
		t.Fatalf("dpfProvisioningSelection() = %#v, %t; want empty, false", got, selected)
	}
}

func TestDPFProvisioningSelectionRejectsInvalidRequests(t *testing.T) {
	t.Parallel()
	tests := []string{
		`{}`,
		`{"Targets":["/redfish/v1/UpdateService/FirmwareInventory/DPU_OS"],"TransferProtocol":"HTTPS","ImageURI":"192.168.50.250:32662/bfb/??nico.bfb,bfcfg/node/bf.cfg?/bfb-to-install"}`,
		`{"Targets":["/redfish/v1/UpdateService/FirmwareInventory/DPU_OS"],"TransferProtocol":"HTTP","ImageURI":"evil.test/bfb/??nico.bfb,bfcfg/node/bf.cfg?/bfb-to-install"}`,
		`{"Targets":["/redfish/v1/UpdateService/FirmwareInventory/DPU_OS"],"TransferProtocol":"HTTP","ImageURI":"192.168.50.250:32662/bfb/??nico.bfb,bfcfg/../bf.cfg?/bfb-to-install"}`,
		`{"Targets":["/redfish/v1/UpdateService/FirmwareInventory/DPU_OS","/redfish/v1/UpdateService/FirmwareInventory/BMC"],"TransferProtocol":"HTTP","ImageURI":"192.168.50.250:32662/bfb/??nico.bfb,bfcfg/node/bf.cfg?/bfb-to-install"}`,
	}
	for index, body := range tests {
		body := body
		t.Run(fmt.Sprintf("case-%d", index), func(t *testing.T) {
			t.Parallel()
			if got, selected, err := dpfProvisioningSelection([]byte(body)); err == nil && selected {
				t.Fatalf("dpfProvisioningSelection() = %#v, true, nil; want rejection", got)
			}
		})
	}
}

func TestProvisioningMediaCarriesBFBAndExactBFCfg(t *testing.T) {
	t.Parallel()
	config := []byte(strings.Join([]string{
		dpfConfigHeader, "network:", "  config: disabled", "EOF",
		dpfUserdataHeader, "#cloud-config", "write_files: []", "EOF", "",
	}, "\n"))
	payload, err := buildProvisioningMedia("http://192.168.50.250:32662/bfb/nico.bfb", config)
	if err != nil {
		t.Fatal(err)
	}
	if len(payload)%512 != 0 {
		t.Fatalf("media size = %d, want whole sectors", len(payload))
	}
	wantPrefix := []byte(provisioningMagic + "\nBFB-URL: http://192.168.50.250:32662/bfb/nico.bfb\n\n")
	if !bytes.HasPrefix(payload, append(wantPrefix, config...)) {
		t.Fatal("provisioning medium did not preserve its BFB URL and bf.cfg")
	}

	store := &mediaStore{payloads: make(map[string][]byte)}
	path := store.put(payload)
	request := httptest.NewRequest(http.MethodGet, path, nil)
	response := httptest.NewRecorder()
	store.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), payload) {
		t.Fatalf("served medium status = %d, body length = %d", response.Code, response.Body.Len())
	}
}

func TestCompletedInstallTaskMatchesDPFTaskContract(t *testing.T) {
	t.Parallel()
	task := completedInstallTask()
	if task["@odata.id"] != installTaskPath || task["Id"] != "nico-dpf-install" ||
		task["TaskState"] != "Completed" || task["TaskStatus"] != "OK" ||
		task["PercentComplete"] != 100 {
		t.Fatalf("completed task = %#v", task)
	}
}

func TestDPFSimpleUpdateCommitsMediaAndSelectsInstallerBeforeReset(t *testing.T) {
	t.Parallel()
	config := []byte(strings.Join([]string{
		dpfConfigHeader, "network:", "  config: disabled", "EOF",
		dpfUserdataHeader, "#cloud-config", "write_files: []", "EOF", "",
	}, "\n"))
	store := &mediaStore{payloads: make(map[string][]byte)}
	var operations []string
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		operations = append(operations, request.Method+" "+request.URL.Path)
		status := http.StatusNoContent
		body := []byte(nil)
		switch {
		case request.Method == http.MethodGet && request.URL.Host == dpfBFBRegistry:
			status, body = http.StatusOK, config
		case request.Method == http.MethodPost && request.URL.Path == configMediaInsertPath:
			var insert struct {
				Image string `json:"Image"`
			}
			if err := json.NewDecoder(request.Body).Decode(&insert); err != nil {
				t.Fatal(err)
			}
			mediaRequest := httptest.NewRequest(http.MethodGet, insert.Image, nil)
			mediaResponse := httptest.NewRecorder()
			store.ServeHTTP(mediaResponse, mediaRequest)
			if mediaResponse.Code != http.StatusOK || !bytes.Contains(mediaResponse.Body.Bytes(), config) {
				t.Fatal("ConfigCd did not resolve to the generated DPF provisioning medium")
			}
		case request.Method == http.MethodPatch && request.URL.Path == systemPath:
			var selection struct {
				Boot map[string]string `json:"Boot"`
			}
			if err := json.NewDecoder(request.Body).Decode(&selection); err != nil {
				t.Fatal(err)
			}
			if len(selection.Boot) != 2 || selection.Boot["BootSourceOverrideEnabled"] != "Once" || selection.Boot["BootSourceOverrideTarget"] != "Pxe" {
				t.Fatalf("installer selection = %#v; want one-shot PXE without changing persistent boot order", selection.Boot)
			}
		case request.Method == http.MethodPost && request.URL.Path == systemResetPath:
		case request.Method == http.MethodPost && request.URL.Path == simpleUpdatePath:
			t.Fatal("exact DPF SimpleUpdate reached the virtual BMC firmware callback")
		default:
			t.Fatalf("unexpected upstream request: %s %s", request.Method, request.URL)
		}
		return &http.Response{
			StatusCode: status,
			Status:     fmt.Sprintf("%d test", status),
			Header:     make(http.Header),
			Body:       io.NopCloser(bytes.NewReader(body)),
		}, nil
	})
	p := &proxy{
		instance: instance{mediaAddress: "192.168.50.250:18543"},
		client:   &http.Client{Transport: transport},
		resolve:  func(_, _ string) (string, error) { return "10.0.0.1", nil },
		media:    store,
	}
	body := `{"Targets":["/redfish/v1/UpdateService/FirmwareInventory/DPU_OS"],"TransferProtocol":"HTTP","ImageURI":"192.168.50.250:32662/bfb/??nico.bfb,bfcfg/node/bf.cfg?/bfb-to-install"}`
	request := httptest.NewRequest(http.MethodPost, simpleUpdatePath, strings.NewReader(body))
	response := httptest.NewRecorder()
	if err := p.serveHTTP(response, request); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusAccepted || response.Header().Get("Location") != installTaskPath {
		t.Fatalf("SimpleUpdate response = %d, Location %q", response.Code, response.Header().Get("Location"))
	}
	want := []string{
		"GET /bfb/bfcfg/node/bf.cfg",
		"POST " + configMediaInsertPath,
		"PATCH " + systemPath,
		"POST " + systemResetPath,
	}
	if fmt.Sprint(operations) != fmt.Sprint(want) {
		t.Fatalf("upstream operations = %v, want %v", operations, want)
	}

	taskRequest := httptest.NewRequest(http.MethodGet, installTaskPath, nil)
	taskResponse := httptest.NewRecorder()
	if err := p.serveHTTP(taskResponse, taskRequest); err != nil {
		t.Fatal(err)
	}
	if taskResponse.Code != http.StatusOK || !strings.Contains(taskResponse.Body.String(), `"TaskState":"Completed"`) {
		t.Fatalf("task response = %d %s", taskResponse.Code, taskResponse.Body.String())
	}
}

func TestSafeRelativePath(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"nico.bfb", "bfcfg/node-1/bf.cfg", "a_B-C.1/d"} {
		if !safeRelativePath(path) {
			t.Errorf("safeRelativePath(%q) = false, want true", path)
		}
	}
	for _, path := range []string{"", "/absolute", "a//b", "a/../b", "a?b", "påth"} {
		if safeRelativePath(path) {
			t.Errorf("safeRelativePath(%q) = true, want false", path)
		}
	}
}

func TestDPFSimpleUpdateDoesNotResetWhenInstallerSelectionFails(t *testing.T) {
	t.Parallel()
	config := dpfConfigHeader + "\nnetwork: {}\nEOF\n" + dpfUserdataHeader + "\n#cloud-config\nEOF\n"
	var operations []string
	p := &proxy{
		instance: instance{mediaAddress: "192.168.50.250:18544"},
		resolve:  func(_, _ string) (string, error) { return "10.0.0.2", nil },
		media:    &mediaStore{payloads: make(map[string][]byte)},
		client: &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
			operations = append(operations, request.Method+" "+request.URL.Path)
			status, body := http.StatusNoContent, ""
			switch {
			case request.Method == http.MethodGet && request.URL.Host == dpfBFBRegistry:
				status, body = http.StatusOK, config
			case request.Method == http.MethodPost && request.URL.Path == configMediaInsertPath:
			case request.Method == http.MethodPatch && request.URL.Path == systemPath:
				status = http.StatusServiceUnavailable
			default:
				t.Fatalf("unexpected request after failed boot selection: %s %s", request.Method, request.URL)
			}
			return &http.Response{
				StatusCode: status, Status: fmt.Sprintf("%d test", status),
				Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)),
			}, nil
		})},
	}
	body := `{"Targets":["/redfish/v1/UpdateService/FirmwareInventory/DPU_OS"],"TransferProtocol":"HTTP","ImageURI":"192.168.50.250:32662/bfb/??nico.bfb,bfcfg/node/bf.cfg?/bfb-to-install"}`
	request := httptest.NewRequest(http.MethodPost, simpleUpdatePath, strings.NewReader(body))
	err := p.serveHTTP(httptest.NewRecorder(), request)
	if err == nil || err.Error() != "select DPU firmware installer: virtual BMC returned 503 test" {
		t.Fatalf("failed selection error = %v", err)
	}
	if p.installTaskCompleted() || len(operations) != 3 {
		t.Fatalf("failed boot selection marked task complete or continued: %v", operations)
	}
}
