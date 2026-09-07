// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package virsh

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	filebackend "github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/fat12"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const (
	MediaPort                 uint32 = 4052
	firmwareMediaSize                = 2 * 1024 * 1024
	maximumBFCfgBytes                = 1 << 20
	maximumMediaResponseBytes        = 16 << 10
	firmwareMediaLabel               = "NICO_DPF"
	dpuOSFirmwareTarget              = "redfish/v1/UpdateService/FirmwareInventory/DPU_OS"
	dpfConfigPath                    = "/mnt/etc/cloud/cloud.cfg.d/dpf.cfg"
	dpfUserDataPath                  = "/mnt/var/lib/cloud/seed/nocloud-net/user-data"
)

var dpfConfigRelativePath = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)

type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

type firmwareUpdate struct {
	Target           string
	TransferProtocol string
	ImageURI         string
}

type dpfCloudInit struct {
	DPFConfig string
	UserData  string
}

type mediaRequest struct {
	Version   int    `json:"version"`
	Operation string `json:"operation"`
	MediaID   string `json:"media_id,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
}

type mediaDevice struct {
	ID        string `json:"id"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
	Inserted  bool   `json:"inserted"`
}

type mediaResponse struct {
	Version int            `json:"version"`
	Device  *mediaDevice   `json:"device,omitempty"`
	Media   *[]mediaDevice `json:"media,omitempty"`
	Error   string         `json:"error,omitempty"`
}

func (c Client) applyFirmwareUpdate(ctx context.Context, update firmwareUpdate) (returnErr error) {
	configURL, err := dpfConfigURL(update, c.AllowedFirmwareHost)
	if err != nil {
		return err
	}
	bfcfg, err := c.fetchBFCfg(ctx, configURL)
	if err != nil {
		return err
	}
	cloudInit, err := extractDPFCloudInit(bfcfg)
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "DPU firmware configuration is invalid", Cause: err}
	}
	mediaPath, size, digest, err := createDPFFirmwareMedia(bfcfg, cloudInit)
	if err != nil {
		return err
	}
	defer func() {
		if cleanupErr := os.Remove(mediaPath); cleanupErr != nil && !errors.Is(cleanupErr, os.ErrNotExist) {
			returnErr = errors.Join(returnErr, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "temporary DPU firmware media cannot be removed", Cause: cleanupErr})
		}
	}()
	if err := c.replaceVirtualMedia(ctx, mediaPath, size, digest); err != nil {
		return err
	}
	_, err = c.runPowerCommand(ctx, command{request: powerRequest{Operation: "set_boot_device", BootDevice: "disk"}})
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU installed-OS boot selection cannot be restored", Cause: err}
	}
	_, err = c.runPowerCommand(ctx, command{request: powerRequest{Operation: "apply", Action: "ForceRestart"}})
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU cannot be restarted with its firmware media", Cause: err}
	}
	return nil
}

func dpfConfigURL(update firmwareUpdate, allowedHost string) (*url.URL, error) {
	target := strings.TrimPrefix(update.Target, "/")
	if target != dpuOSFirmwareTarget {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC firmware target is not supported"}
	}
	if update.TransferProtocol != "HTTP" {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC firmware transfer protocol is not supported"}
	}
	if strings.TrimSpace(allowedHost) == "" {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC firmware registry is not configured"}
	}
	imageURI := update.ImageURI
	if !strings.Contains(imageURI, "://") {
		imageURI = "http://" + imageURI
	}
	parsed, err := url.Parse(imageURI)
	if err != nil || parsed.Scheme != "http" || parsed.Hostname() != allowedHost || parsed.User != nil || parsed.Fragment != "" {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC firmware image URI is outside the configured registry"}
	}
	requestTarget := parsed.EscapedPath()
	if parsed.RawQuery != "" {
		requestTarget += "?" + parsed.RawQuery
	}
	const marker = "/bfb/??"
	if !strings.HasPrefix(requestTarget, marker) {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC firmware image URI is not a DPF BFB request"}
	}
	filesAndTarget := strings.TrimPrefix(requestTarget, marker)
	files, targetPath, found := strings.Cut(filesAndTarget, "?")
	if !found || targetPath != "/bfb-to-install" {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC firmware image URI has an invalid concatenation target"}
	}
	parts := strings.Split(files, ",")
	if len(parts) != 2 || !strings.HasSuffix(parts[0], ".bfb") {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC firmware image URI does not contain one BFB and one configuration"}
	}
	configPath := parts[1]
	if !strings.HasPrefix(configPath, "bfcfg/") || !dpfConfigRelativePath.MatchString(configPath) {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC firmware configuration path is invalid"}
	}
	for part := range strings.SplitSeq(configPath, "/") {
		if part == ".." {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC firmware configuration path is invalid"}
		}
	}
	return &url.URL{Scheme: "http", Host: parsed.Host, Path: "/bfb/" + configPath}, nil
}

func (c Client) fetchBFCfg(ctx context.Context, source *url.URL) (content []byte, returnErr error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source.String(), nil)
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "DPU firmware configuration request is invalid", Cause: err}
	}
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout: c.requestDeadline(),
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return errors.New("redirects are not permitted")
			},
		}
	}
	response, err := httpClient.Do(request)
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU firmware configuration cannot be downloaded", Cause: err}
	}
	defer func() {
		if closeErr := response.Body.Close(); closeErr != nil {
			returnErr = errors.Join(returnErr, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU firmware configuration response cannot be closed", Cause: closeErr})
		}
	}()
	if response.StatusCode != http.StatusOK {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU firmware configuration download failed", Fields: []diagnostic.Field{{Label: "HTTP status", Value: response.Status}}}
	}
	if response.ContentLength > maximumBFCfgBytes {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "DPU firmware configuration is too large"}
	}
	content, err = io.ReadAll(io.LimitReader(response.Body, maximumBFCfgBytes+1))
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU firmware configuration cannot be read", Cause: err}
	}
	if len(content) > maximumBFCfgBytes {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "DPU firmware configuration is too large"}
	}
	return content, nil
}

func extractDPFCloudInit(bfcfg []byte) (dpfCloudInit, error) {
	if len(bfcfg) > maximumBFCfgBytes {
		return dpfCloudInit{}, errors.New("bf.cfg exceeds the compatibility limit")
	}
	if !utf8.Valid(bfcfg) {
		return dpfCloudInit{}, errors.New("bf.cfg is not UTF-8")
	}
	lines := strings.SplitAfter(string(bfcfg), "\n")
	files := make(map[string]string)
	for index := 0; index < len(lines); index++ {
		line := strings.TrimSuffix(strings.TrimSuffix(lines[index], "\n"), "\r")
		const prefix = "cat << \\EOF > "
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		path := strings.TrimPrefix(line, prefix)
		index++
		var content strings.Builder
		for index < len(lines) && strings.TrimRight(lines[index], "\r\n") != "EOF" {
			if _, err := content.WriteString(lines[index]); err != nil {
				return dpfCloudInit{}, fmt.Errorf("collect %s: %w", path, err)
			}
			index++
		}
		if index == len(lines) {
			return dpfCloudInit{}, errors.New("bf.cfg contains an unterminated cloud-init file")
		}
		if _, exists := files[path]; exists {
			return dpfCloudInit{}, errors.New("bf.cfg contains a duplicate cloud-init file")
		}
		files[path] = strings.TrimRight(content.String(), "\r\n") + "\n"
	}
	if len(files) != 2 {
		return dpfCloudInit{}, errors.New("bf.cfg must contain exactly the two cloud-init files")
	}
	dpfConfig, hasDPFConfig := files[dpfConfigPath]
	userData, hasUserData := files[dpfUserDataPath]
	if !hasDPFConfig || !hasUserData {
		return dpfCloudInit{}, errors.New("bf.cfg must contain exactly the two cloud-init files")
	}
	if dpfConfig != "network:\n  config: disabled\n" {
		return dpfCloudInit{}, errors.New("bf.cfg contains an unexpected network configuration")
	}
	if !strings.HasPrefix(userData, "#cloud-config\n") || strings.ContainsRune(userData, '\x00') {
		return dpfCloudInit{}, errors.New("bf.cfg user-data is not cloud-init YAML")
	}
	return dpfCloudInit{DPFConfig: dpfConfig, UserData: userData}, nil
}

func createDPFFirmwareMedia(bfcfg []byte, cloudInit dpfCloudInit) (path string, size int64, digest string, returnErr error) {
	temporary, err := os.CreateTemp("", ".nico-dpf-media-*")
	if err != nil {
		return "", 0, "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "temporary DPU firmware media cannot be created", Cause: err}
	}
	path = temporary.Name()
	cleanup := true
	defer func() {
		if cleanup {
			if cleanupErr := os.Remove(path); cleanupErr != nil && !errors.Is(cleanupErr, os.ErrNotExist) {
				returnErr = errors.Join(returnErr, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "incomplete DPU firmware media cannot be removed", Cause: cleanupErr})
			}
		}
	}()
	if err := temporary.Truncate(firmwareMediaSize); err != nil {
		return "", 0, "", errors.Join(
			&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "temporary DPU firmware media cannot be allocated", Cause: err},
			temporary.Close(),
		)
	}

	storage := filebackend.New(temporary, false)
	filesystem, err := fat12.Create(storage, firmwareMediaSize, 0, 512, firmwareMediaLabel, true)
	if err != nil {
		return "", 0, "", errors.Join(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU firmware media cannot be formatted", Cause: err}, storage.Close())
	}
	payloadDigest := sha256.Sum256(bfcfg)
	metadata := "instance-id: nico-local-dpf-" + hex.EncodeToString(payloadDigest[:]) + "\n"
	files := []struct {
		name    string
		content string
	}{
		{name: "/dpf.cfg", content: cloudInit.DPFConfig},
		{name: "/meta-data", content: metadata},
		{name: "/user-data", content: cloudInit.UserData},
	}
	var checksums strings.Builder
	for _, mediaFile := range files {
		checksum := sha256.Sum256([]byte(mediaFile.content))
		if _, err := fmt.Fprintf(&checksums, "%s  %s\n", hex.EncodeToString(checksum[:]), strings.TrimPrefix(mediaFile.name, "/")); err != nil {
			return "", 0, "", errors.Join(err, filesystem.Close(), storage.Close())
		}
	}
	files = append(files, struct {
		name    string
		content string
	}{name: "/SHA256SUMS", content: checksums.String()})
	for _, mediaFile := range files {
		file, createErr := filesystem.OpenFile(mediaFile.name, os.O_CREATE|os.O_TRUNC|os.O_RDWR)
		if createErr != nil {
			return "", 0, "", errors.Join(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU firmware media file cannot be created", Fields: []diagnostic.Field{{Label: "media file", Value: mediaFile.name}}, Cause: createErr}, filesystem.Close(), storage.Close())
		}
		if _, writeErr := io.WriteString(file, mediaFile.content); writeErr != nil {
			return "", 0, "", errors.Join(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU firmware media file cannot be written", Fields: []diagnostic.Field{{Label: "media file", Value: mediaFile.name}}, Cause: writeErr}, file.Close(), filesystem.Close(), storage.Close())
		}
		if closeErr := file.Close(); closeErr != nil {
			return "", 0, "", errors.Join(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU firmware media file cannot be closed", Fields: []diagnostic.Field{{Label: "media file", Value: mediaFile.name}}, Cause: closeErr}, filesystem.Close(), storage.Close())
		}
	}
	if err := filesystem.Close(); err != nil {
		return "", 0, "", errors.Join(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU firmware media cannot be finalized", Cause: err}, storage.Close())
	}
	if err := storage.Close(); err != nil {
		return "", 0, "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU firmware media cannot be closed", Cause: err}
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return "", 0, "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU firmware media cannot be protected", Cause: err}
	}
	file, err := os.Open(path)
	if err != nil {
		return "", 0, "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU firmware media cannot be opened", Cause: err}
	}
	hash := sha256.New()
	size, copyErr := io.Copy(hash, file)
	closeErr := file.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		return "", 0, "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU firmware media cannot be hashed", Cause: err}
	}
	cleanup = false
	return path, size, hex.EncodeToString(hash.Sum(nil)), nil
}

func (c Client) replaceVirtualMedia(ctx context.Context, path string, size int64, digest string) error {
	listed, err := c.sendMediaRequest(ctx, mediaRequest{Version: 1, Operation: "list"}, nil)
	if err != nil {
		return err
	}
	if listed.Media == nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media list response is invalid"}
	}
	for _, existing := range *listed.Media {
		if existing.Inserted {
			if _, err := c.sendMediaRequest(ctx, mediaRequest{Version: 1, Operation: "eject", MediaID: existing.ID}, nil); err != nil {
				return err
			}
		}
		if _, err := c.sendMediaRequest(ctx, mediaRequest{Version: 1, Operation: "destroy", MediaID: existing.ID}, nil); err != nil {
			return err
		}
	}
	file, err := os.Open(path)
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU firmware media cannot be opened for upload", Cause: err}
	}
	created, requestErr := c.sendMediaRequest(ctx, mediaRequest{Version: 1, Operation: "create", SizeBytes: size, SHA256: digest}, file)
	closeErr := file.Close()
	if err := errors.Join(requestErr, closeErr); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU firmware media cannot be uploaded", Cause: err}
	}
	if created.Device == nil || created.Device.ID == "" {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media create response is invalid"}
	}
	if _, err := c.sendMediaRequest(ctx, mediaRequest{Version: 1, Operation: "insert", MediaID: created.Device.ID}, nil); err != nil {
		_, cleanupErr := c.sendMediaRequest(ctx, mediaRequest{Version: 1, Operation: "destroy", MediaID: created.Device.ID}, nil)
		return errors.Join(err, cleanupErr)
	}
	return nil
}

func (c Client) sendMediaRequest(ctx context.Context, request mediaRequest, body io.Reader) (response mediaResponse, returnErr error) {
	if c.Dialer == nil {
		return mediaResponse{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media shim is unavailable"}
	}
	hostCID := c.HostCID
	if hostCID == 0 {
		hostCID = HostCID
	}
	port := c.MediaPort
	if port == 0 {
		port = MediaPort
	}
	deadline := c.requestDeadline()
	requestCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	connection, err := c.Dialer.DialContext(requestCtx, hostCID, port)
	if err != nil {
		return mediaResponse{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media socket cannot be connected", Fields: []diagnostic.Field{{Label: "host vsock endpoint", Value: fmt.Sprintf("%d:%d", hostCID, port)}}, Cause: err}
	}
	defer func() {
		if closeErr := connection.Close(); closeErr != nil {
			returnErr = errors.Join(returnErr, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media socket cannot be closed", Cause: closeErr})
		}
	}()
	if err := connection.SetDeadline(time.Now().Add(deadline)); err != nil {
		return mediaResponse{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media socket deadline cannot be set", Cause: err}
	}
	if err := json.NewEncoder(connection).Encode(request); err != nil {
		return mediaResponse{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media request cannot be sent", Cause: err}
	}
	if body != nil {
		written, err := io.Copy(connection, body)
		if err != nil {
			return mediaResponse{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media content cannot be sent", Cause: err}
		}
		if written != request.SizeBytes {
			return mediaResponse{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media content size changed during upload"}
		}
	}
	decoder := json.NewDecoder(io.LimitReader(connection, maximumMediaResponseBytes+1))
	if err := decoder.Decode(&response); err != nil {
		return mediaResponse{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media response cannot be read", Cause: err}
	}
	if decoder.InputOffset() > maximumMediaResponseBytes || response.Version != 1 {
		return mediaResponse{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media response is invalid"}
	}
	if response.Error != "" {
		return mediaResponse{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media request was rejected", Fields: []diagnostic.Field{{Label: "daemon response", Value: response.Error}}}
	}
	return response, nil
}

func (c Client) requestDeadline() time.Duration {
	if c.Deadline > 0 {
		return c.Deadline
	}
	return powerRequestTimeout
}
