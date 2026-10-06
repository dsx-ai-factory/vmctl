// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mlx5_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/devicecore"
	"github.com/nvidia-dev/vmctl/internal/devicecore/transport"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

// Exercise the production setup and its VPD callback through the shared library,
// authenticated peers, and the VMD filesystem, without a guest or a hypervisor.
func testNativeVPD(t *testing.T, library string, descriptor domain.DeviceDescriptor) {
	t.Helper()
	directory := t.TempDir()
	ports := []string{"host", "dpu", "server"}
	if _, exists := descriptor.Ports["server"]; !exists {
		ports = []string{"host", "dpu"}
		if _, dual := descriptor.Ports["dpu-b"]; dual {
			ports = []string{"host", "dpu-b", "dpu"}
		}
	}
	authorityIndex := len(ports) - 1
	identities := make([]transport.Config, len(ports))
	configs := make([]devicecore.Configuration, len(ports))
	for i, port := range ports {
		identities[i] = nativeTestIdentity(t, port)
		endpoint := descriptor.Ports[port]
		configs[i] = devicecore.Configuration{Configuration: transport.Configuration{Port: port}, Interface: &endpoint}
	}
	for i := range authorityIndex {
		client, server := identities[i], identities[authorityIndex]
		client.PeerID, client.PeerCertificate = server.BindingID, server.Certificate
		server.PeerID, server.PeerCertificate = client.BindingID, client.Certificate
		address := "@mlx5-vpd-test-" + rand.Text()
		client.Network, client.Address = "unix", address
		server.Network, server.Address, server.Server = "unix", address, true
		configs[i].Peers = []transport.PeerConfig{{Port: ports[authorityIndex], Transport: client}}
		configs[authorityIndex].Peers = append(configs[authorityIndex].Peers, transport.PeerConfig{Port: ports[i], Transport: server})
	}
	configs[authorityIndex].Filesystem = filepath.Join(directory, "state")
	if err := os.Mkdir(configs[authorityIndex].Filesystem, 0700); err != nil {
		t.Fatal(err)
	}
	args := []string{library, strconv.FormatUint(uint64(descriptor.Ports["host"].PCIROMBytes), 10)}
	for i, config := range configs {
		data, err := json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(directory, ports[i]+".json")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		args = append(args, path)
	}
	probe := filepath.Join(directory, "vpd-probe")
	if err := subprocess.Run(t.Context(), subprocess.Spec{Operation: "compile mlx5 VPD probe", Executable: "cc", Arguments: []string{"-Wall", "-Wextra", "-Werror", "-o", probe, "testdata/vpd.c", "-ldl"}, CaptureOutput: true}); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := subprocess.Run(t.Context(), subprocess.Spec{Operation: "exercise shared mlx5 VPD", Executable: probe, Arguments: args, Stderr: &output, CaptureOutput: true}); err != nil {
		t.Fatalf("%v\n%s", err, output.String())
	}
}

func nativeTestIdentity(t *testing.T, port string) transport.Config {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := rand.Text()
	certificate := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: id}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, certificate, certificate, public, private)
	if err != nil {
		t.Fatal(err)
	}
	key, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return transport.Config{Version: 1, BindingID: id, Port: port, Certificate: der, PrivateKey: key}
}
