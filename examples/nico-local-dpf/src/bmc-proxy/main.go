// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// bmc-proxy supplies the Redfish firmware behavior that the virtual BMC cannot
// model itself. It otherwise forwards requests to the BMC unchanged.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	redfishInterface      = "nico-vm-oob"
	ndfPath               = "/redfish/v1/Chassis/Card1/NetworkAdapters/NvidiaNetworkAdapter/NetworkDeviceFunctions/eth0f0"
	systemPath            = "/redfish/v1/Systems/Bluefield"
	systemResetPath       = systemPath + "/Actions/ComputerSystem.Reset"
	simpleUpdatePath      = "/redfish/v1/UpdateService/Actions/UpdateService.SimpleUpdate"
	configMediaInsertPath = systemPath + "/VirtualMedia/ConfigCd/Actions/VirtualMedia.InsertMedia"
	installTaskPath       = "/redfish/v1/TaskService/Tasks/nico-dpf-install"
	dpfOSTarget           = "redfish/v1/UpdateService/FirmwareInventory/DPU_OS"
	dpfBFBRegistry        = "192.168.50.250:32662"
	maxSimpleUpdateBytes  = 64 * 1024
	maxBFCfgBytes         = 128 * 1024
	provisioningMagic     = "NICO-DPF-PROVISION/1"
	provisioningPath      = "/provisioning/"
	dpfConfigHeader       = `cat << \EOF > /mnt/etc/cloud/cloud.cfg.d/dpf.cfg`
	dpfUserdataHeader     = `cat << \EOF > /mnt/var/lib/cloud/seed/nocloud-net/user-data`
)

var responseHeaders = []string{
	"Accept-Ranges", "Allow", "Cache-Control", "Content-Encoding",
	"Content-Range", "Content-Type", "Docker-Content-Digest",
	"Docker-Distribution-Api-Version", "ETag", "Last-Modified", "Link",
	"Location", "Retry-After",
}

type instance struct {
	listenAddress string
	mediaAddress  string
	bmcMAC        string
	pfMAC         string
}

var instances = map[string]instance{
	"1": {listenAddress: "192.168.50.250:18443", mediaAddress: "192.168.50.250:18543", bmcMAC: "02:00:00:01:00:01", pfMAC: "02:00:00:01:00:02"},
	"2": {listenAddress: "192.168.50.250:18444", mediaAddress: "192.168.50.250:18544", bmcMAC: "02:00:00:02:00:01", pfMAC: "02:00:00:02:00:02"},
	"3": {listenAddress: "192.168.50.250:18445", mediaAddress: "192.168.50.250:18545", bmcMAC: "02:00:00:03:00:01", pfMAC: "02:00:00:03:00:02"},
}

type neighborResolver func(string, string) (string, error)

type proxy struct {
	instance instance
	client   *http.Client
	resolve  neighborResolver
	media    *mediaStore
	taskMu   sync.RWMutex
	taskDone bool
}

type mediaStore struct {
	mu       sync.RWMutex
	payloads map[string][]byte
}

type dpfSelection struct {
	bfbURL    string
	configURL string
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Printf("bmc-proxy: %v", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) != 3 {
		return errors.New("usage: bmc-proxy INSTANCE CERT KEY")
	}
	selected, ok := instances[args[0]]
	if !ok {
		return fmt.Errorf("Redfish instance %q is invalid", args[0])
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{ //nolint:gosec // The example BMC has a self-signed certificate.
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true,
	}
	handler := &proxy{
		instance: selected,
		client:   &http.Client{Transport: transport, Timeout: 120 * time.Second},
		resolve:  neighborAddress,
		media:    &mediaStore{payloads: make(map[string][]byte)},
	}
	redfishServer := &http.Server{
		Addr:              selected.listenAddress,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       130 * time.Second,
		WriteTimeout:      130 * time.Second,
		IdleTimeout:       30 * time.Second,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
	}
	mediaServer := &http.Server{
		Addr:              selected.mediaAddress,
		Handler:           handler.media,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	redfishListener, err := net.Listen("tcp", selected.listenAddress)
	if err != nil {
		return fmt.Errorf("listen for Redfish compatibility requests: %w", err)
	}
	mediaListener, err := net.Listen("tcp", selected.mediaAddress)
	if err != nil {
		if closeErr := redfishListener.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close Redfish listener: %w", closeErr))
		}
		return fmt.Errorf("listen for DPF provisioning media requests: %w", err)
	}
	failures := make(chan error, 2)
	go func() {
		failures <- normalizeServeError("serve Redfish compatibility endpoint", redfishServer.ServeTLS(redfishListener, args[1], args[2]))
	}()
	go func() {
		failures <- normalizeServeError("serve DPF provisioning media", mediaServer.Serve(mediaListener))
	}()
	serveErr := <-failures
	closeErr := errors.Join(redfishServer.Close(), mediaServer.Close())
	otherErr := <-failures
	return errors.Join(serveErr, otherErr, closeErr)
}

func normalizeServeError(operation string, err error) error {
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return fmt.Errorf("%s: %w", operation, err)
}

func (p *proxy) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if err := p.serveHTTP(response, request); err != nil {
		log.Printf("bmc-proxy request failed: %v", err)
		writeJSONError(response, http.StatusBadGateway, "virtual BMC request failed")
	}
}

func (p *proxy) serveHTTP(response http.ResponseWriter, request *http.Request) error {
	requestPath := request.URL.Path
	if request.Method == http.MethodGet && requestPath == installTaskPath && p.installTaskCompleted() {
		return writeJSON(response, http.StatusOK, completedInstallTask())
	}
	if request.Method == http.MethodGet && requestPath == ndfPath {
		body := map[string]any{
			"@odata.id":   ndfPath,
			"@odata.type": "#NetworkDeviceFunction.v1_7_0.NetworkDeviceFunction",
			"Id":          "eth0f0", "Name": "NetworkDeviceFunction",
			"NetDevFuncType": "Ethernet",
			"Ethernet":       map[string]any{"MACAddress": p.instance.pfMAC, "MTUSize": 1500},
		}
		return writeJSON(response, http.StatusOK, body)
	}

	requestBody, err := readRequestBody(request, requestPath == simpleUpdatePath)
	if err != nil {
		writeJSONError(response, http.StatusBadRequest, err.Error())
		return nil
	}
	upstream, err := p.upstreamURL(request.Context(), request.URL.RequestURI())
	if err != nil {
		return err
	}

	if request.Method == http.MethodPost && requestPath == simpleUpdatePath {
		selection, selected, parseErr := dpfProvisioningSelection(requestBody)
		if parseErr != nil {
			writeJSONError(response, http.StatusBadRequest, parseErr.Error())
			return nil
		}
		if selected {
			mediaURL, err := p.prepareProvisioningMedia(request.Context(), selection)
			if err != nil {
				return err
			}
			if err := p.insertConfigMedia(request.Context(), upstream, request.Header, mediaURL); err != nil {
				return err
			}
			if err := p.selectDPUInstaller(request.Context(), upstream, request.Header); err != nil {
				return err
			}
			if err := p.resetDPU(request.Context(), upstream, request.Header); err != nil {
				return err
			}
			p.markInstallTaskCompleted()
			response.Header().Set("Location", installTaskPath)
			return writeJSON(response, http.StatusAccepted, completedInstallTask())
		}
	}

	upstreamResponse, err := p.do(request.Context(), request.Method, upstream, request.Header, requestBody)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := upstreamResponse.Body.Close(); closeErr != nil {
			log.Printf("bmc-proxy: close upstream response: %v", closeErr)
		}
	}()
	body, err := io.ReadAll(upstreamResponse.Body)
	if err != nil {
		return fmt.Errorf("read virtual BMC response: %w", err)
	}
	if request.Method == http.MethodGet && requestPath == systemPath && upstreamResponse.StatusCode == http.StatusOK {
		var system map[string]any
		if err := json.Unmarshal(body, &system); err != nil {
			return fmt.Errorf("decode virtual BMC system inventory: %w", err)
		}
		system["BootProgress"] = map[string]string{"OemLastState": "OsIsRunning"}
		body, err = json.Marshal(system)
		if err != nil {
			return fmt.Errorf("encode virtual BMC system inventory: %w", err)
		}
		upstreamResponse.Header.Set("Content-Type", "application/json")
	}
	copyResponse(response, upstreamResponse.StatusCode, upstreamResponse.Header, body)
	return nil
}

func (p *proxy) installTaskCompleted() bool {
	p.taskMu.RLock()
	defer p.taskMu.RUnlock()
	return p.taskDone
}

func (p *proxy) markInstallTaskCompleted() {
	p.taskMu.Lock()
	p.taskDone = true
	p.taskMu.Unlock()
}

func completedInstallTask() map[string]any {
	return map[string]any{
		"@odata.id":       installTaskPath,
		"@odata.type":     "#Task.v1_10_0.Task",
		"Id":              "nico-dpf-install",
		"Name":            "DPF BFB Install Task",
		"PercentComplete": 100,
		"TaskState":       "Completed",
		"TaskStatus":      "OK",
		"Messages": []map[string]string{{
			"MessageId": "Update.1.0.OperationTransitionedToJob",
			"Message":   "DPF provisioning media was committed and the DPU firmware install was started.",
			"Severity":  "OK",
		}},
	}
}

func (p *proxy) prepareProvisioningMedia(ctx context.Context, selection dpfSelection) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, selection.configURL, nil)
	if err != nil {
		return "", fmt.Errorf("create bf.cfg request: %w", err)
	}
	response, err := p.client.Do(request)
	if err != nil {
		return "", fmt.Errorf("fetch DPF bf.cfg: %w", err)
	}
	defer func() {
		if closeErr := response.Body.Close(); closeErr != nil {
			log.Printf("bmc-proxy: close bf.cfg response: %v", closeErr)
		}
	}()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", fmt.Errorf("fetch DPF bf.cfg: registry returned %s", response.Status)
	}
	config, err := io.ReadAll(io.LimitReader(response.Body, maxBFCfgBytes+1))
	if err != nil {
		return "", fmt.Errorf("read DPF bf.cfg: %w", err)
	}
	payload, err := buildProvisioningMedia(selection.bfbURL, config)
	if err != nil {
		return "", err
	}
	path := p.media.put(payload)
	return "http://" + p.instance.mediaAddress + path, nil
}

func buildProvisioningMedia(bfbURL string, config []byte) ([]byte, error) {
	if len(config) == 0 || len(config) > maxBFCfgBytes || bytes.IndexByte(config, 0) >= 0 {
		return nil, errors.New("DPF bf.cfg is empty, oversized, or contains a NUL byte")
	}
	if !bytes.Contains(config, []byte(dpfConfigHeader+"\n")) ||
		!bytes.Contains(config, []byte(dpfUserdataHeader+"\n")) {
		return nil, errors.New("DPF bf.cfg is missing its required configuration heredocs")
	}
	payload := []byte(provisioningMagic + "\nBFB-URL: " + bfbURL + "\n\n")
	payload = append(payload, config...)
	if remainder := len(payload) % 512; remainder != 0 {
		payload = append(payload, make([]byte, 512-remainder)...)
	}
	return payload, nil
}

func (m *mediaStore) put(payload []byte) string {
	digest := sha256.Sum256(payload)
	path := provisioningPath + hex.EncodeToString(digest[:]) + ".img"
	m.mu.Lock()
	m.payloads[path] = append([]byte(nil), payload...)
	m.mu.Unlock()
	return path
}

func (m *mediaStore) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet || !strings.HasPrefix(request.URL.Path, provisioningPath) ||
		request.URL.RawQuery != "" {
		http.NotFound(response, request)
		return
	}
	m.mu.RLock()
	payload, ok := m.payloads[request.URL.Path]
	payload = append([]byte(nil), payload...)
	m.mu.RUnlock()
	if !ok {
		http.NotFound(response, request)
		return
	}
	response.Header().Set("Content-Type", "application/octet-stream")
	response.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
	response.Header().Set("Cache-Control", "no-store")
	response.WriteHeader(http.StatusOK)
	if _, err := response.Write(payload); err != nil {
		log.Printf("bmc-proxy: write provisioning media: %v", err)
	}
}

func readRequestBody(request *http.Request, limited bool) ([]byte, error) {
	if request.Body == nil {
		return nil, nil
	}
	defer func() {
		if err := request.Body.Close(); err != nil {
			log.Printf("bmc-proxy: close request body: %v", err)
		}
	}()
	reader := io.Reader(request.Body)
	if limited {
		if request.ContentLength > maxSimpleUpdateBytes {
			return nil, errors.New("SimpleUpdate request is too large")
		}
		reader = io.LimitReader(request.Body, maxSimpleUpdateBytes+1)
	}
	body, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("read request body: %w", err)
	}
	if limited && len(body) > maxSimpleUpdateBytes {
		return nil, errors.New("SimpleUpdate request is too large")
	}
	return body, nil
}

func (p *proxy) upstreamURL(ctx context.Context, requestURI string) (*url.URL, error) {
	address, err := p.resolve(p.instance.bmcMAC, redfishInterface)
	if err != nil {
		return nil, fmt.Errorf("resolve virtual BMC neighbor: %w", err)
	}
	upstream, err := url.Parse("https://" + address + ":443" + requestURI)
	if err != nil {
		return nil, fmt.Errorf("construct virtual BMC URL: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("resolve virtual BMC endpoint: %w", err)
	}
	return upstream, nil
}

func (p *proxy) insertConfigMedia(ctx context.Context, upstream *url.URL, headers http.Header, configURL string) error {
	body, err := json.Marshal(map[string]any{
		"Image": configURL, "Inserted": true, "WriteProtected": true,
	})
	if err != nil {
		return fmt.Errorf("encode ConfigCd request: %w", err)
	}
	mediaURL := *upstream
	mediaURL.Path = configMediaInsertPath
	mediaURL.RawQuery = ""
	response, err := p.do(ctx, http.MethodPost, &mediaURL, headers, body)
	if err != nil {
		return fmt.Errorf("insert DPF configuration media: %w", err)
	}
	defer func() {
		if closeErr := response.Body.Close(); closeErr != nil {
			log.Printf("bmc-proxy: close ConfigCd response: %v", closeErr)
		}
	}()
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		return fmt.Errorf("read ConfigCd response: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("insert DPF configuration media: virtual BMC returned %s", response.Status)
	}
	return nil
}

// The virtual DPU has no firmware BFB writer. Boot its modeled installer once,
// then return to the persistent disk boot order after the selected BFB is written.
// Merely resetting an enrolled DPU boots its old OS; firmware-media only applies
// bf.cfg and cannot replace the running root disk.
func (p *proxy) selectDPUInstaller(ctx context.Context, upstream *url.URL, headers http.Header) error {
	body := []byte(`{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Pxe"}}`)
	bootURL := *upstream
	bootURL.Path = systemPath
	bootURL.RawQuery = ""
	response, err := p.do(ctx, http.MethodPatch, &bootURL, headers, body)
	if err != nil {
		return fmt.Errorf("select DPU firmware installer: %w", err)
	}
	defer func() {
		if closeErr := response.Body.Close(); closeErr != nil {
			log.Printf("bmc-proxy: close DPU boot selection response: %v", closeErr)
		}
	}()
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		return fmt.Errorf("read DPU boot selection response: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("select DPU firmware installer: virtual BMC returned %s", response.Status)
	}
	return nil
}

func (p *proxy) resetDPU(ctx context.Context, upstream *url.URL, headers http.Header) error {
	body, err := json.Marshal(map[string]string{"ResetType": "ForceRestart"})
	if err != nil {
		return fmt.Errorf("encode DPU reset request: %w", err)
	}
	resetURL := *upstream
	resetURL.Path = systemResetPath
	resetURL.RawQuery = ""
	response, err := p.do(ctx, http.MethodPost, &resetURL, headers, body)
	if err != nil {
		return fmt.Errorf("start DPU firmware installation: %w", err)
	}
	defer func() {
		if closeErr := response.Body.Close(); closeErr != nil {
			log.Printf("bmc-proxy: close DPU reset response: %v", closeErr)
		}
	}()
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		return fmt.Errorf("read DPU reset response: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("start DPU firmware installation: virtual BMC returned %s", response.Status)
	}
	return nil
}

func (p *proxy) do(ctx context.Context, method string, upstream *url.URL, headers http.Header, body []byte) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, upstream.String(), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create virtual BMC request: %w", err)
	}
	copyRequestHeaders(request.Header, headers)
	response, err := p.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("send virtual BMC request: %w", err)
	}
	return response, nil
}

func copyRequestHeaders(destination, source http.Header) {
	for name, values := range source {
		switch strings.ToLower(name) {
		case "accept-encoding", "connection", "content-length", "host", "transfer-encoding":
			continue
		}
		for _, value := range values {
			destination.Add(name, value)
		}
	}
}

func copyResponse(response http.ResponseWriter, status int, headers http.Header, body []byte) {
	for _, name := range responseHeaders {
		for _, value := range headers.Values(name) {
			response.Header().Add(name, value)
		}
	}
	response.Header().Set("Content-Length", fmt.Sprintf("%d", len(body)))
	response.Header().Set("Connection", "close")
	response.WriteHeader(status)
	if _, err := response.Write(body); err != nil {
		log.Printf("bmc-proxy: write response: %v", err)
	}
}

func writeJSON(response http.ResponseWriter, status int, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode response: %w", err)
	}
	response.Header().Set("Content-Type", "application/json")
	response.Header().Set("Content-Length", fmt.Sprintf("%d", len(body)))
	response.WriteHeader(status)
	if _, err := response.Write(body); err != nil {
		return fmt.Errorf("write response: %w", err)
	}
	return nil
}

func writeJSONError(response http.ResponseWriter, status int, message string) {
	if err := writeJSON(response, status, map[string]string{"error": message}); err != nil {
		log.Printf("bmc-proxy: write error response: %v", err)
	}
}

func dpfProvisioningSelection(body []byte) (dpfSelection, bool, error) {
	var request struct {
		Targets          []string `json:"Targets"`
		TransferProtocol string   `json:"TransferProtocol"`
		ImageURI         string   `json:"ImageURI"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return dpfSelection{}, false, fmt.Errorf("decode SimpleUpdate request: %w", err)
	}
	if len(request.Targets) == 0 {
		return dpfSelection{}, false, nil
	}
	normalized := make([]string, len(request.Targets))
	for index, target := range request.Targets {
		normalized[index] = strings.TrimLeft(target, "/")
	}
	found := false
	for _, target := range normalized {
		found = found || target == dpfOSTarget
	}
	if !found {
		return dpfSelection{}, false, nil
	}
	if len(normalized) != 1 || normalized[0] != dpfOSTarget {
		return dpfSelection{}, false, errors.New("DPU OS SimpleUpdate must have exactly one DPU_OS target")
	}
	if !strings.EqualFold(request.TransferProtocol, "HTTP") {
		return dpfSelection{}, false, errors.New("DPU OS SimpleUpdate TransferProtocol must be HTTP")
	}
	if request.ImageURI == "" {
		return dpfSelection{}, false, errors.New("DPU OS SimpleUpdate ImageURI must be a non-empty string")
	}
	imageURI := request.ImageURI
	if !strings.Contains(imageURI, "://") {
		imageURI = "http://" + imageURI
	}
	parsed, err := url.Parse(imageURI)
	if err != nil {
		return dpfSelection{}, false, fmt.Errorf("parse DPU OS SimpleUpdate ImageURI: %w", err)
	}
	if parsed.Scheme != "http" || parsed.Host != dpfBFBRegistry || parsed.User != nil ||
		parsed.Fragment != "" || parsed.Path != "/bfb/" {
		return dpfSelection{}, false, errors.New("DPU OS SimpleUpdate ImageURI is outside the DPF BFB registry")
	}
	selection := parsed.RawQuery
	if !strings.HasPrefix(selection, "?") || !strings.HasSuffix(selection, "?/bfb-to-install") {
		return dpfSelection{}, false, errors.New("DPU OS SimpleUpdate ImageURI has an invalid combined BFB path")
	}
	selection = strings.TrimSuffix(strings.TrimPrefix(selection, "?"), "?/bfb-to-install")
	entries := strings.Split(selection, ",")
	if len(entries) != 2 {
		return dpfSelection{}, false, errors.New("DPU OS SimpleUpdate ImageURI must select one BFB and one bf.cfg")
	}
	if !strings.HasSuffix(entries[0], ".bfb") || strings.Contains(entries[0], "/") || !strings.HasPrefix(entries[1], "bfcfg/") {
		return dpfSelection{}, false, errors.New("DPU OS SimpleUpdate ImageURI has an invalid BFB selection")
	}
	for _, path := range entries {
		if !safeRelativePath(path) {
			return dpfSelection{}, false, errors.New("DPU OS SimpleUpdate ImageURI contains an unsafe path")
		}
	}
	return dpfSelection{
		bfbURL:    "http://" + dpfBFBRegistry + "/bfb/" + entries[0],
		configURL: "http://" + dpfBFBRegistry + "/bfb/" + entries[1],
	}, true, nil
}

func safeRelativePath(path string) bool {
	for _, segment := range strings.Split(path, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	for _, character := range path {
		if character > 127 || !(character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' || character >= '0' && character <= '9' || strings.ContainsRune("._-/", character)) {
			return false
		}
	}
	return true
}

func neighborAddress(targetMAC, networkInterface string) (string, error) {
	contents, err := os.ReadFile("/proc/net/arp")
	if err != nil {
		return "", fmt.Errorf("read ARP table: %w", err)
	}
	for index, line := range strings.Split(string(contents), "\n") {
		if index == 0 {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 6 || !strings.EqualFold(fields[3], targetMAC) || fields[5] != networkInterface {
			continue
		}
		address, parseErr := netip.ParseAddr(fields[0])
		if parseErr != nil || !address.Is4() {
			continue
		}
		return address.String(), nil
	}
	return "", fmt.Errorf("neighbor %s is not available on %s", targetMAC, networkInterface)
}
