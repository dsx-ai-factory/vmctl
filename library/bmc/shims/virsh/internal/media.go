// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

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
	"sync"
	"time"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
)

const (
	MediaPort                 uint32 = 4052
	ConfigMediaTarget                = "sdc"
	configMediaSerial                = "ConfigCd"
	mediaProtocolVersion             = 1
	maximumMediaResponseBytes        = 16 << 10
	maximumMediaXMLBytes             = 64 << 10
	// A daemon that predates describe accepts at most 4 GiB, and bmc-mock
	// used to stop an import after 30 seconds.
	legacyMaxUploadBytes = 4 << 30
	legacyImportTimeout  = 30 * time.Second
	// describeTimeout bounds each limits request before an import budget starts.
	describeTimeout = 5 * time.Second
	// The largest limits this shim applies. A daemon that reports more, after
	// its own ceilings are raised, still gets these instead of a refusal.
	maximumUploadBytes   = 8 << 30
	maximumImportTimeout = 30 * time.Minute
)

type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

type mediaOperation uint8

const (
	mediaList mediaOperation = iota + 1
	mediaAttach
	mediaDetach
	mediaUpdate
	mediaAttachEmpty
	mediaLimits
)

const mediaAliasPrefix = "ua-bmc-mock-vmedia-"

// renderMediaDevices renders bmc-mock's CD-ROM drives, one per target, empty.
// bmc-mock finds them in dumpxml at startup, so it does not attach them, and
// reads the inserted media from domblklist. A DPU BMC uses only ConfigCd.
func renderMediaDevices() string {
	var output strings.Builder
	output.WriteString("  <devices>\n")
	for _, target := range []string{OSMediaTarget, ConfigMediaTarget} {
		output.WriteString("    <disk type=\"file\" device=\"cdrom\">\n" +
			"      <driver name=\"qemu\" type=\"raw\"/>\n" +
			"      <target dev=\"" + target + "\" bus=\"sata\"/>\n" +
			"      <readonly/>\n" +
			"      <alias name=\"" + mediaAliasPrefix + mediaTargetSerial[target] + "\"/>\n" +
			"    </disk>\n")
	}
	output.WriteString("  </devices>\n")
	return output.String()
}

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
	Version  int            `json:"version"`
	Device   *mediaDevice   `json:"device,omitempty"`
	Media    *[]mediaDevice `json:"media,omitempty"`
	Endpoint *mediaEndpoint `json:"endpoint,omitempty"`
	Error    string         `json:"error,omitempty"`
}

// mediaEndpoint is the daemon's describe answer: its media protocol version
// and the limits it applies to this BMC.
type mediaEndpoint struct {
	ProtocolVersion int   `json:"protocol_version"`
	MaxUploadBytes  int64 `json:"max_upload_bytes"`
	ImportTimeoutMS int64 `json:"import_timeout_ms"`
}

type virtualMediaXML struct {
	XMLName xml.Name `xml:"disk"`
	Type    string   `xml:"type,attr"`
	Device  string   `xml:"device,attr"`
	Driver  struct {
		Name string `xml:"name,attr"`
		Type string `xml:"type,attr"`
	} `xml:"driver"`
	Source *struct {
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
		return "", c.importVirtualMedia(ctx, source, target)
	case mediaDetach:
		return "", c.removeVirtualMedia(ctx, command.target)
	case mediaUpdate:
		target, source, err := mediaUpdateFromXML(command.deviceXML)
		if err != nil {
			return "", err
		}
		if source == nil {
			return "", c.removeVirtualMedia(ctx, target)
		}
		return "", c.importVirtualMedia(ctx, source, target)
	case mediaAttachEmpty:
		// Both drives are always present (see renderMediaDevices), so attaching
		// an empty one changes nothing.
		target, source, err := mediaUpdateFromXML(command.deviceXML)
		if err != nil {
			return "", err
		}
		if source != nil {
			return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media attach accepts only an empty CD-ROM", Fields: []diagnostic.Field{{Label: "target", Value: target}}, Hint: "change the inserted medium with update-device"}
		}
		return "", nil
	case mediaLimits:
		endpoint, err := c.describeMedia(ctx)
		if err != nil {
			return "", err
		}
		encoded, err := json.Marshal(endpoint)
		if err != nil {
			return "", &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "BMC virtual media limits cannot be encoded", Cause: err}
		}
		return string(encoded) + "\n", nil
	default:
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media operation is invalid"}
	}
}

// describeMedia asks the daemon for the limits it applies to this BMC. It
// tries twice, so one slow answer on a busy host does not stop an insert.
func (c Client) describeMedia(ctx context.Context) (mediaEndpoint, error) {
	c.Deadline = describeTimeout
	request := mediaRequest{Version: mediaProtocolVersion, Operation: "describe"}
	response, err := c.exchangeMediaRequest(ctx, request, nil)
	if err != nil && ctx.Err() == nil {
		response, err = c.exchangeMediaRequest(ctx, request, nil)
	}
	switch {
	case err != nil:
		return mediaEndpoint{}, err
	case response.Error == "BMC virtual media operation is not supported":
		return mediaEndpoint{ProtocolVersion: mediaProtocolVersion, MaxUploadBytes: legacyMaxUploadBytes, ImportTimeoutMS: legacyImportTimeout.Milliseconds()}, nil
	case response.Error != "":
		return mediaEndpoint{}, mediaRejected(response.Error)
	}
	endpoint := response.Endpoint
	if endpoint == nil || endpoint.ProtocolVersion < mediaProtocolVersion || endpoint.MaxUploadBytes < 1 || endpoint.ImportTimeoutMS < 1 {
		return mediaEndpoint{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media describe response is invalid"}
	}
	limits := *endpoint
	limits.MaxUploadBytes = min(limits.MaxUploadBytes, maximumUploadBytes)
	limits.ImportTimeoutMS = min(limits.ImportTimeoutMS, maximumImportTimeout.Milliseconds())
	return limits, nil
}

// importVirtualMedia replaces target's medium within the daemon's import
// budget, which covers the download, upload and insert. The budget counts from
// the start of describe, so bmc-mock's watchdog, the budget plus a fixed grace,
// also covers that request.
func (c Client) importVirtualMedia(ctx context.Context, source *url.URL, target string) error {
	started := time.Now()
	endpoint, err := c.describeMedia(ctx)
	if err != nil {
		return err
	}
	budget := time.Duration(endpoint.ImportTimeoutMS) * time.Millisecond
	importCtx, cancel := context.WithDeadline(ctx, started.Add(budget))
	defer cancel()
	c.Deadline = budget
	err = c.replaceVirtualMedia(importCtx, source, target, endpoint.MaxUploadBytes)
	if err != nil && ctx.Err() == nil && errors.Is(importCtx.Err(), context.DeadlineExceeded) {
		return &diagnostic.Error{Code: diagnostic.CodeTimeout, Summary: "BMC virtual media import budget expired",
			Fields: []diagnostic.Field{{Label: "import budget", Value: budget.String()}, {Label: "setting", Value: "timeouts.virtual-media-import"}}, Cause: err}
	}
	return err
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

func mediaSourceFromXML(path string) (*url.URL, string, error) {
	device, err := readMediaXML(path)
	if err != nil {
		return nil, "", err
	}
	if device.Type != "network" || device.Device != "cdrom" || device.Driver.Name != "qemu" || device.Driver.Type != "raw" || !validMediaTarget(device.Target.Device) || device.Target.Bus != "sata" || device.ReadOnly == nil || device.Alias.Name != mediaAliasPrefix+mediaTargetSerial[device.Target.Device] {
		return nil, "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media device is not supported"}
	}
	source, err := networkMediaSource(device)
	if err != nil {
		return nil, "", err
	}
	return source, device.Target.Device, nil
}

// mediaUpdateFromXML reads the CD-ROM XML bmc-mock pipes to update-device or
// attach-device. It returns the drive's target and, when the drive holds a
// medium, its HTTP(S) source; a nil source means an empty drive (eject).
func mediaUpdateFromXML(path string) (string, *url.URL, error) {
	device, err := readMediaXML(path)
	if err != nil {
		return "", nil, err
	}
	if !validMediaTarget(device.Target.Device) || device.Alias.Name != mediaAliasPrefix+mediaTargetSerial[device.Target.Device] || device.Device != "cdrom" || device.Driver.Name != "qemu" || device.Driver.Type != "raw" || device.Target.Bus != "sata" {
		return "", nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media device is not supported"}
	}
	if device.Source == nil {
		if device.Type != "file" {
			return "", nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media device is not supported"}
		}
		return device.Target.Device, nil, nil
	}
	if device.Type != "network" {
		return "", nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media source must be an HTTP or HTTPS URL"}
	}
	source, err := networkMediaSource(device)
	if err != nil {
		return "", nil, err
	}
	return device.Target.Device, source, nil
}

func readMediaXML(path string) (device virtualMediaXML, returnErr error) {
	file, err := os.Open(path) // #nosec G304 -- bmc-mock supplies its generated temporary XML path or /dev/stdin
	if err != nil {
		return virtualMediaXML{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media XML cannot be read", Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Cause: err}
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			returnErr = errors.Join(returnErr, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media XML cannot be closed", Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Cause: closeErr})
		}
	}()
	info, err := file.Stat()
	if err != nil {
		return virtualMediaXML{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media XML cannot be inspected", Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Cause: err}
	}
	if info.Size() > maximumMediaXMLBytes {
		return virtualMediaXML{}, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media XML is too large"}
	}
	// A pipe reports size 0; the reader limit bounds it.
	decoder := xml.NewDecoder(io.LimitReader(file, maximumMediaXMLBytes+1))
	if err := decoder.Decode(&device); err != nil {
		return virtualMediaXML{}, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media XML is invalid", Cause: err}
	}
	if err := ensureXMLEOF(decoder); err != nil {
		return virtualMediaXML{}, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media XML is invalid", Cause: err}
	}
	if decoder.InputOffset() > maximumMediaXMLBytes {
		return virtualMediaXML{}, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media XML is too large"}
	}
	return device, nil
}

func networkMediaSource(device virtualMediaXML) (*url.URL, error) {
	if device.Source == nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media source is invalid"}
	}
	if device.Source.Protocol != "http" && device.Source.Protocol != "https" {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media source protocol is not supported"}
	}
	host := strings.TrimSpace(device.Source.Host.Name)
	if host == "" || strings.ContainsAny(host, "/?#@") || !strings.HasPrefix(device.Source.Name, "/") {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media source is invalid"}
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
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media source port is invalid"}
	}
	return &url.URL{Scheme: device.Source.Protocol, Host: net.JoinHostPort(host, port), Path: device.Source.Name}, nil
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

// replaceVirtualMedia downloads source, at most maximum bytes, before it
// removes target's medium, so an image the daemon would refuse keeps it.
func (c Client) replaceVirtualMedia(ctx context.Context, source *url.URL, target string, maximum int64) (returnErr error) {
	path, size, digest, err := c.downloadVirtualMedia(ctx, source, maximum)
	if err != nil {
		return err
	}
	defer func() {
		if cleanupErr := os.Remove(path); cleanupErr != nil && !errors.Is(cleanupErr, os.ErrNotExist) { // #nosec G703 -- downloadVirtualMedia returns an os.CreateTemp path, independent of the remote media filename.
			returnErr = errors.Join(returnErr, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "temporary BMC virtual media cannot be removed", Cause: cleanupErr})
		}
	}()
	unlock, err := lockMediaSlots(ctx, c.mediaSlotsFile())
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
		cleanupClient, cleanupCtx, cancel := c.cleanup(ctx)
		defer cancel()
		// Destroy first, so an insert the daemon has not run yet fails rather
		// than commits after the cleanup. The insert may also have committed
		// although its reply was lost, and the daemon refuses to destroy an
		// inserted medium, so a refused destroy is retried after an eject.
		destroy := mediaRequest{Version: mediaProtocolVersion, Operation: "destroy", MediaID: created.Device.ID}
		_, cleanupErr := cleanupClient.sendMediaRequest(cleanupCtx, destroy, nil)
		if cleanupErr != nil {
			_, ejectErr := cleanupClient.sendMediaRequest(cleanupCtx, mediaRequest{Version: mediaProtocolVersion, Operation: "eject", MediaID: created.Device.ID}, nil)
			_, destroyErr := cleanupClient.sendMediaRequest(cleanupCtx, destroy, nil)
			cleanupErr = errors.Join(ejectErr, destroyErr)
		}
		return errors.Join(err, cleanupErr)
	}
	slots[target] = created.Device.ID
	return slots.save(c.mediaSlotsFile())
}

// cleanup returns the client and context that undo a failed import. They have
// their own five seconds, so cleanup still runs after the import budget ends.
func (c Client) cleanup(ctx context.Context) (Client, context.Context, context.CancelFunc) {
	c.Deadline = 5 * time.Second
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.Deadline)
	return c, cleanupCtx, cancel
}

func (c Client) removeVirtualMedia(ctx context.Context, target string) (returnErr error) {
	unlock, err := lockMediaSlots(ctx, c.mediaSlotsFile())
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

func (c Client) downloadVirtualMedia(ctx context.Context, source *url.URL, maximum int64) (path string, size int64, digest string, returnErr error) {
	tooLarge := func(received string) error {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media is too large",
			Fields: []diagnostic.Field{{Label: "upload limit", Value: fmt.Sprintf("%d bytes", maximum)}, {Label: "received size", Value: received}},
			Hint:   "raise virtual-media.max-upload-mib in the host project's .vm.cfg; this adapter applies at most 8192 MiB"}
	}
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
	if response.ContentLength > maximum {
		return "", 0, "", tooLarge(fmt.Sprintf("%d bytes", response.ContentLength))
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
	written, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(response.Body, maximum+1))
	if err != nil {
		return "", 0, "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media cannot be downloaded", Cause: err}
	}
	if written > maximum {
		return "", 0, "", tooLarge(fmt.Sprintf("more than %d bytes", maximum))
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

func (c Client) sendMediaRequest(ctx context.Context, request mediaRequest, body io.Reader) (mediaResponse, error) {
	response, err := c.exchangeMediaRequest(ctx, request, body)
	if err == nil && response.Error != "" {
		return mediaResponse{}, mediaRejected(response.Error)
	}
	return response, err
}

func mediaRejected(reason string) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media request was rejected", Fields: []diagnostic.Field{{Label: "daemon response", Value: reason}}}
}

// exchangeMediaRequest sends one request and returns the daemon's response,
// including a rejection in its Error.
func (c Client) exchangeMediaRequest(ctx context.Context, request mediaRequest, body io.Reader) (response mediaResponse, returnErr error) {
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
	var closeOnce sync.Once
	var closeErr error
	closeConnection := func() { closeOnce.Do(func() { closeErr = connection.Close() }) }
	stop := context.AfterFunc(requestCtx, closeConnection)
	defer func() {
		stop()
		closeConnection() // sync.Once also waits for an in-flight cancellation close.
		if closeErr != nil {
			returnErr = errors.Join(returnErr, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media socket cannot be closed", Cause: closeErr})
		}
	}()
	socketDeadline, _ := requestCtx.Deadline()
	if err := connection.SetDeadline(socketDeadline); err != nil {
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
	return response, nil
}

func (c Client) requestDeadline() time.Duration {
	if c.Deadline > 0 {
		return c.Deadline
	}
	return powerRequestTimeout
}
