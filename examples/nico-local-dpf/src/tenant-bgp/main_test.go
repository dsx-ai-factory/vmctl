// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigureWritesTenantRouteAndExactDPUPeer(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "frr.conf")
	err := configure(context.Background(), options{
		configPath:  path,
		metadataURL: defaultMetadataURL,
		tenantASN:   defaultTenantASN,
	}, dependencies{
		runCommand: func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name != "ip" || strings.Join(args, " ") != "-4 -json route get fibmatch 169.254.169.254" {
				t.Fatalf("unexpected command: %s %s", name, strings.Join(args, " "))
			}
			return []byte(`[{"gateway":"10.123.0.2","dev":"enp0s4","prefsrc":"10.123.0.3"}]`), nil
		},
		fetchMetadata: func(_ context.Context, target string) ([]byte, error) {
			if target != "http://169.254.169.254/latest/meta-data/asn" {
				t.Fatalf("unexpected metadata URL: %s", target)
			}
			return []byte("4268060422\n"), nil
		},
		hostname: func() (string, error) { return "nico-local-dpf-host-2", nil },
		owner:    func() (int, int, error) { return os.Getuid(), os.Getgid(), nil },
	})
	if err != nil {
		t.Fatalf("configure: %v", err)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read configuration: %v", err)
	}
	configuration := string(contents)
	for _, expected := range []string{
		"router bgp 64512",
		"bgp router-id 10.123.0.3",
		"neighbor 10.123.0.2 remote-as 4268060422",
		"neighbor 10.123.0.2 description NICo-DPU-via-enp0s4",
		"network 10.123.0.3/32",
		"no bgp network import-check",
	} {
		if !strings.Contains(configuration, expected) {
			t.Errorf("configuration does not contain %q:\n%s", expected, configuration)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat configuration: %v", err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("configuration mode = %o, want 640", info.Mode().Perm())
	}
}

func TestDiscoverPreservesRouteCommandFailure(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("route lookup failed")
	_, err := discover(context.Background(), options{
		metadataURL: defaultMetadataURL,
		tenantASN:   defaultTenantASN,
	}, dependencies{
		runCommand: func(context.Context, string, ...string) ([]byte, error) {
			return nil, sentinel
		},
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("discover error = %v, want wrapped sentinel", err)
	}
}

func TestDiscoverRejectsRouteWithoutDPUIdentity(t *testing.T) {
	t.Parallel()
	_, err := discover(context.Background(), options{
		metadataURL: defaultMetadataURL,
		tenantASN:   defaultTenantASN,
	}, dependencies{
		runCommand: func(context.Context, string, ...string) ([]byte, error) {
			return []byte(`[{"dev":"enp0s4","prefsrc":"10.123.0.3"}]`), nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "invalid DPU gateway") {
		t.Fatalf("discover error = %v, want invalid DPU gateway", err)
	}
}

func TestDiscoverIgnoresMetadataICMPRedirect(t *testing.T) {
	t.Parallel()
	config, err := discover(context.Background(), options{
		metadataURL: defaultMetadataURL,
		tenantASN:   defaultTenantASN,
	}, dependencies{
		runCommand: func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name != "ip" {
				t.Fatalf("unexpected command: %s", name)
			}
			switch strings.Join(args, " ") {
			case "-4 -json route get 169.254.169.254":
				return []byte(`[{"dst":"169.254.169.254","gateway":"169.254.169.254","dev":"enp2s0","prefsrc":"10.123.0.1","cache":["redirected"],"expires":171}]`), nil
			case "-4 -json route get fibmatch 169.254.169.254":
				return []byte(`[{"dst":"default","gateway":"10.123.0.0","dev":"enp2s0","protocol":"dhcp","prefsrc":"10.123.0.1","metric":100}]`), nil
			default:
				t.Fatalf("unexpected route query: %v", args)
				return nil, errors.New("unexpected route query")
			}
		},
		fetchMetadata: func(context.Context, string) ([]byte, error) {
			return []byte("4268060422"), nil
		},
		hostname: func() (string, error) { return "tenant-host", nil },
	})
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if config.Gateway.String() != "10.123.0.0" {
		t.Fatalf("DPU BGP peer = %s, want DHCP gateway 10.123.0.0", config.Gateway)
	}
}

func TestDiscoverRejectsMetadataAsGateway(t *testing.T) {
	t.Parallel()
	_, err := discover(context.Background(), options{
		metadataURL: defaultMetadataURL,
		tenantASN:   defaultTenantASN,
	}, dependencies{
		runCommand: func(context.Context, string, ...string) ([]byte, error) {
			return []byte(`[{"gateway":"169.254.169.254","dev":"enp2s0","prefsrc":"10.123.0.1"}]`), nil
		},
		fetchMetadata: func(context.Context, string) ([]byte, error) {
			t.Fatal("metadata gateway reached BGP configuration")
			return nil, errors.New("unexpected metadata fetch")
		},
	})
	const expected = "Tenant route points to the metadata service\n  metadata address: 169.254.169.254\n  tenant interface: enp2s0\n  hint: Check that the tenant DHCP route uses the DPU tenant address as its gateway."
	if err == nil || err.Error() != expected {
		t.Fatalf("discover error = %v, want %q", err, expected)
	}
}

func TestDiscoverRejectsInvalidMetadataASN(t *testing.T) {
	t.Parallel()
	_, err := discover(context.Background(), options{
		metadataURL: defaultMetadataURL,
		tenantASN:   defaultTenantASN,
	}, dependencies{
		runCommand: func(context.Context, string, ...string) ([]byte, error) {
			return []byte(`[{"gateway":"10.123.0.0","dev":"enp0s4","prefsrc":"10.123.0.1"}]`), nil
		},
		fetchMetadata: func(context.Context, string) ([]byte, error) {
			return []byte("not-an-asn"), nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "invalid DPU ASN") {
		t.Fatalf("discover error = %v, want invalid DPU ASN", err)
	}
}
