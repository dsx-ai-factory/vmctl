// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package virsh

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	filebackend "github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/fat12"
)

const testBFCfg = `ignored=true
bfb_modify_os()
{
cat << \EOF > /mnt/etc/cloud/cloud.cfg.d/dpf.cfg
network:
  config: disabled
EOF
cat << \EOF > /mnt/var/lib/cloud/seed/nocloud-net/user-data
#cloud-config
runcmd: []
EOF
}
`

func TestDPFConfigURLAcceptsOnlyExistingRegistryArtifact(t *testing.T) {
	valid := firmwareUpdate{
		Target:           dpuOSFirmwareTarget,
		TransferProtocol: "HTTP",
		ImageURI:         "192.168.50.250:32662/bfb/??install.bfb,bfcfg/dpf-system_dpu_uid?/bfb-to-install",
	}
	got, err := dpfConfigURL(valid, "192.168.50.250")
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != "http://192.168.50.250:32662/bfb/bfcfg/dpf-system_dpu_uid" {
		t.Fatalf("configuration URL = %q", got)
	}
	for name, update := range map[string]firmwareUpdate{
		"different host":     {Target: valid.Target, TransferProtocol: "HTTP", ImageURI: "192.168.49.250/bfb/??install.bfb,bfcfg/dpu-1?/bfb-to-install"},
		"different target":   {Target: "redfish/v1/UpdateService/FirmwareInventory/BMC", TransferProtocol: "HTTP", ImageURI: valid.ImageURI},
		"different protocol": {Target: valid.Target, TransferProtocol: "HTTPS", ImageURI: valid.ImageURI},
		"path traversal":     {Target: valid.Target, TransferProtocol: "HTTP", ImageURI: "192.168.50.250/bfb/??install.bfb,bfcfg/../secret?/bfb-to-install"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := dpfConfigURL(update, "192.168.50.250"); err == nil {
				t.Fatal("invalid DPF artifact was accepted")
			}
		})
	}
}

func TestExtractDPFCloudInitRequiresExactFirmwareFiles(t *testing.T) {
	got, err := extractDPFCloudInit([]byte(testBFCfg))
	if err != nil {
		t.Fatal(err)
	}
	if got.DPFConfig != "network:\n  config: disabled\n" || got.UserData != "#cloud-config\nruncmd: []\n" {
		t.Fatalf("cloud-init = %#v", got)
	}
	for name, content := range map[string]string{
		"wrong network":   strings.Replace(testBFCfg, "config: disabled", "config: enabled", 1),
		"wrong user data": strings.Replace(testBFCfg, "#cloud-config", "not-cloud-config", 1),
		"extra file":      testBFCfg + "cat << \\EOF > /tmp/extra\ncontent\nEOF\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := extractDPFCloudInit([]byte(content)); err == nil {
				t.Fatal("invalid bf.cfg was accepted")
			}
		})
	}
}

func TestCreateDPFFirmwareMediaKeepsPayloadOwnerOnly(t *testing.T) {
	cloudInit, err := extractDPFCloudInit([]byte(testBFCfg))
	if err != nil {
		t.Fatal(err)
	}
	path, size, digest, err := createDPFFirmwareMedia([]byte(testBFCfg), cloudInit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Error(err)
		}
	})
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 || size != firmwareMediaSize || len(digest) != 64 {
		t.Fatalf("media mode/size/digest = %o/%d/%q", info.Mode().Perm(), size, digest)
	}
}

func TestClientAppliesDPFFirmwareThroughBoundMediaAndPowerAPIs(t *testing.T) {
	connections := []*recordingConnection{
		newRecordingConnection(`{"version":1,"media":[]}` + "\n"),
		newRecordingConnection(`{"version":1,"device":{"id":"media-1","size_bytes":2097152,"sha256":"digest","inserted":false}}` + "\n"),
		newRecordingConnection(`{"version":1,"device":{"id":"media-1","size_bytes":2097152,"sha256":"digest","inserted":true}}` + "\n"),
		newRecordingConnection(`{"boot_device":"disk"}` + "\n"),
		newRecordingConnection(`{"power_state":"on"}` + "\n"),
	}
	dialer := &recordingDialer{connections: connections}
	httpClient := &recordingHTTPClient{body: testBFCfg}
	client := Client{
		Dialer: dialer, HTTPClient: httpClient, AllowedFirmwareHost: "192.168.50.250", Deadline: time.Second,
	}
	_, err := client.Run(t.Context(), []string{
		"firmware-update", PowerTargetDomain, dpuOSFirmwareTarget, "HTTP",
		"192.168.50.250:32662/bfb/??install.bfb,bfcfg/dpu-1?/bfb-to-install",
	})
	if err != nil {
		t.Fatal(err)
	}
	if httpClient.url != "http://192.168.50.250:32662/bfb/bfcfg/dpu-1" {
		t.Fatalf("download URL = %q", httpClient.url)
	}
	if got := dialer.ports; len(got) != 5 || got[0] != MediaPort || got[1] != MediaPort || got[2] != MediaPort || got[3] != PowerPort || got[4] != PowerPort {
		t.Fatalf("vsock ports = %v", got)
	}

	assertMediaRequest(t, connections[0].written.Bytes(), mediaRequest{Version: 1, Operation: "list"})
	create, media := splitMediaRequest(t, connections[1].written.Bytes())
	if create.Version != 1 || create.Operation != "create" || create.SizeBytes != firmwareMediaSize || int64(len(media)) != create.SizeBytes {
		t.Fatalf("create request = %#v, payload size = %d", create, len(media))
	}
	assertMediaRequest(t, connections[2].written.Bytes(), mediaRequest{Version: 1, Operation: "insert", MediaID: "media-1"})
	assertPowerRequest(t, connections[3].written.Bytes(), powerRequest{Operation: "set_boot_device", BootDevice: "disk"})
	assertPowerRequest(t, connections[4].written.Bytes(), powerRequest{Operation: "apply", Action: "ForceRestart"})
	assertDPFMedia(t, media)
}

func assertMediaRequest(t *testing.T, raw []byte, want mediaRequest) {
	t.Helper()
	got, body := splitMediaRequest(t, raw)
	if len(body) != 0 || got != want {
		t.Fatalf("media request = %#v, body = %d bytes; want %#v", got, len(body), want)
	}
}

func splitMediaRequest(t *testing.T, raw []byte) (mediaRequest, []byte) {
	t.Helper()
	header, body, found := bytes.Cut(raw, []byte("\n"))
	if !found {
		t.Fatal("media request has no header terminator")
	}
	var request mediaRequest
	if err := json.Unmarshal(header, &request); err != nil {
		t.Fatal(err)
	}
	return request, body
}

func assertPowerRequest(t *testing.T, raw []byte, want powerRequest) {
	t.Helper()
	var got powerRequest
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("power request = %#v, want %#v", got, want)
	}
}

func assertDPFMedia(t *testing.T, content []byte) {
	t.Helper()
	path := t.TempDir() + "/dpf-media.raw"
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	storage, err := filebackend.OpenFromPath(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := storage.Close(); err != nil {
			t.Error(err)
		}
	}()
	filesystem, err := fat12.Read(storage, firmwareMediaSize, 0, 512)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(filesystem.Label()); got != firmwareMediaLabel {
		t.Fatalf("media label = %q", got)
	}
	for name, want := range map[string]string{
		"/dpf.cfg":    "network:\n  config: disabled\n",
		"/user-data":  "#cloud-config\nruncmd: []\n",
		"/meta-data":  "instance-id: nico-local-dpf-",
		"/SHA256SUMS": "dpf.cfg\n",
	} {
		file, err := filesystem.OpenFile(name, os.O_RDONLY)
		if err != nil {
			t.Fatalf("open %s: %v", name, err)
		}
		got, readErr := io.ReadAll(file)
		closeErr := file.Close()
		if err := errors.Join(readErr, closeErr); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(got), want) {
			t.Fatalf("%s = %q, want content containing %q", name, got, want)
		}
	}
}

type recordingHTTPClient struct {
	body string
	url  string
}

func (c *recordingHTTPClient) Do(request *http.Request) (*http.Response, error) {
	c.url = request.URL.String()
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Body:       io.NopCloser(strings.NewReader(c.body)),
		Header:     make(http.Header),
	}, nil
}

type recordingDialer struct {
	mu          sync.Mutex
	connections []*recordingConnection
	ports       []uint32
}

func (d *recordingDialer) DialContext(_ context.Context, _ uint32, port uint32) (net.Conn, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ports = append(d.ports, port)
	if len(d.connections) == 0 {
		return nil, errors.New("unexpected vsock connection")
	}
	connection := d.connections[0]
	d.connections = d.connections[1:]
	return connection, nil
}

type recordingConnection struct {
	response *bytes.Reader
	written  bytes.Buffer
}

func newRecordingConnection(response string) *recordingConnection {
	return &recordingConnection{response: bytes.NewReader([]byte(response))}
}

func (c *recordingConnection) Read(buffer []byte) (int, error)  { return c.response.Read(buffer) }
func (c *recordingConnection) Write(buffer []byte) (int, error) { return c.written.Write(buffer) }
func (*recordingConnection) Close() error                       { return nil }
func (*recordingConnection) LocalAddr() net.Addr                { return recordingAddress("local") }
func (*recordingConnection) RemoteAddr() net.Addr               { return recordingAddress("remote") }
func (*recordingConnection) SetDeadline(time.Time) error        { return nil }
func (*recordingConnection) SetReadDeadline(time.Time) error    { return nil }
func (*recordingConnection) SetWriteDeadline(time.Time) error   { return nil }

type recordingAddress string

func (a recordingAddress) Network() string { return "vsock" }
func (a recordingAddress) String() string  { return string(a) }
