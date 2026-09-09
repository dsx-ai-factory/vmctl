// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package nvue implements the behavioral NVUE boundary used by the real NICo
// DPU agent in development environments.
package nvue

import (
	"fmt"
	"net/netip"
	"path/filepath"
	"strings"
)

const (
	defaultListenAddress       = "0.0.0.0:8765"
	defaultStateDir            = "/var/lib/nico-hardware-shim"
	defaultConfigDir           = "/etc/nico-hardware-shim"
	defaultReadyFile           = "/run/nico-hardware-shim-ready"
	defaultBehavioralReadyFile = "/run/vm-behavioral-dpu-ready"
	bridgeName                 = "br-vpc"
	hostPort                   = "host0"
	dhcpPort                   = "pf0hpf_if"
	// Keep behavioral tunnel names disjoint from interfaces owned by real HBN.
	// HBN commonly creates vxlan0 on br-hbn, while this shim owns br-vpc.
	tunnelPortPrefix           = "nico-vxlan0"
)

// Config is the complete runtime contract for the standalone shim process.
type Config struct {
	ListenAddress       string
	StateDir            string
	TLSCertFile         string
	TLSKeyFile          string
	ReadyFile           string
	BehavioralReadyFile string

	NVUEUsername  string
	NVUEPassword  string
	FabricIP      netip.Addr
	FabricPeerIPs []netip.Addr
}

// ConfigFromEnvironment loads and validates the service environment without
// retaining a reference to the caller's environment implementation.
func ConfigFromEnvironment(lookup func(string) string) (Config, error) {
	required := func(name string) (string, error) {
		value := lookup(name)
		if value == "" {
			return "", fmt.Errorf("%s is required", name)
		}
		return value, nil
	}

	values := make(map[string]string)
	for _, name := range []string{
		"NVUE_USERNAME", "NVUE_PASSWORD",
		"DPU_FABRIC_PEER_IPS", "DPU_FABRIC_ADDRESS",
	} {
		value, err := required(name)
		if err != nil {
			return Config{}, err
		}
		values[name] = value
	}

	fabricAddress, err := netip.ParsePrefix(strings.TrimSpace(values["DPU_FABRIC_ADDRESS"]))
	if err != nil || !fabricAddress.Addr().Is4() {
		return Config{}, fmt.Errorf("DPU_FABRIC_ADDRESS must be an IPv4 prefix")
	}
	fabricIP := fabricAddress.Addr()
	fabricPeerIPs, err := parseAddresses("DPU_FABRIC_PEER_IPS", values["DPU_FABRIC_PEER_IPS"])
	if err != nil {
		return Config{}, err
	}
	seenPeers := make(map[netip.Addr]struct{}, len(fabricPeerIPs))
	for _, peer := range fabricPeerIPs {
		if peer == fabricIP {
			return Config{}, fmt.Errorf("DPU_FABRIC_PEER_IPS must not contain DPU_FABRIC_IP")
		}
		if _, exists := seenPeers[peer]; exists {
			return Config{}, fmt.Errorf("DPU_FABRIC_PEER_IPS must not contain duplicates")
		}
		seenPeers[peer] = struct{}{}
	}
	stateDir := valueOrDefault(lookup("NICO_HARDWARE_SHIM_STATE_DIR"), defaultStateDir)
	configDir := valueOrDefault(lookup("NICO_HARDWARE_SHIM_CONFIG_DIR"), defaultConfigDir)
	return Config{
		ListenAddress:       valueOrDefault(lookup("NICO_HARDWARE_SHIM_LISTEN_ADDRESS"), defaultListenAddress),
		StateDir:            stateDir,
		TLSCertFile:         filepath.Join(configDir, "tls.crt"),
		TLSKeyFile:          filepath.Join(configDir, "tls.key"),
		ReadyFile:           valueOrDefault(lookup("NICO_HARDWARE_SHIM_READY_FILE"), defaultReadyFile),
		BehavioralReadyFile: valueOrDefault(lookup("NICO_HARDWARE_SHIM_BEHAVIORAL_READY_FILE"), defaultBehavioralReadyFile),

		NVUEUsername:  values["NVUE_USERNAME"],
		NVUEPassword:  values["NVUE_PASSWORD"],
		FabricIP:      fabricIP,
		FabricPeerIPs: fabricPeerIPs,
	}, nil
}

func parseAddresses(name, value string) ([]netip.Addr, error) {
	var addresses []netip.Addr
	for _, item := range strings.Split(value, ",") {
		address, err := netip.ParseAddr(strings.TrimSpace(item))
		if err != nil || !address.Is4() {
			return nil, fmt.Errorf("%s must be a comma-separated list of IPv4 addresses", name)
		}
		addresses = append(addresses, address)
	}
	return addresses, nil
}

func valueOrDefault(value, fallback string) string {
	if value = strings.TrimSpace(value); value != "" {
		return value
	}
	return fallback
}
