package machinespec

import (
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/guestenv"
	vmprobe "github.com/awrenn/vm/internal/probe"
)

var ErrInvalidResources = errors.New("invalid machine resources")

func Resolve(input Input) (ResolvedMachineSpec, error) {
	intentSource := input.Source
	if intentSource == "" {
		intentSource = SourceCommand
	}
	overrideSource := input.Overrides.Source
	if overrideSource == "" {
		overrideSource = intentSource
	}
	imageSource := input.ImageSource
	if imageSource == "" {
		imageSource = intentSource
	}
	profileSource := input.ProfileSource
	if profileSource == "" {
		profileSource = intentSource
	}

	resolved := ResolvedMachineSpec{
		ID: input.ID, Name: input.Name, Stack: input.Stack,
		VsockCID: input.VsockCID, SSHUser: "vm",
		NICs:         append([]domain.MachineNIC(nil), input.NICs...),
		Publications: append([]domain.PortPublication(nil), input.Publications...),
		Provenance: Provenance{
			Fields: map[Field]Source{
				FieldIdentity: intentSource, FieldStack: intentSource,
				FieldImage: SourcePlatform, FieldProfile: SourcePlatform,
				FieldArch: SourcePlatform, FieldMachineType: SourcePlatform,
				FieldCPUModel: SourcePlatform, FieldCPUs: SourcePlatform,
				FieldMemory: SourcePlatform, FieldNICModel: SourcePlatform,
				FieldFirmware: SourcePlatform, FieldNICs: intentSource,
				FieldAllowEgress: SourcePlatform, FieldPublications: intentSource,
				FieldEnvironment: SourcePlatform, FieldBootOnceNetwork: SourcePlatform,
				FieldVsockCID: intentSource, FieldSSHUser: SourcePlatform,
				FieldProbes: SourcePlatform,
			},
			Environment: make(map[string]Source),
		},
	}
	if input.Stack == "" {
		resolved.Provenance.Fields[FieldStack] = SourcePlatform
	}
	if input.Image != nil {
		image := input.Image
		resolved.Image = ImageIdentity{ID: image.ID, Tag: image.Tag, Hash: image.Hash}
		resolved.Arch = image.Arch
		resolved.CPUs = image.CPUs
		resolved.MemoryMiB = image.MemoryMiB
		resolved.BootOnceNetwork = image.BootOnceNetwork
		resolved.SSHUser = image.SSHUser
		resolved.ImageProbes = cloneRegistration(image.Probes)
		for _, field := range []Field{FieldArch, FieldCPUs, FieldMemory, FieldBootOnceNetwork, FieldSSHUser, FieldProbes} {
			resolved.Provenance.Fields[field] = SourceImage
		}
		resolved.Provenance.Fields[FieldImage] = imageSource
	}
	if input.Profile != nil {
		profile := input.Profile
		resolved.Profile = ProfileIdentity{Name: profile.Name, Protocol: profile.Protocol, DefinitionDigest: profile.DefinitionDigest}
		resolved.Arch = profile.Arch
		resolved.MachineType = profile.MachineType
		resolved.CPUModel = profile.CPUModel
		resolved.NICModel = profile.NICModel
		resolved.Firmware = profile.Firmware
		for _, field := range []Field{FieldArch, FieldMachineType, FieldCPUModel, FieldNICModel, FieldFirmware} {
			resolved.Provenance.Fields[field] = SourceProfile
		}
		if profile.CPUs > 0 {
			resolved.CPUs = profile.CPUs
			resolved.Provenance.Fields[FieldCPUs] = SourceProfile
		}
		if profile.MemoryMiB > 0 {
			resolved.MemoryMiB = profile.MemoryMiB
			resolved.Provenance.Fields[FieldMemory] = SourceProfile
		}
		if profile.AllowEgress {
			resolved.AllowEgress = true
			resolved.Provenance.Fields[FieldAllowEgress] = SourceProfile
		}
		for name := range profile.Environment {
			resolved.Provenance.Environment[name] = SourceProfile
		}
		if len(profile.Environment) != 0 {
			resolved.Provenance.Fields[FieldEnvironment] = SourceProfile
		}
		resolved.Provenance.Fields[FieldProfile] = profileSource
		if err := ValidateProfileNICs(input.Name, profile, len(input.NICs)); err != nil {
			return ResolvedMachineSpec{}, err
		}
	}

	if input.Overrides.Arch != "" {
		resolved.Arch = input.Overrides.Arch
		resolved.Provenance.Fields[FieldArch] = overrideSource
	}
	if input.Overrides.CPUs != 0 {
		resolved.CPUs = input.Overrides.CPUs
		resolved.Provenance.Fields[FieldCPUs] = overrideSource
	}
	if input.Overrides.MemoryMiB != 0 {
		resolved.MemoryMiB = input.Overrides.MemoryMiB
		resolved.Provenance.Fields[FieldMemory] = overrideSource
	}
	if input.Overrides.AllowEgress {
		resolved.AllowEgress = true
		resolved.Provenance.Fields[FieldAllowEgress] = overrideSource
	}
	if len(input.Overrides.Environment) != 0 {
		for name := range input.Overrides.Environment {
			resolved.Provenance.Environment[name] = overrideSource
		}
		resolved.Provenance.Fields[FieldEnvironment] = overrideSource
	}
	resolved.ProbeOverride = cloneOverride(input.Overrides.ProbeOverride)
	resolved.Probes = vmprobe.Resolve(resolved.ImageProbes, resolved.ProbeOverride)
	if input.Overrides.ProbeOverride != nil {
		resolved.Provenance.Fields[FieldProbes] = overrideSource
	}

	if len(resolved.Publications) != 0 && !resolved.AllowEgress {
		return ResolvedMachineSpec{}, &diagnostic.Error{
			Code: diagnostic.CodeInvalidInput, Summary: "port publishing requires an egress NIC",
			Fields: []diagnostic.Field{{Label: "machine", Value: input.Name}},
			Hint:   "add '--allow-egress' when creating or running the machine",
		}
	}
	if resolved.CPUs < 1 || resolved.MemoryMiB < 1 {
		return ResolvedMachineSpec{}, &diagnostic.Error{
			Code: diagnostic.CodeInvalidInput, Summary: "machine resources are invalid",
			Fields: []diagnostic.Field{
				{Label: "machine", Value: input.Name},
				{Label: "resolved CPUs", Value: strconv.Itoa(resolved.CPUs)},
				{Label: "resolved memory", Value: fmt.Sprintf("%d MiB", resolved.MemoryMiB)},
				{Label: "expected", Value: "CPUs and memory greater than zero"},
			},
			Cause: ErrInvalidResources,
		}
	}
	environment, err := ResolveEnvironment(input.Profile, input.Overrides.Environment)
	if err != nil {
		return ResolvedMachineSpec{}, err
	}
	resolved.Environment = environment
	return resolved, nil
}

// ResolveEnvironment applies profile defaults and explicit overrides by name,
// then validates the effective guest environment.
func ResolveEnvironment(profile *ProfileDefaults, overrides map[string]string) (map[string]string, error) {
	resolved := make(map[string]string)
	if profile != nil {
		maps.Copy(resolved, profile.Environment)
	}
	maps.Copy(resolved, overrides)
	if err := guestenv.Validate(resolved); err != nil {
		return nil, err
	}
	return resolved, nil
}

// ValidateProfileNICs checks the attachment count before adapters perform
// later parsing or mutation, while keeping the canonical diagnostic here.
func ValidateProfileNICs(machine string, profile *ProfileDefaults, observed int) error {
	if profile == nil {
		return nil
	}
	if len(profile.NICs) == 0 {
		return nil
	}
	required := 0
	roles := make([]string, 0, len(profile.NICs))
	for _, nic := range profile.NICs {
		role := nic.Role
		if nic.Optional {
			role += " (optional)"
		} else {
			required++
		}
		roles = append(roles, role)
	}
	if observed >= required && observed <= len(profile.NICs) {
		return nil
	}
	fields := []diagnostic.Field{
		{Label: "profile", Value: profile.Name},
		{Label: "required NIC count", Value: strconv.Itoa(required)},
	}
	if required != len(profile.NICs) {
		fields = append(fields, diagnostic.Field{Label: "maximum NIC count", Value: strconv.Itoa(len(profile.NICs))})
	}
	fields = append(fields,
		diagnostic.Field{Label: "received NIC count", Value: strconv.Itoa(observed)},
		diagnostic.Field{Label: "NIC roles", Value: strings.Join(roles, ", ")},
	)
	return &diagnostic.Error{
		Code: diagnostic.CodeInvalidInput, Summary: "network attachments do not satisfy the profile",
		Fields: fields, Hint: "provide networks in profile NIC role order; omit only trailing optional roles",
	}
}

func cloneRegistration(value *domain.ProbeRegistration) *domain.ProbeRegistration {
	if value == nil {
		return nil
	}
	return &domain.ProbeRegistration{
		Version: value.Version, Readiness: cloneProbe(value.Readiness), Health: cloneProbe(value.Health),
	}
}

func cloneOverride(value *domain.ProbeOverride) *domain.ProbeOverride {
	if value == nil {
		return nil
	}
	return &domain.ProbeOverride{
		Version:   value.Version,
		Readiness: cloneProbe(value.Readiness), ReadinessDisabled: value.ReadinessDisabled,
		Health: cloneProbe(value.Health), HealthDisabled: value.HealthDisabled,
	}
}

func cloneProbe(value *domain.ProbeSpec) *domain.ProbeSpec {
	if value == nil {
		return nil
	}
	result := *value
	result.Command = append([]string(nil), value.Command...)
	result.SuccessStatuses = append([]int(nil), value.SuccessStatuses...)
	return &result
}
