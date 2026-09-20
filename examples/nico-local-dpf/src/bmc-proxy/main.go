// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// bmc-proxy supplies the Redfish firmware behavior that the virtual BMC cannot
// model itself. It otherwise forwards requests to the BMC unchanged.
package main

import (
	"bytes"
	"context"
	"crypto/tls"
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
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/installermedia"
)

const (
	redfishInterface      = "nico-vm-oob"
	ndfPath               = "/redfish/v1/Chassis/Card1/NetworkAdapters/NvidiaNetworkAdapter/NetworkDeviceFunctions/eth0f0"
	systemPath            = "/redfish/v1/Systems/Bluefield"
	simpleUpdatePath      = "/redfish/v1/UpdateService/Actions/UpdateService.SimpleUpdate"
	configMediaInsertPath = systemPath + "/VirtualMedia/ConfigCd/Actions/VirtualMedia.InsertMedia"
	configMediaPath       = systemPath + "/VirtualMedia/ConfigCd"
	mediaBootPath         = configMediaPath + "/Actions/Oem/VM.BootOnce"
	installTaskPath       = "/redfish/v1/TaskService/Tasks/nico-dpf-install"
	dpfOSTarget           = "redfish/v1/UpdateService/FirmwareInventory/DPU_OS"
	dpfBFBRegistry        = "192.168.50.250:30085"
	maxSimpleUpdateBytes  = 64 * 1024
	maxBFCfgBytes         = 128 * 1024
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
	dpuMAC        string
}

func instanceFor(value string) (instance, error) {
	number, err := strconv.Atoi(value)
	if err != nil {
		return instance{}, fmt.Errorf("invalid Redfish instance %q: %w", value, err)
	}
	if number < 1 || number > 8 || strconv.Itoa(number) != value {
		return instance{}, fmt.Errorf("invalid Redfish instance %q: expected an integer from 1 through 8", value)
	}
	return instance{
		listenAddress: fmt.Sprintf("192.168.50.250:%d", 18442+number),
		mediaAddress:  fmt.Sprintf("192.168.50.250:%d", 18542+number),
		bmcMAC:        fmt.Sprintf("02:00:00:%02x:00:01", number),
		pfMAC:         fmt.Sprintf("02:00:00:%02x:00:02", number),
		dpuMAC:        fmt.Sprintf("02:00:00:%02x:00:03", number),
	}, nil
}

type neighborResolver func(string, string) (string, error)

type proxy struct {
	instance  instance
	client    *http.Client
	resolve   neighborResolver
	media     *mediaStore
	installMu sync.Mutex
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
	selected, err := instanceFor(args[0])
	if err != nil {
		return err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, // #nosec G402 -- The isolated example BMC uses a self-signed certificate; upstreamURL selects its OOB neighbor.
	}
	handler := &proxy{
		instance: selected,
		client:   &http.Client{Transport: transport, Timeout: 120 * time.Second},
		resolve:  neighborAddress,
		media:    &mediaStore{root: filepath.Join("/var/lib/nico-local/dpf-media", args[0]), template: "/usr/share/nico-local/boot-artifacts/dpu-installer-template.img"},
	}
	if _, err := handler.media.accepted(); err != nil {
		return err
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
	if request.Method == http.MethodGet && requestPath == installTaskPath {
		status, err := p.installStatus(request.Context())
		if err != nil {
			return err
		}
		if status.RequestID == "" {
			http.NotFound(response, request)
			return nil
		}
		return writeJSON(response, http.StatusOK, installTask(status))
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
			p.installMu.Lock()
			defer p.installMu.Unlock()
			mediaURL, err := p.prepareProvisioningMedia(request.Context(), selection)
			if err != nil {
				return err
			}
			if err := p.insertConfigMedia(request.Context(), upstream, request.Header, mediaURL); err != nil {
				return err
			}
			if err := p.selectDPUInstaller(request.Context(), upstream, request.Header, mediaURL); err != nil {
				return err
			}
			selected, found, err := installermedia.ReadRequest(filepath.Join(p.media.root, filepath.Base(mediaURL)))
			if err != nil {
				return err
			}
			if !found {
				return errors.New("accepted installer medium has no request identity")
			}
			if err := p.media.markAccepted(selected.ID); err != nil {
				return err
			}
			response.Header().Set("Location", installTaskPath)
			return writeJSON(response, http.StatusAccepted, installTask(installermedia.Status{RequestID: selected.ID, Phase: "waiting"}))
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
		status, err := p.installStatus(request.Context())
		if err != nil {
			return err
		}
		bootState := "OsStarting"
		if status.Phase == "booted" {
			bootState = "OsIsRunning"
		} else if status.Phase == "installing" {
			bootState = "FirmwareUpdateInProgress"
		} else if status.RequestID == "" || status.Phase == "failed" {
			bootState = "Invalid"
		}
		system["BootProgress"] = map[string]string{"OemLastState": bootState}
		body, err = json.Marshal(system)
		if err != nil {
			return fmt.Errorf("encode virtual BMC system inventory: %w", err)
		}
		upstreamResponse.Header.Set("Content-Type", "application/json")
	}
	copyResponse(response, upstreamResponse.StatusCode, upstreamResponse.Header, body)
	return nil
}

func installTask(status installermedia.Status) map[string]any {
	state, health, percent := "Running", "OK", 0
	message := "DPU installation: " + status.Phase
	if status.Phase == "booted" {
		state, percent = "Completed", 100
	} else if status.Phase == "failed" {
		state, health = "Exception", "Critical"
		message += "; " + status.Error
	}
	return map[string]any{
		"@odata.id":       installTaskPath,
		"@odata.type":     "#Task.v1_10_0.Task",
		"Id":              "nico-dpf-install",
		"Name":            "DPF BFB Install Task",
		"PercentComplete": percent,
		"TaskState":       state,
		"TaskStatus":      health,
		"Messages": []map[string]string{{
			"Message":  message,
			"Severity": health,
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
	path, err := p.media.prepare(selection, config)
	if err != nil {
		return "", err
	}
	return "http://" + p.instance.mediaAddress + path, nil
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

// The OEM action binds the exact image URL and inserted ID, selects that medium,
// and starts/resets the target without reapplying legacy disk/network overrides.
func (p *proxy) selectDPUInstaller(ctx context.Context, upstream *url.URL, headers http.Header, imageURL string) error {
	var media struct {
		Image          string
		Inserted       bool
		WriteProtected bool
		Oem            struct{ VM struct{ MediaId string } }
	}
	if err := p.mediaCall(ctx, upstream, headers, http.MethodGet, configMediaPath, nil, &media); err != nil {
		return err
	}
	if !media.Inserted || !media.WriteProtected || media.Image != imageURL || media.Oem.VM.MediaId == "" {
		return errors.New("virtual BMC did not acknowledge the exact inserted read-only installer medium")
	}
	var accepted struct {
		Image   string
		MediaId string
	}
	if err := p.mediaCall(ctx, upstream, headers, http.MethodPost, mediaBootPath,
		map[string]string{"Image": imageURL, "MediaId": media.Oem.VM.MediaId}, &accepted); err != nil {
		return err
	}
	if accepted.Image != imageURL || accepted.MediaId != media.Oem.VM.MediaId {
		return errors.New("virtual BMC did not acknowledge the exact media boot identity")
	}
	return nil
}

func (p *proxy) mediaCall(ctx context.Context, upstream *url.URL, headers http.Header, method, path string, input, output any) (result error) {
	var body []byte
	if input != nil {
		var err error
		body, err = json.Marshal(input)
		if err != nil {
			return fmt.Errorf("encode media boot request: %w", err)
		}
	}
	endpoint := *upstream
	endpoint.Path, endpoint.RawQuery = path, ""
	response, err := p.do(ctx, method, &endpoint, headers, body)
	if err != nil {
		return err
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			result = errors.Join(result, fmt.Errorf("close media boot response: %w", err))
		}
	}()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("select DPU installer media: virtual BMC returned %s", response.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 65537))
	if err != nil {
		return fmt.Errorf("read media boot response: %w", err)
	}
	if len(raw) > 65536 {
		return errors.New("media boot response exceeds 64 KiB")
	}
	if err := json.Unmarshal(raw, output); err != nil {
		return fmt.Errorf("decode media boot response: %w", err)
	}
	return nil
}

func (p *proxy) do(ctx context.Context, method string, upstream *url.URL, headers http.Header, body []byte) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, upstream.String(), bytes.NewReader(body)) // #nosec G704 -- upstreamURL fixes the origin to the configured BMC MAC on the OOB network; only the request path is forwarded.
	if err != nil {
		return nil, fmt.Errorf("create virtual BMC request: %w", err)
	}
	copyRequestHeaders(request.Header, headers)
	response, err := p.client.Do(request) // #nosec G704 -- The target is the configured virtual BMC neighbor, not a client-selected URL origin.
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
