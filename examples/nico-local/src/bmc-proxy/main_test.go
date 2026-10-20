// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/installermedia"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func TestInstanceRangeDiagnostic(t *testing.T) {
	_, err := instanceFor("256")
	want := `invalid Redfish instance "256": expected an integer from 1 through 255`
	if err == nil || err.Error() != want {
		t.Fatalf("instance diagnostic = %v, want %q", err, want)
	}
}

func TestInstanceInventory(t *testing.T) {
	for _, number := range []int{1, 8, 9, 71, 72, 255} {
		got, err := instanceFor(fmt.Sprint(number))
		if err != nil {
			t.Fatal(err)
		}
		want := instance{
			listenAddress: ":443",
			mediaAddress:  "127.0.0.1:18543",
			pfMAC:         fmt.Sprintf("02:00:00:%02x:00:02", number),
			dpuMAC:        fmt.Sprintf("02:00:00:%02x:00:03", number),
		}
		if got != want {
			t.Fatalf("instance %d: got %+v, want %+v", number, got, want)
		}
	}
	for _, invalid := range []string{"", "0", "256", "-1", "01", "one"} {
		if _, err := instanceFor(invalid); err == nil {
			t.Fatalf("accepted instance %q", invalid)
		}
	}
}

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestDPFProvisioningSelection(t *testing.T) {
	t.Parallel()
	valid := `{"Targets":["/redfish/v1/UpdateService/FirmwareInventory/DPU_OS"],"TransferProtocol":"HTTP","ImageURI":"192.168.50.250:30085/bfb/??nico.bfb,bfcfg/node/bf.cfg?/bfb-to-install"}`
	want := dpfSelection{
		bfbURL:    "http://192.168.50.250:30085/bfb/nico.bfb",
		configURL: "http://192.168.50.250:30085/bfb/bfcfg/node/bf.cfg",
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
		`{"Targets":["/redfish/v1/UpdateService/FirmwareInventory/DPU_OS"],"TransferProtocol":"HTTPS","ImageURI":"192.168.50.250:30085/bfb/??nico.bfb,bfcfg/node/bf.cfg?/bfb-to-install"}`,
		`{"Targets":["/redfish/v1/UpdateService/FirmwareInventory/DPU_OS"],"TransferProtocol":"HTTP","ImageURI":"evil.test/bfb/??nico.bfb,bfcfg/node/bf.cfg?/bfb-to-install"}`,
		`{"Targets":["/redfish/v1/UpdateService/FirmwareInventory/DPU_OS"],"TransferProtocol":"HTTP","ImageURI":"192.168.50.250:30085/bfb/??nico.bfb,bfcfg/../bf.cfg?/bfb-to-install"}`,
		`{"Targets":["/redfish/v1/UpdateService/FirmwareInventory/DPU_OS","/redfish/v1/UpdateService/FirmwareInventory/BMC"],"TransferProtocol":"HTTP","ImageURI":"192.168.50.250:30085/bfb/??nico.bfb,bfcfg/node/bf.cfg?/bfb-to-install"}`,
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

func TestCompletedInstallTaskMatchesDPFTaskContract(t *testing.T) {
	t.Parallel()
	task := installTask(installermedia.Status{Phase: "booted"})
	if task["@odata.id"] != installTaskPath || task["Id"] != "nico-dpf-install" ||
		task["TaskState"] != "Completed" || task["TaskStatus"] != "OK" ||
		task["PercentComplete"] != 100 {
		t.Fatalf("completed task = %#v", task)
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

func testMediaStore(t *testing.T) *mediaStore {
	t.Helper()
	root := t.TempDir()
	raw, err := os.ReadFile("testdata/installer.efi.hex")
	if err != nil {
		t.Fatal(err)
	}
	efi, err := hex.DecodeString(strings.Join(strings.Fields(string(raw)), ""))
	if err != nil {
		t.Fatal(err)
	}
	input, template := filepath.Join(root, "installer.efi"), filepath.Join(root, "template.img")
	if err := os.WriteFile(input, efi, 0600); err != nil {
		t.Fatal(err)
	}
	if err := installermedia.CreateTemplate(input, template); err != nil {
		t.Fatal(err)
	}
	return &mediaStore{root: filepath.Join(root, "requests"), template: template}
}

func TestSimpleUpdateBootsExactMediaWithoutPXEAndKeepsRetryIdentity(t *testing.T) {
	store := testMediaStore(t)
	config := dpfConfigHeader + "\nnetwork: {}\nEOF\n" + dpfUserdataHeader + "\n#cloud-config\nEOF\n"
	var imageURL, requestID string
	var operations []string
	p := &proxy{instance: instance{mediaAddress: "127.0.0.1:18543"}, media: store,
		resolve: func(_, _ string) (string, error) { return "10.0.0.1", nil }}
	p.client = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		operations = append(operations, req.Method+" "+req.URL.Path)
		status, body := 200, ""
		switch req.Method + " " + req.URL.Path {
		case "GET /bfb/bfcfg/node/bf.cfg":
			body = config
		case "POST " + configMediaInsertPath:
			var insertion struct{ Image string }
			if err := json.NewDecoder(req.Body).Decode(&insertion); err != nil {
				t.Fatal(err)
			}
			if imageURL != "" && imageURL != insertion.Image {
				t.Fatal("retry changed the media URL")
			}
			imageURL = insertion.Image
			request, found, err := installermedia.ReadRequest(filepath.Join(store.root, filepath.Base(imageURL)))
			if err != nil || !found || request.BFCfg != config || request.BFBURL != "http://192.168.50.250:30085/bfb/nico.bfb" {
				t.Fatalf("media = %#v, %t, %v", request, found, err)
			}
			if requestID != "" && requestID != request.ID {
				t.Fatal("retry changed installation identity")
			}
			requestID = request.ID
			mediaRequest := httptest.NewRequest(http.MethodGet, imageURL, nil)
			mediaRequest.Header.Set("Range", "bytes=0-511")
			mediaResponse := httptest.NewRecorder()
			store.ServeHTTP(mediaResponse, mediaRequest)
			if mediaResponse.Code != 206 || mediaResponse.Body.Len() != 512 {
				t.Fatal("prepared media could not be streamed")
			}
			status = 204
		case "GET " + configMediaPath:
			body = fmt.Sprintf(`{"Image":%q,"Inserted":true,"WriteProtected":true,"Oem":{"VM":{"MediaId":"inserted-1"}}}`, imageURL)
		case "POST " + mediaBootPath:
			var boot struct{ Image, MediaId string }
			if err := json.NewDecoder(req.Body).Decode(&boot); err != nil {
				t.Fatal(err)
			}
			if boot.Image != imageURL || boot.MediaId != "inserted-1" {
				t.Fatalf("boot identity = %#v", boot)
			}
			body = fmt.Sprintf(`{"Image":%q,"MediaId":"inserted-1"}`, imageURL)
		default:
			t.Fatalf("unexpected operation (PXE or separate reset is forbidden): %s %s", req.Method, req.URL)
		}
		return &http.Response{StatusCode: status, Status: fmt.Sprint(status), Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	for attempt := 0; attempt < 2; attempt++ {
		// Recreate the store to prove retry identity survives a process restart.
		p.media = &mediaStore{root: store.root, template: store.template}
		operations = nil
		body := `{"Targets":["/redfish/v1/UpdateService/FirmwareInventory/DPU_OS"],"TransferProtocol":"HTTP","ImageURI":"192.168.50.250:30085/bfb/??nico.bfb,bfcfg/node/bf.cfg?/bfb-to-install"}`
		response := httptest.NewRecorder()
		if err := p.serveHTTP(response, httptest.NewRequest(http.MethodPost, simpleUpdatePath, strings.NewReader(body))); err != nil {
			t.Fatal(err)
		}
		if response.Code != 202 || response.Header().Get("Location") != installTaskPath {
			t.Fatalf("response = %d", response.Code)
		}
		var task struct {
			TaskState       string
			PercentComplete int
		}
		if err := json.Unmarshal(response.Body.Bytes(), &task); err != nil {
			t.Fatal(err)
		}
		if task.TaskState != "Running" || task.PercentComplete >= 100 {
			t.Fatalf("media acceptance was reported as installation completion: %+v", task)
		}
		want := []string{"GET /bfb/bfcfg/node/bf.cfg", "POST " + configMediaInsertPath, "GET " + configMediaPath, "POST " + mediaBootPath}
		if fmt.Sprint(operations) != fmt.Sprint(want) {
			t.Fatalf("operations = %v", operations)
		}
	}
	accepted, err := store.accepted()
	if err != nil || accepted != requestID {
		t.Fatalf("durable acceptance = %q, %v", accepted, err)
	}
}

func TestSystemDoesNotClaimBootBeforeInstallation(t *testing.T) {
	p := &proxy{media: testMediaStore(t),
		resolve: func(_, _ string) (string, error) { return "10.0.0.1", nil },
		client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"PowerState":"On"}`))}, nil
		})}}
	response := httptest.NewRecorder()
	if err := p.serveHTTP(response, httptest.NewRequest(http.MethodGet, systemPath, nil)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(response.Body.String(), "OsIsRunning") {
		t.Fatal("powered-on VM was reported as a booted DPU OS")
	}
}

func TestMediaBootRejectsMissingOrMismatchedIdentity(t *testing.T) {
	const image = "http://127.0.0.1:18543/provisioning/request.img"
	for _, tc := range []struct {
		name, media, ack string
		status, posts    int
	}{
		{name: "missing ID", media: `{ "Image":"` + image + `", "Inserted":true, "WriteProtected":true }`},
		{name: "other image", media: `{ "Image":"http://other.test/other.img", "Inserted":true, "WriteProtected":true,"Oem":{"VM":{"MediaId":"id"}} }`},
		{name: "rejected action", status: 400, posts: 1},
		{name: "wrong acknowledgement", status: 200, ack: `{"Image":"` + image + `","MediaId":"other"}`, posts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			posts := 0
			p := &proxy{client: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				status, body := 200, tc.media
				switch req.Method + " " + req.URL.Path {
				case "GET " + configMediaPath:
					if body == "" {
						body = `{"Image":"` + image + `","Inserted":true,"WriteProtected":true,"Oem":{"VM":{"MediaId":"id"}}}`
					}
				case "POST " + mediaBootPath:
					posts++
					status, body = tc.status, tc.ack
				default:
					t.Fatalf("unexpected fallback: %s %s", req.Method, req.URL)
				}
				return &http.Response{StatusCode: status, Status: fmt.Sprint(status), Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
			})}}
			upstream, err := url.Parse("http://bmc.test" + simpleUpdatePath)
			if err != nil {
				t.Fatal(err)
			}
			if err := p.selectDPUInstaller(context.Background(), upstream, make(http.Header), image); err == nil {
				t.Fatal("invalid media boot accepted")
			}
			if posts != tc.posts {
				t.Fatalf("posts=%d", posts)
			}
		})
	}
}

func TestLocalBackendDoesNotRequireNeighbors(t *testing.T) {
	p := &proxy{resolve: func(_, _ string) (string, error) { t.Fatal("backend tried neighbor discovery"); return "", nil }}
	got, err := p.upstreamURL(context.Background(), "/redfish/v1/Systems/Bluefield?x=1")
	if err != nil || got.String() != "https://127.0.0.1:8443/redfish/v1/Systems/Bluefield?x=1" {
		t.Fatalf("local backend: %v %v", got, err)
	}
}

func TestDPUStatusAddressUsesBMCInterface(t *testing.T) {
	got, err := statusAddress("02:00:00:03:00:03", "enp0s3")
	if err != nil || got != "fe80::ff:fe03:3%enp0s3" {
		t.Fatalf("DPU status address: %q %v", got, err)
	}
	for _, mac := range []string{"invalid", "02:00:00:00:00:00:00:01"} {
		if _, err := statusAddress(mac, "enp0s3"); err == nil {
			t.Fatalf("accepted invalid MAC %s", mac)
		}
	}
	if _, err := statusAddress("02:00:00:03:00:03", ""); err == nil {
		t.Fatal("accepted missing interface")
	}
}
