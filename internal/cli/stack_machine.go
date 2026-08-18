package cli

import (
	"context"
	"time"

	vmbackend "github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/lifecycle"
	"github.com/awrenn/vm/internal/machinespec"
	vmnetwork "github.com/awrenn/vm/internal/network"
	vmstack "github.com/awrenn/vm/internal/stack"
	"github.com/awrenn/vm/internal/vsock"
	profileapi "github.com/awrenn/vm/pkg/profile"
)

func (c *CLI) resolveStackMachineSpec(
	config vmstack.Config,
	name string,
	vm vmstack.VMConfig,
	machineID string,
	image *domain.Image,
	definition *profileapi.Definition,
	environment map[string]string,
) (machinespec.ResolvedMachineSpec, error) {
	nics, err := c.resolveStackMachineNICs(config, name, vm, machineID)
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
	imageSource := machinespec.SourceStack
	if vm.Image == "" {
		imageSource = machinespec.SourceProfile
	}
	return machinespec.Resolve(machinespec.Input{
		ID: machineID, Name: name, Stack: config.Name, Source: machinespec.SourceStack,
		VsockCID: vsock.CIDForID(machineID),
		Image:    image, ImageSource: imageSource,
		Profile: machineProfileDefaults(definition), ProfileSource: machinespec.SourceStack,
		NICs: nics, Publications: publications,
		Overrides: machinespec.Overrides{
			CPUs: vm.CPUs, MemoryMiB: vm.MemoryMiB, AllowEgress: vm.AllowEgress,
			Environment: environment, ProbeOverride: probeOverride, Source: machinespec.SourceStack,
		},
	})
}

func (c *CLI) resolveStackMachineNICs(config vmstack.Config, machineName string, vm vmstack.VMConfig, machineID string) ([]domain.MachineNIC, error) {
	nics := make([]domain.MachineNIC, 0, len(vm.NICs))
	attached := make(map[string]struct{}, len(vm.NICs))
	for _, requested := range vm.NICs {
		networkName := stackNICNetworkName(requested.Network, config.Networks)
		if _, duplicate := attached[networkName]; duplicate {
			return nil, &diagnostic.Error{
				Code: diagnostic.CodeInvalidInput, Summary: "network is attached more than once",
				Fields: []diagnostic.Field{{Label: "machine", Value: machineName}, {Label: "network", Value: networkName}},
				Hint:   "specify each network only once",
			}
		}
		network, err := vmnetwork.Resolve(c.Store, networkName)
		if err != nil {
			return nil, err
		}
		mac := vmnetwork.MACForAttachment(machineID, network.ID)
		if requested.MAC != "" {
			mac, err = requestedMAC(requested.MAC, machineID)
			if err != nil {
				return nil, err
			}
		}
		nics = append(nics, domain.MachineNIC{
			NetworkID: network.ID, NetworkName: network.Name, MAC: mac, IP: requested.IP,
		})
		attached[networkName] = struct{}{}
	}
	return nics, nil
}

func (c *CLI) createStackMachine(spec machinespec.ResolvedMachineSpec, image *domain.Image, waitReady bool) (domain.Machine, error) {
	if waitReady && c.Ready == nil && (spec.Probes == nil || spec.Probes.Readiness == nil) {
		return domain.Machine{}, &diagnostic.Error{
			Code: diagnostic.CodeInvalidInput, Summary: "machine cannot wait for a disabled readiness probe",
			Fields: []diagnostic.Field{{Label: "machine", Value: spec.Name}, {Label: "image", Value: spec.Image.Tag}},
			Hint:   "enable the readiness probe or omit '--wait-ready'",
		}
	}
	machine := machineFromResolvedSpec(spec, time.Now().UTC())
	service := lifecycle.Service{Store: c.Store, Backend: c.Backend, Network: c.Network}
	creator := lifecycle.NewCreationService(c.Store, c.Disk, service)
	request := lifecycle.CreationRequest{
		Machine: machine, Image: image, Start: true,
		StartOptions: vmbackend.StartOptions{WaitForCloudInit: waitReady},
	}
	plan, err := creator.PlanCreation(request)
	if err != nil {
		return domain.Machine{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return creator.ApplyCreation(ctx, plan, request)
}

func stackMachineDriftLabel(field machinespec.Field) string {
	switch field {
	case machinespec.FieldIdentity, machinespec.FieldStack:
		return "machine configuration"
	case machinespec.FieldImage:
		return "image"
	case machinespec.FieldProfile:
		return "profile"
	case machinespec.FieldProfileDefinition:
		return "profile definition"
	case machinespec.FieldArch:
		return "architecture"
	case machinespec.FieldMachineType:
		return "machine type"
	case machinespec.FieldCPUModel:
		return "CPU model"
	case machinespec.FieldCPUs:
		return "CPU count"
	case machinespec.FieldMemory:
		return "memory"
	case machinespec.FieldNICModel:
		return "NIC model"
	case machinespec.FieldFirmware:
		return "firmware"
	case machinespec.FieldNICs:
		return "network configuration"
	case machinespec.FieldAllowEgress:
		return "egress configuration"
	case machinespec.FieldPublications:
		return "port publications"
	case machinespec.FieldEnvironment:
		return "environment"
	case machinespec.FieldBootOnceNetwork, machinespec.FieldSSHUser:
		return "image configuration"
	case machinespec.FieldProbes:
		return "probe configuration"
	default:
		return string(field)
	}
}
