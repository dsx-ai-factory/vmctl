// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/machinespec"
	vmnetwork "github.com/awrenn/vm/internal/network"
	vmstack "github.com/awrenn/vm/internal/stack"
	"github.com/awrenn/vm/internal/vsock"
)

func (c *CLI) resolveStackMachineSpec(
	ctx context.Context,
	config vmstack.Config,
	name string,
	vm vmstack.VMConfig,
	machineID string,
	image *domain.Image,
	environment map[string]string,
	networks map[string]domain.Network,
) (machinespec.ResolvedMachineSpec, error) {
	nics, err := c.resolveStackMachineNICs(ctx, config, name, vm, machineID, networks)
	if err != nil {
		return machinespec.ResolvedMachineSpec{}, err
	}
	publications := make([]domain.PortPublication, len(vm.Publish))
	for index, publication := range vm.Publish {
		publications[index] = domain.PortPublication{
			ListenAddress: "127.0.0.1", HostPort: publication.HostPort,
			GuestPort: publication.GuestPort, Protocol: publication.Protocol,
		}
	}
	var probeOverride *domain.ProbeOverride
	if vm.Probes != nil {
		probeOverride = vm.Probes.Override
	}
	maxNICSlots := 0
	if vm.MaxNICSlots != nil {
		maxNICSlots = *vm.MaxNICSlots
	}
	smbios := vmstack.SMBIOSConfig{}
	if vm.SMBIOS != nil {
		smbios = *vm.SMBIOS
	}
	return machinespec.Resolve(machinespec.Input{
		ID: machineID, Name: name, Stack: config.Name, Source: machinespec.SourceStack,
		VsockCID: vsock.CIDForID(machineID), HostArchitecture: c.HostArchitecture,
		Image: image, ImageSource: machinespec.SourceStack,
		NICs: nics, Publications: publications,
		Overrides: machinespec.Overrides{
			Arch: vm.Arch, NICModel: vm.NICModel, SMBIOSManufacturer: smbios.Manufacturer, SMBIOSProduct: smbios.Product, SMBIOSSerial: smbios.Serial, Firmware: vm.Firmware, CPUs: vm.CPUs, MemoryMiB: vm.MemoryMiB,
			MaxNICSlots: maxNICSlots, MaxNICSlotsSet: vm.MaxNICSlots != nil, AllowEgress: vm.AllowEgress,
			Environment: environment, ProbeOverride: probeOverride, Source: machinespec.SourceStack,
		},
	})
}

func (c *CLI) resolveStackMachineNICs(ctx context.Context, config vmstack.Config, machineName string, vm vmstack.VMConfig, machineID string, networks map[string]domain.Network) ([]domain.MachineNIC, error) {
	nics := make([]domain.MachineNIC, 0, len(vm.NICs))
	attached := make(map[string]struct{}, len(vm.NICs))
	for _, requested := range vm.NICs {
		networkName := vmstack.NICNetworkName(requested.Network, config.Networks)
		if _, duplicate := attached[networkName]; duplicate {
			return nil, &diagnostic.Error{
				Code: diagnostic.CodeInvalidInput, Summary: "network is attached more than once",
				Fields: []diagnostic.Field{{Label: "machine", Value: machineName}, {Label: "network", Value: networkName}},
				Hint:   "specify each network only once",
			}
		}
		network, resolved := networks[networkName]
		if !resolved {
			var err error
			network, err = vmnetwork.Resolve(ctx, c.Store, networkName)
			if err != nil {
				return nil, err
			}
		}
		mac := vmnetwork.MACForAttachment(machineID, network.ID)
		if requested.MAC != "" {
			requestedValue, err := requestedMAC(requested.MAC, machineID)
			if err != nil {
				return nil, err
			}
			mac = requestedValue
		}
		nics = append(nics, domain.MachineNIC{
			NetworkID: network.ID, NetworkName: network.Name, MAC: mac, IP: requested.IP,
		})
		attached[networkName] = struct{}{}
	}
	return nics, nil
}
