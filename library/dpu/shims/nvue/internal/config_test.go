// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvue

import "testing"

func TestConfigFromEnvironmentValidatesAndNormalizesRuntimeContract(t *testing.T) {
	environment := validEnvironment()
	config, err := ConfigFromEnvironment(func(name string) string { return environment[name] })
	if err != nil {
		t.Fatal(err)
	}
	if config.FabricIP.String() != "10.120.0.21" {
		t.Fatalf("fabric configuration was not preserved: %+v", config)
	}
	if len(config.FabricPeerIPs) != 2 || config.FabricPeerIPs[1].String() != "10.120.0.23" {
		t.Fatalf("fabric peers are incorrect: %+v", config.FabricPeerIPs)
	}
	if config.StateDir != defaultStateDir {
		t.Fatalf("product paths are incorrect: %+v", config)
	}
	if config.ReadyFile != defaultReadyFile || config.BehavioralReadyFile != defaultBehavioralReadyFile {
		t.Fatalf("readiness paths are incorrect: %+v", config)
	}
}

func TestConfigFromEnvironmentRejectsInvalidFabricAddress(t *testing.T) {
	environment := validEnvironment()
	environment["DPU_FABRIC_ADDRESS"] = "not-a-prefix"
	_, err := ConfigFromEnvironment(func(name string) string { return environment[name] })
	if err == nil || err.Error() != "DPU_FABRIC_ADDRESS must be an IPv4 prefix" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func validEnvironment() map[string]string {
	return map[string]string{
		"NVUE_USERNAME":       "carbide",
		"NVUE_PASSWORD":       "test-nvue",
		"DPU_FABRIC_ADDRESS":  "10.120.0.21/24",
		"DPU_FABRIC_PEER_IPS": "10.120.0.22,10.120.0.23",
	}
}
