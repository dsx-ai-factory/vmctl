package cli

import (
	"maps"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/machinespec"
	profileapi "github.com/awrenn/vm/pkg/profile"
)

func machineProfileDefaults(definition *profileapi.Definition) *machinespec.ProfileDefaults {
	if definition == nil {
		return nil
	}
	nics := make([]machinespec.ProfileNIC, len(definition.NICs))
	for index, nic := range definition.NICs {
		nics[index] = machinespec.ProfileNIC{Role: nic.Role, Optional: nic.Optional}
	}
	return &machinespec.ProfileDefaults{
		Name: definition.Name, Protocol: definition.ProtocolVersion,
		DefinitionDigest: definition.DefinitionDigest,
		Arch:             definition.Arch, MachineType: definition.MachineType,
		CPUModel: definition.CPUModel, CPUs: definition.CPUs, MemoryMiB: definition.MemoryMiB,
		NICModel: definition.NICModel, Firmware: definition.Firmware,
		NICs: nics, AllowEgress: definition.AllowEgress,
		Environment: maps.Clone(definition.Environment),
	}
}

func machineFromResolvedSpec(spec machinespec.ResolvedMachineSpec, createdAt time.Time) domain.Machine {
	return domain.Machine{
		ID: spec.ID, Name: spec.Name, Stack: spec.Stack,
		Image: spec.Image.Tag, BackingImageID: spec.Image.ID, BackingImageHash: spec.Image.Hash,
		Profile: spec.Profile.Name, ProfileProtocol: spec.Profile.Protocol,
		ProfileDefinitionDigest: spec.Profile.DefinitionDigest,
		Arch:                    spec.Arch, MachineType: spec.MachineType, CPUModel: spec.CPUModel,
		CPUs: spec.CPUs, MemoryMiB: spec.MemoryMiB, NICModel: spec.NICModel, Firmware: spec.Firmware,
		NICs:        append([]domain.MachineNIC(nil), spec.NICs...),
		AllowEgress: spec.AllowEgress, Publications: append([]domain.PortPublication(nil), spec.Publications...),
		Env: maps.Clone(spec.Environment), BootOnceNetwork: spec.BootOnceNetwork,
		VsockCID: spec.VsockCID, SSHUser: spec.SSHUser,
		ImageProbes: spec.ImageProbes, ProbeOverride: spec.ProbeOverride, Probes: spec.Probes,
		State: domain.MachineStopped, CreatedAt: createdAt,
	}
}

func machineIntentSource(stack string) machinespec.Source {
	if stack != "" {
		return machinespec.SourceStack
	}
	return machinespec.SourceCommand
}
