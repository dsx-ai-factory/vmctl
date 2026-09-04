// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package stack

import "github.com/nvidia-dev/vmctl/internal/domain"

type Config struct {
	Version      string                   `yaml:"version"`
	Name         string                   `yaml:"name,omitempty"`
	Images       map[string]ImageConfig   `yaml:"images,omitempty"`
	Networks     map[string]NetworkConfig `yaml:"networks,omitempty"`
	VMs          map[string]VMConfig      `yaml:"vms,omitempty"`
	Source       string                   `yaml:"-"`
	SourceDigest string                   `yaml:"-"`
}

const (
	FormatVersion   = "0.1"
	FormatVersionV2 = "0.2"
	FormatVersionV3 = "0.3"
)

type ImageConfig struct {
	Build string `yaml:"build"`
}

type VMImageBuildConfig struct {
	Path string            `yaml:"path"`
	Args map[string]string `yaml:"args,omitempty"`
}

type vmImageObject struct {
	Tag   string              `yaml:"tag,omitempty"`
	Build *VMImageBuildConfig `yaml:"build"`
}

type ImageBuildDefinition struct {
	Tag       string
	Path      string
	Arguments map[string]string
}

type NetworkConfig struct {
	Name     string             `yaml:"name,omitempty"`
	MTU      int                `yaml:"mtu,omitempty"`
	External bool               `yaml:"external,omitempty"`
	Link     *NetworkLinkConfig `yaml:"link,omitempty"`
}

type NetworkLinkConfig struct {
	Interface string `yaml:"interface"`
}

// VMConfig describes a VM declared by a stack. Its stackdiff tags record the
// effect that changing each normalized field has on an existing guest: none is
// orchestration-only, reconcile has field-specific behavior, restart preserves
// the machine but recycles an active guest, and recreate requires stack teardown.
type VMConfig struct {
	Image        string                  `yaml:"-" stackdiff:"recreate"`
	ImageBuild   *VMImageBuildConfig     `yaml:"-" stackdiff:"recreate"`
	imageObject  bool                    `yaml:"-"`
	imageTagSet  bool                    `yaml:"-"`
	Arch         string                  `yaml:"arch,omitempty" stackdiff:"recreate"`
	Accelerator  string                  `yaml:"accelerator,omitempty" stackdiff:"restart"`
	CPUModel     string                  `yaml:"cpu_model,omitempty" stackdiff:"recreate"`
	SMBIOS       *SMBIOSConfig           `yaml:"smbios,omitempty" stackdiff:"recreate"`
	NICModel     string                  `yaml:"nic_model,omitempty" stackdiff:"recreate"`
	Firmware     string                  `yaml:"firmware,omitempty" stackdiff:"recreate"`
	CPUs         int                     `yaml:"cpus,omitempty" stackdiff:"restart"`
	MemoryMiB    int                     `yaml:"memory_mib,omitempty" stackdiff:"restart"`
	MaxNICSlots  *int                    `yaml:"max_nic_slots,omitempty" stackdiff:"recreate"`
	NICs         []NICConfig             `yaml:"nics,omitempty" stackdiff:"reconcile"`
	AllowEgress  bool                    `yaml:"allow_egress,omitempty" stackdiff:"recreate"`
	Publish      []PortPublicationConfig `yaml:"publish,omitempty" stackdiff:"recreate"`
	Env          map[string]EnvValue     `yaml:"env,omitempty" stackdiff:"recreate"`
	WaitReady    bool                    `yaml:"wait_ready,omitempty" stackdiff:"none"`
	ReadyTimeout string                  `yaml:"ready_timeout,omitempty" stackdiff:"none"`
	Probes       *ProbeConfig            `yaml:"probes,omitempty" stackdiff:"recreate"`
	DependsOn    []string                `yaml:"depends_on,omitempty" stackdiff:"none"`
	PowerTarget  string                  `yaml:"power_target,omitempty" stackdiff:"none"`
}

type SMBIOSConfig struct {
	Manufacturer string `yaml:"manufacturer,omitempty"`
	Product      string `yaml:"product,omitempty"`
	Serial       string `yaml:"serial,omitempty"`
}

type PortPublicationConfig struct {
	HostPort  int    `yaml:"host_port"`
	GuestPort int    `yaml:"guest_port"`
	Protocol  string `yaml:"protocol,omitempty"`
}

type NICConfig struct {
	Network string `yaml:"network"`
	IP      string `yaml:"ip,omitempty"`
	MAC     string `yaml:"mac,omitempty"`
}

type EnvValue struct {
	Value     *string         `yaml:"value,omitempty"`
	ValueFrom *EnvValueSource `yaml:"valueFrom,omitempty"`
}

type MissingEnvironmentError struct {
	Guest string
	Host  string
}

func (e *MissingEnvironmentError) Error() string { return "required environment variable is not set" }

type EnvValueSource struct {
	Env string `yaml:"env"`
}

type ProbeConfig struct {
	Override *domain.ProbeOverride `yaml:"-"`
}
