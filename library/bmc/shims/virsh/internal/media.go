// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package virsh

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const (
	MediaPort                 uint32 = 4052
	ConfigMediaTarget                = "sdc"
	configMediaSerial                = "ConfigCd"
	mediaProtocolVersion             = 1
	maximumMediaResponseBytes        = 16 << 10
	maximumMediaXMLBytes             = 64 << 10
	maximumMediaUploadBytes   int64  = 4 << 30
)

type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

type mediaOperation uint8

const (
	mediaList mediaOperation = iota + 1
	mediaAttach
	mediaDetach
)

type mediaCommand struct {
	operation mediaOperation
	deviceXML string
	target    string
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
	Inserted  bool   `json:"inserted"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

type mediaResponse struct {
	Version int            `json:"version"`
	Device  *mediaDevice   `json:"device,omitempty"`
	Media   *[]mediaDevice `json:"media,omitempty"`
	Error   string         `json:"error,omitempty"`
}

type virtualMediaXML struct {
	XMLName xml.Name `xml:"disk"`
	Type    string   `xml:"type,attr"`
	Device  string   `xml:"device,attr"`
	Driver  struct {
		Name string `xml:"name,attr"`
		Type string `xml:"type,attr"`
	} `xml:"driver"`
	Source struct {
		Protocol string `xml:"protocol,attr"`
		Name     string `xml:"name,attr"`
		Host     struct {
			Name string `xml:"name,attr"`
			Port string `xml:"port,attr"`
		} `xml:"host"`
	} `xml:"source"`
	Target struct {
		Device string `xml:"dev,attr"`
		Bus    string `xml:"bus,attr"`
	} `xml:"target"`
	ReadOnly *struct{} `xml:"readonly"`
	Alias    struct {
		Name string `xml:"name,attr"`
	} `xml:"alias"`
}

func (c Client) runMediaCommand(ctx context.Context, command mediaCommand) (string, error) {
	switch command.operation {
	case mediaList:
		response, err := c.sendMediaRequest(ctx, mediaRequest{Version: mediaProtocolVersion, Operation: "list"}, nil)
		if err != nil {
			return "", err
		}
		if response.Media == nil {
			return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media list response is invalid"}
		}
		slots, err := loadMediaSlots(c.mediaSlotsFile())
		if err != nil {
			return "", err
		}
		return renderBlockList(*response.Media, slots), nil
	case mediaAttach:
		source, target, err := mediaSourceFromXML(command.deviceXML)
		if err != nil {
			return "", err
		}
		return "", c.replaceVirtualMedia(ctx, source, target)
	case mediaDetach:
		return "", c.removeVirtualMedia(ctx, command.target)
	default:
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media operation is invalid"}
	}
}

func renderBlockList(media []mediaDevice, slots mediaSlots) string {
	var output strings.Builder
	output.WriteString("Type Device Target Source\n")
	for _, device := range media {
		if device.Inserted {
			output.WriteString("file cdrom " + slots.targetFor(device.ID) + " vm-media://" + device.ID + "\n")
		}
	}
	return output.String()
}

func mediaSourceFromXML(path string) (source *url.URL, target string, returnErr error) {
	file, err := os.Open(path) // #nosec G304 -- bmc-mock supplies its generated temporary XML path
	if err != nil {
		return nil, "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media XML cannot be read", Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Cause: err}
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			returnErr = errors.Join(returnErr, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media XML cannot be closed", Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Cause: closeErr})
		}
	}()
	info, err := file.Stat()
	if err != nil {
		return nil, "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media XML cannot be inspected", Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Cause: err}
	}
	if info.Size() > maximumMediaXMLBytes {
		return nil, "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media XML is too large"}
	}
	decoder := xml.NewDecoder(io.LimitReader(file, maximumMediaXMLBytes+1))
	var device virtualMediaXML
	if err := decoder.Decode(&device); err != nil {
		return nil, "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media XML is invalid", Cause: err}
	}
	if err := ensureXMLEOF(decoder); err != nil {
		return nil, "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media XML is invalid", Cause: err}
	}
	if device.Type != "network" || device.Device != "cdrom" || device.Driver.Name != "qemu" || device.Driver.Type != "raw" || !validMediaTarget(device.Target.Device) || device.Target.Bus != "sata" || device.ReadOnly == nil || device.Alias.Name != "ua-bmc-mock-vmedia-"+mediaTargetSerial[device.Target.Device] {
		return nil, "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media device is not supported"}
	}
	if device.Source.Protocol != "http" && device.Source.Protocol != "https" {
		return nil, "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media source protocol is not supported"}
	}
	host := strings.TrimSpace(device.Source.Host.Name)
	if host == "" || strings.ContainsAny(host, "/?#@") || !strings.HasPrefix(device.Source.Name, "/") {
		return nil, "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media source is invalid"}
	}
	port := device.Source.Host.Port
	if port == "" {
		if device.Source.Protocol == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	portNumber, err := strconv.ParseUint(port, 10, 16)
	if err != nil || portNumber == 0 {
		return nil, "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media source port is invalid"}
	}
	return &url.URL{Scheme: device.Source.Protocol, Host: net.JoinHostPort(host, port), Path: device.Source.Name}, device.Target.Device, nil
}

func ensureXMLEOF(decoder *xml.Decoder) error {
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if characters, ok := token.(xml.CharData); ok && strings.TrimSpace(string(characters)) == "" {
			continue
		}
		if _, ok := token.(xml.Comment); ok {
			continue
		}
		return errors.New("virtual media XML contains trailing data")
	}
}

func (c Client) replaceVirtualMedia(ctx context.Context, source *url.URL, target string) (returnErr error) {
	path, size, digest, err := c.downloadVirtualMedia(ctx, source)
	if err != nil {
		return err
	}
	defer func() {
		if cleanupErr := os.Remove(path); cleanupErr != nil && !errors.Is(cleanupErr, os.ErrNotExist) { // #nosec G703 -- downloadVirtualMedia returns an os.CreateTemp path, independent of the remote media filename.
			returnErr = errors.Join(returnErr, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "temporary BMC virtual media cannot be removed", Cause: cleanupErr})
		}
	}()
	unlock, err := lockMediaSlots(c.mediaSlotsFile())
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, unlock()) }()
	listed, err := c.sendMediaRequest(ctx, mediaRequest{Version: mediaProtocolVersion, Operation: "list"}, nil)
	if err != nil {
		return err
	}
	if listed.Media == nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media list response is invalid"}
	}
	slots, err := loadMediaSlots(c.mediaSlotsFile())
	if err != nil {
		return err
	}
	// An identical retry keeps the inserted medium, and with it any pending boot
	// that names its ID.
	for _, existing := range *listed.Media {
		if existing.ID != "" && slots.targetFor(existing.ID) == target && existing.Inserted && existing.SHA256 == digest && existing.SizeBytes == size {
			slots[target] = existing.ID
			return slots.save(c.mediaSlotsFile())
		}
	}
	if err := c.removeListedVirtualMedia(ctx, slots.removable(target, *listed.Media)); err != nil {
		return err
	}
	// Record the removal before uploading the replacement, so a failed upload
	// cannot leave the record naming a destroyed medium.
	delete(slots, target)
	if err := slots.save(c.mediaSlotsFile()); err != nil {
		return err
	}
	file, err := os.Open(path) // #nosec G304,G703 -- downloadVirtualMedia returns an os.CreateTemp path containing the bounded downloaded media.
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media cannot be opened for upload", Cause: err}
	}
	created, requestErr := c.sendMediaRequest(ctx, mediaRequest{Version: mediaProtocolVersion, Operation: "create", SizeBytes: size, SHA256: digest}, file)
	closeErr := file.Close()
	if err := errors.Join(requestErr, closeErr); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media cannot be uploaded", Cause: err}
	}
	if created.Device == nil || strings.TrimSpace(created.Device.ID) == "" {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media create response is invalid"}
	}
	if _, err := c.sendMediaRequest(ctx, mediaRequest{Version: mediaProtocolVersion, Operation: "insert", MediaID: created.Device.ID}, nil); err != nil {
		_, cleanupErr := c.sendMediaRequest(ctx, mediaRequest{Version: mediaProtocolVersion, Operation: "destroy", MediaID: created.Device.ID}, nil)
		return errors.Join(err, cleanupErr)
	}
	slots[target] = created.Device.ID
	return slots.save(c.mediaSlotsFile())
}

func (c Client) removeVirtualMedia(ctx context.Context, target string) (returnErr error) {
	unlock, err := lockMediaSlots(c.mediaSlotsFile())
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, unlock()) }()
	listed, err := c.sendMediaRequest(ctx, mediaRequest{Version: mediaProtocolVersion, Operation: "list"}, nil)
	if err != nil {
		return err
	}
	if listed.Media == nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media list response is invalid"}
	}
	slots, err := loadMediaSlots(c.mediaSlotsFile())
	if err != nil {
		return err
	}
	if err := c.removeListedVirtualMedia(ctx, slots.removable(target, *listed.Media)); err != nil {
		return err
	}
	delete(slots, target)
	return slots.save(c.mediaSlotsFile())
}

func (c Client) removeListedVirtualMedia(ctx context.Context, media []mediaDevice) error {
	for _, existing := range media {
		if strings.TrimSpace(existing.ID) == "" {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media list response is invalid"}
		}
		if existing.Inserted {
			if _, err := c.sendMediaRequest(ctx, mediaRequest{Version: mediaProtocolVersion, Operation: "eject", MediaID: existing.ID}, nil); err != nil {
				return err
			}
		}
		if _, err := c.sendMediaRequest(ctx, mediaRequest{Version: mediaProtocolVersion, Operation: "destroy", MediaID: existing.ID}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (c Client) downloadVirtualMedia(ctx context.Context, source *url.URL) (path string, size int64, digest string, returnErr error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source.String(), nil)
	if err != nil {
		return "", 0, "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media download request is invalid", Cause: err}
	}
	client := c.HTTPClient
	if client == nil {
		client = &http.Client{
			Timeout: c.requestDeadline(),
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return errors.New("redirects are not permitted")
			},
		}
	}
	response, err := client.Do(request)
	if err != nil {
		return "", 0, "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media cannot be downloaded", Cause: err}
	}
	defer func() {
		if closeErr := response.Body.Close(); closeErr != nil {
			returnErr = errors.Join(returnErr, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media download cannot be closed", Cause: closeErr})
		}
	}()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return "", 0, "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media download was rejected", Fields: []diagnostic.Field{{Label: "HTTP status", Value: response.Status}}}
	}
	if response.ContentLength > maximumMediaUploadBytes {
		return "", 0, "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media is too large"}
	}
	file, err := os.CreateTemp("", "vm-bmc-media-*.img")
	if err != nil {
		return "", 0, "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "temporary BMC virtual media cannot be created", Cause: err}
	}
	temporaryPath := file.Name()
	keep := false
	closed := false
	defer func() {
		if !closed {
			if closeErr := file.Close(); closeErr != nil {
				returnErr = errors.Join(returnErr, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "temporary BMC virtual media cannot be closed", Cause: closeErr})
			}
		}
		if !keep {
			if cleanupErr := os.Remove(temporaryPath); cleanupErr != nil && !errors.Is(cleanupErr, os.ErrNotExist) {
				returnErr = errors.Join(returnErr, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "temporary BMC virtual media cannot be removed", Cause: cleanupErr})
			}
		}
	}()
	hash := sha256.New()
	written, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(response.Body, maximumMediaUploadBytes+1))
	if err != nil {
		return "", 0, "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media cannot be downloaded", Cause: err}
	}
	if written > maximumMediaUploadBytes {
		return "", 0, "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media is too large"}
	}
	if response.ContentLength >= 0 && written != response.ContentLength {
		return "", 0, "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media download is incomplete"}
	}
	if written == 0 {
		return "", 0, "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media is empty"}
	}
	if err := file.Sync(); err != nil {
		return "", 0, "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "temporary BMC virtual media cannot be finalized", Cause: err}
	}
	if closeErr := file.Close(); closeErr != nil {
		closed = true
		return "", 0, "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "temporary BMC virtual media cannot be closed", Cause: closeErr}
	}
	closed = true
	keep = true
	return temporaryPath, written, hex.EncodeToString(hash.Sum(nil)), nil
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
	if decoder.InputOffset() > maximumMediaResponseBytes || response.Version != mediaProtocolVersion {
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
