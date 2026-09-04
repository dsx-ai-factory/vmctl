// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package stack

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nvidia-dev/vmctl/internal/acceleration"
	"github.com/nvidia-dev/vmctl/internal/architecture"
	vmbuild "github.com/nvidia-dev/vmctl/internal/build"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/guestenv"
	vmimage "github.com/nvidia-dev/vmctl/internal/image"
	vmprobe "github.com/nvidia-dev/vmctl/internal/probe"
	vmvolume "github.com/nvidia-dev/vmctl/internal/volume"
	"gopkg.in/yaml.v3"
)

type Config struct {
	Version      string                   `yaml:"version"`
	Name         string                   `yaml:"name,omitempty"`
	Images       map[string]ImageConfig   `yaml:"images,omitempty"`
	Networks     map[string]NetworkConfig `yaml:"networks,omitempty"`
	Volumes      map[string]VolumeConfig  `yaml:"volumes,omitempty"`
	VMs          map[string]VMConfig      `yaml:"vms,omitempty"`
	Source       string                   `yaml:"-"`
	SourceDigest string                   `yaml:"-"`
}

const (
	FormatVersion   = "0.1"
	FormatVersionV2 = "0.2"
	FormatVersionV3 = "0.3"
	FormatVersionV4 = "0.4"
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

var yamlLine = regexp.MustCompile(`\bline ([0-9]+)\b`)

type NetworkConfig struct {
	Name     string             `yaml:"name,omitempty"`
	MTU      int                `yaml:"mtu,omitempty"`
	External bool               `yaml:"external,omitempty"`
	Link     *NetworkLinkConfig `yaml:"link,omitempty"`
}

type NetworkLinkConfig struct {
	Interface string `yaml:"interface"`
}

type VolumeConfig struct {
	Size      string `yaml:"size"`
	SizeBytes int64  `yaml:"-"`
}

func (v VolumeConfig) sizeInBytes() (int64, error) {
	size, err := vmvolume.ParseSize(v.Size)
	if err != nil {
		return 0, err
	}
	if v.SizeBytes != 0 && v.SizeBytes != size {
		return 0, errors.New("normalized size is inconsistent")
	}
	return size, nil
}

type VMVolumeConfig struct {
	Source   string `yaml:"source"`
	ReadOnly bool   `yaml:"read_only,omitempty"`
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
	Volumes      []VMVolumeConfig        `yaml:"volumes,omitempty" stackdiff:"recreate"`
	AllowEgress  bool                    `yaml:"allow_egress,omitempty" stackdiff:"recreate"`
	Publish      []PortPublicationConfig `yaml:"publish,omitempty" stackdiff:"recreate"`
	Env          map[string]EnvValue     `yaml:"env,omitempty" stackdiff:"recreate"`
	WaitReady    bool                    `yaml:"wait_ready,omitempty" stackdiff:"none"`
	ReadyTimeout string                  `yaml:"ready_timeout,omitempty" stackdiff:"none"`
	Probes       *ProbeConfig            `yaml:"probes,omitempty" stackdiff:"recreate"`
	DependsOn    []string                `yaml:"depends_on,omitempty" stackdiff:"none"`
	PowerTarget  string                  `yaml:"power_target,omitempty" stackdiff:"none"`
}

func (vm *VMConfig) UnmarshalYAML(node *yaml.Node) error {
	type plainVMConfig VMConfig
	type wire struct {
		plainVMConfig `yaml:",inline"`
		Image         yaml.Node `yaml:"image"`
	}
	data, err := yaml.Marshal(node)
	if err != nil {
		return err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var decoded wire
	if err := decoder.Decode(&decoded); err != nil {
		message := strings.ReplaceAll(err.Error(), "stack.wire", "stack.VMConfig")
		return errors.New(offsetYAMLLines(message, node.Line-1))
	}
	result := VMConfig(decoded.plainVMConfig)
	switch decoded.Image.Kind {
	case 0:
	case yaml.ScalarNode:
		if decoded.Image.Tag != "!!str" {
			return fmt.Errorf("line %d: field %q must be a string or build mapping", decoded.Image.Line, "image")
		}
		result.Image = decoded.Image.Value
	case yaml.MappingNode:
		result.imageObject = true
		for index := 0; index+1 < len(decoded.Image.Content); index += 2 {
			if decoded.Image.Content[index].Value == "tag" {
				result.imageTagSet = true
				break
			}
		}
		imageData, err := yaml.Marshal(&decoded.Image)
		if err != nil {
			return err
		}
		imageDecoder := yaml.NewDecoder(bytes.NewReader(imageData))
		imageDecoder.KnownFields(true)
		var image vmImageObject
		if err := imageDecoder.Decode(&image); err != nil {
			return errors.New(offsetYAMLLines(err.Error(), decoded.Image.Line-1))
		}
		result.Image = image.Tag
		result.ImageBuild = image.Build
	default:
		return fmt.Errorf("line %d: field %q must be a string or build mapping", decoded.Image.Line, "image")
	}
	*vm = result
	return nil
}

func offsetYAMLLines(message string, offset int) string {
	if offset == 0 {
		return message
	}
	return yamlLine.ReplaceAllStringFunc(message, func(match string) string {
		parts := strings.Split(match, " ")
		line, err := strconv.Atoi(parts[1])
		if err != nil {
			return match
		}
		return "line " + strconv.Itoa(line+offset)
	})
}

func (vm VMConfig) MarshalYAML() (any, error) {
	type plainVMConfig VMConfig
	type wire struct {
		plainVMConfig `yaml:",inline"`
		Image         any `yaml:"image,omitempty"`
	}
	image := any(vm.Image)
	if vm.imageObject || vm.ImageBuild != nil {
		image = vmImageObject{Tag: vm.Image, Build: vm.ImageBuild}
	}
	return wire{plainVMConfig: plainVMConfig(vm), Image: image}, nil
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

func (v *EnvValue) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return errors.New("environment value must be a value/valueFrom mapping")
	}
	type wire EnvValue
	data, err := yaml.Marshal(node)
	if err != nil {
		return err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var decoded wire
	if err := decoder.Decode(&decoded); err != nil {
		return err
	}
	*v = EnvValue(decoded)
	if (v.Value == nil) == (v.ValueFrom == nil) {
		return errors.New("environment value must set exactly one of value or valueFrom")
	}
	if v.ValueFrom != nil && strings.TrimSpace(v.ValueFrom.Env) == "" {
		return errors.New("environment valueFrom.env must not be empty")
	}
	return nil
}

func (v EnvValue) MarshalYAML() (any, error) {
	type wire EnvValue
	return wire(v), nil
}

func (vm VMConfig) ResolveEnv(lookup func(string) (string, bool)) (map[string]string, error) {
	resolved := make(map[string]string, len(vm.Env))
	for name, configured := range vm.Env {
		if configured.Value != nil {
			resolved[name] = *configured.Value
			continue
		}
		if configured.ValueFrom == nil {
			return nil, fmt.Errorf("env %q must set exactly one of value or valueFrom", name)
		}
		value, ok := lookup(configured.ValueFrom.Env)
		if !ok {
			return nil, &MissingEnvironmentError{Guest: name, Host: configured.ValueFrom.Env}
		}
		resolved[name] = value
	}
	if err := guestenv.Validate(resolved); err != nil {
		return nil, err
	}
	return resolved, nil
}

type ProbeConfig struct {
	Override *domain.ProbeOverride `yaml:"-"`
}

func (c *ProbeConfig) UnmarshalYAML(node *yaml.Node) error {
	data, err := yaml.Marshal(node)
	if err != nil {
		return err
	}
	c.Override, err = vmprobe.DecodeOverride(data)
	return err
}

func (c ProbeConfig) MarshalYAML() (any, error) {
	if c.Override == nil {
		return nil, nil
	}
	result := map[string]any{"version": c.Override.Version}
	if c.Override.ReadinessDisabled {
		result["readiness"] = "disabled"
	} else if c.Override.Readiness != nil {
		result["readiness"] = c.Override.Readiness
	}
	if c.Override.HealthDisabled {
		result["health"] = "disabled"
	} else if c.Override.Health != nil {
		result["health"] = c.Override.Health
	}
	return result, nil
}

func Load(path string) (Config, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return Config{}, stackPathError(path, err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return Config{}, stackFileAccessError(abs, err)
	}
	if !info.Mode().IsRegular() {
		return Config{}, stackFileTypeError(abs, info)
	}
	data, err := os.ReadFile(abs) // #nosec G304 -- reading the user-selected stack file is the purpose of this loader
	if err != nil {
		return Config{}, stackFileAccessError(abs, err)
	}
	config, err := decode(abs, data)
	if err != nil {
		return Config{}, invalidStackFileError(abs, err)
	}
	return config, nil
}

func decode(abs string, data []byte) (Config, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return Config{}, err
	}
	if err := rejectAliases(&document); err != nil {
		return Config{}, err
	}
	declaredVersion, versionDeclared, err := declaredStackVersion(&document)
	if err != nil {
		return Config{}, err
	}
	if err := validateSMBIOSMappings(&document); err != nil {
		return Config{}, err
	}
	if err := validateNetworkLinkMappings(&document); err != nil {
		return Config{}, err
	}
	if err := rejectCoercedStrings(&document); err != nil {
		return Config{}, err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var config Config
	if err := decoder.Decode(&config); err != nil {
		return Config{}, err
	}
	if versionDeclared {
		config.Version = declaredVersion
	} else {
		config.Version = FormatVersion
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return Config{}, errors.New("stack config contains multiple YAML documents")
		}
		return Config{}, err
	}
	config.Source = abs
	config.SourceDigest = ManifestDigest(data)
	base := filepath.Dir(abs)
	if config.Name == "" {
		config.Name = filepath.Base(base)
	}
	for tag, image := range config.Images {
		image.Build = resolvePath(base, image.Build)
		config.Images[tag] = image
	}
	for name, network := range config.Networks {
		if network.MTU == 0 && !network.External {
			network.MTU = 1500
		}
		config.Networks[name] = network
	}
	for name, configured := range config.Volumes {
		configured.SizeBytes, err = vmvolume.ParseSize(configured.Size)
		if err != nil {
			return Config{}, fmt.Errorf("volume %q: %w", name, err)
		}
		config.Volumes[name] = configured
	}
	for name, vm := range config.VMs {
		if vm.ImageBuild != nil {
			vm.ImageBuild.Path = resolvePath(base, vm.ImageBuild.Path)
			if vm.Image == "" && !vm.imageTagSet {
				vm.Image = config.Name + "/" + name
			}
		}
		if vm.Arch != "" {
			selectedArchitecture, archErr := architecture.Selection(vm.Arch)
			if archErr != nil {
				return Config{}, fmt.Errorf("VM %q architecture: %w", name, archErr)
			}
			vm.Arch = selectedArchitecture
		}
		if vm.Accelerator != "" {
			selectedAccelerator, acceleratorErr := acceleration.Parse(vm.Accelerator)
			if acceleratorErr != nil {
				return Config{}, fmt.Errorf("VM %q accelerator: %w", name, acceleratorErr)
			}
			vm.Accelerator = string(selectedAccelerator)
		}
		if vm.Firmware != "" {
			vm.Firmware = resolvePath(base, vm.Firmware)
		}
		if len(vm.NICs) == 0 {
			vm.NICs = []NICConfig{{Network: "default"}}
		}
		for index := range vm.NICs {
			nic := &vm.NICs[index]
			if nic.IP != "" {
				prefix, parseErr := netip.ParsePrefix(nic.IP)
				if parseErr != nil {
					return Config{}, fmt.Errorf("VM %q NIC %q has invalid IP %q: %w", name, nic.Network, nic.IP, parseErr)
				}
				nic.IP = prefix.String()
			}
			if nic.MAC != "" {
				parsed, parseErr := net.ParseMAC(nic.MAC)
				if parseErr != nil || len(parsed) != 6 {
					return Config{}, fmt.Errorf("VM %q NIC %q has invalid MAC %q", name, nic.Network, nic.MAC)
				}
				if parsed[0]&1 != 0 {
					return Config{}, fmt.Errorf("VM %q NIC %q has multicast MAC %q", name, nic.Network, nic.MAC)
				}
				nic.MAC = parsed.String()
			}
		}
		if vm.WaitReady && vm.ReadyTimeout == "" {
			vm.ReadyTimeout = "30m"
		}
		for index := range vm.Publish {
			if vm.Publish[index].Protocol == "" {
				vm.Publish[index].Protocol = "tcp"
			}
		}
		sort.Slice(vm.Publish, func(i, j int) bool {
			if vm.Publish[i].Protocol != vm.Publish[j].Protocol {
				return vm.Publish[i].Protocol < vm.Publish[j].Protocol
			}
			return vm.Publish[i].HostPort < vm.Publish[j].HostPort
		})
		config.VMs[name] = vm
	}
	if err := config.Validate(); err != nil {
		return Config{}, err
	}
	return config, nil
}

// ManifestDigest returns the stable content identity recorded for an accepted
// stack manifest.
func ManifestDigest(data []byte) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256(data))
}

func declaredStackVersion(document *yaml.Node) (string, bool, error) {
	if document.Kind != yaml.DocumentNode || len(document.Content) == 0 {
		return "", false, nil
	}
	root := document.Content[0]
	if root.Kind != yaml.MappingNode {
		return "", false, nil
	}
	for index := 0; index+1 < len(root.Content); index += 2 {
		key, value := root.Content[index], root.Content[index+1]
		if key.Value != "version" {
			continue
		}
		if value.Kind != yaml.ScalarNode || value.Tag != "!!str" {
			return "", true, fmt.Errorf("line %d: field %q must be a string", value.Line, "version")
		}
		if !supportedFormatVersion(value.Value) {
			return "", true, fmt.Errorf("line %d: stack format version %q is unsupported; supported versions are %s", value.Line, value.Value, supportedFormatVersionsDescription())
		}
		return value.Value, true, nil
	}
	return "", false, nil
}

func supportedFormatVersion(version string) bool {
	return version == FormatVersion || version == FormatVersionV2 || version == FormatVersionV3 || version == FormatVersionV4
}

func supportedFormatVersionsDescription() string {
	return fmt.Sprintf("%q, %q, %q, and %q", FormatVersion, FormatVersionV2, FormatVersionV3, FormatVersionV4)
}

func resolvePath(base, path string) string {
	if path == "" || filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Clean(filepath.Join(base, path))
}

func rejectAliases(node *yaml.Node) error {
	if node.Kind == yaml.AliasNode || node.Anchor != "" {
		return fmt.Errorf("line %d: YAML aliases and anchors are not supported", node.Line)
	}
	for _, child := range node.Content {
		if err := rejectAliases(child); err != nil {
			return err
		}
	}
	return nil
}

func validateSMBIOSMappings(document *yaml.Node) error {
	if document.Kind != yaml.DocumentNode || len(document.Content) == 0 {
		return nil
	}
	root := document.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil
	}
	for index := 0; index+1 < len(root.Content); index += 2 {
		if root.Content[index].Value != "vms" {
			continue
		}
		vms := root.Content[index+1]
		if vms.Kind != yaml.MappingNode {
			return nil
		}
		for vmIndex := 0; vmIndex+1 < len(vms.Content); vmIndex += 2 {
			name, vm := vms.Content[vmIndex].Value, vms.Content[vmIndex+1]
			if vm.Kind != yaml.MappingNode {
				continue
			}
			for fieldIndex := 0; fieldIndex+1 < len(vm.Content); fieldIndex += 2 {
				if vm.Content[fieldIndex].Value != "smbios" {
					continue
				}
				value := vm.Content[fieldIndex+1]
				if value.Tag == "!!null" || value.Kind == yaml.MappingNode && len(value.Content) == 0 {
					return fmt.Errorf("line %d: VM %q smbios must set at least one of manufacturer, product, or serial", value.Line, name)
				}
			}
		}
	}
	return nil
}

func validateNetworkLinkMappings(document *yaml.Node) error {
	if document.Kind != yaml.DocumentNode || len(document.Content) == 0 {
		return nil
	}
	root := document.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil
	}
	for index := 0; index+1 < len(root.Content); index += 2 {
		if root.Content[index].Value != "networks" {
			continue
		}
		networks := root.Content[index+1]
		if networks.Kind != yaml.MappingNode {
			return nil
		}
		for networkIndex := 0; networkIndex+1 < len(networks.Content); networkIndex += 2 {
			name, network := networks.Content[networkIndex].Value, networks.Content[networkIndex+1]
			if network.Kind != yaml.MappingNode {
				continue
			}
			for fieldIndex := 0; fieldIndex+1 < len(network.Content); fieldIndex += 2 {
				if network.Content[fieldIndex].Value != "link" {
					continue
				}
				value := network.Content[fieldIndex+1]
				if value.Kind != yaml.MappingNode {
					return fmt.Errorf("line %d: network %q link must be a mapping", value.Line, name)
				}
			}
		}
	}
	return nil
}

func rejectCoercedStrings(node *yaml.Node) error {
	stringFields := map[string]bool{
		"name": true, "tag": true, "path": true, "size": true, "source": true,
		"build": true, "image": true, "network": true, "interface": true,
		"ip": true, "mac": true, "arch": true, "accelerator": true, "cpu_model": true, "nic_model": true, "manufacturer": true, "product": true, "serial": true, "firmware": true, "ready_timeout": true, "segment": true, "power_target": true,
	}
	if node.Kind == yaml.MappingNode {
		for index := 0; index+1 < len(node.Content); index += 2 {
			key, value := node.Content[index], node.Content[index+1]
			if stringFields[key.Value] && value.Kind == yaml.ScalarNode && value.Tag != "!!str" {
				return fmt.Errorf("line %d: field %q must be a string", value.Line, key.Value)
			}
			if key.Value == "depends_on" && value.Kind == yaml.SequenceNode {
				for _, dependency := range value.Content {
					if dependency.Kind != yaml.ScalarNode || dependency.Tag != "!!str" {
						return fmt.Errorf("line %d: depends_on entries must be strings", dependency.Line)
					}
				}
			}
			if key.Value == "args" && value.Kind == yaml.MappingNode {
				for argumentIndex := 0; argumentIndex+1 < len(value.Content); argumentIndex += 2 {
					argumentName, argumentValue := value.Content[argumentIndex], value.Content[argumentIndex+1]
					if argumentName.Kind != yaml.ScalarNode || argumentName.Tag != "!!str" {
						return fmt.Errorf("line %d: image build argument names must be strings", argumentName.Line)
					}
					if argumentValue.Kind != yaml.ScalarNode || argumentValue.Tag != "!!str" {
						return fmt.Errorf("line %d: image build argument %q must be a string", argumentValue.Line, argumentName.Value)
					}
				}
			}
			if key.Value == "env" && value.Kind == yaml.MappingNode {
				for envIndex := 0; envIndex+1 < len(value.Content); envIndex += 2 {
					envKey, envValue := value.Content[envIndex], value.Content[envIndex+1]
					if envKey.Kind != yaml.ScalarNode || envKey.Tag != "!!str" {
						return fmt.Errorf("line %d: env names must be strings", envKey.Line)
					}
					if envValue.Kind != yaml.MappingNode {
						return fmt.Errorf("line %d: env value for %q must be a value/valueFrom mapping", envValue.Line, envKey.Value)
					}
					if envValue.Kind == yaml.MappingNode {
						for fieldIndex := 0; fieldIndex+1 < len(envValue.Content); fieldIndex += 2 {
							field, fieldValue := envValue.Content[fieldIndex], envValue.Content[fieldIndex+1]
							if field.Value == "value" && (fieldValue.Kind != yaml.ScalarNode || fieldValue.Tag != "!!str") {
								return fmt.Errorf("line %d: env value for %q must be a string", fieldValue.Line, envKey.Value)
							}
							if field.Value == "valueFrom" && fieldValue.Kind == yaml.MappingNode {
								for sourceIndex := 0; sourceIndex+1 < len(fieldValue.Content); sourceIndex += 2 {
									source, sourceValue := fieldValue.Content[sourceIndex], fieldValue.Content[sourceIndex+1]
									if source.Value == "env" && (sourceValue.Kind != yaml.ScalarNode || sourceValue.Tag != "!!str") {
										return fmt.Errorf("line %d: valueFrom.env for %q must be a string", sourceValue.Line, envKey.Value)
									}
								}
							}
						}
					}
				}
			}
		}
	}
	for _, child := range node.Content {
		if err := rejectCoercedStrings(child); err != nil {
			return err
		}
	}
	return nil
}

func (c Config) Validate() error {
	version := c.Version
	if version == "" {
		version = FormatVersion
	}
	if !supportedFormatVersion(version) {
		return fmt.Errorf("stack format version %q is unsupported; supported versions are %s", c.Version, supportedFormatVersionsDescription())
	}
	if strings.TrimSpace(c.Name) == "" {
		return errors.New("stack name must not be empty")
	}
	if len(c.Images) == 0 && len(c.Networks) == 0 && len(c.Volumes) == 0 && len(c.VMs) == 0 {
		return errors.New("stack must define at least one image, network, volume, or VM")
	}
	if version != FormatVersion && len(c.Images) != 0 {
		return fmt.Errorf("stack format %s does not support top-level images; declare builds under each VM image", version)
	}
	for tag, image := range c.Images {
		if strings.TrimSpace(tag) == "" || image.Build == "" {
			return fmt.Errorf("image %q requires build", tag)
		}
		if err := validateBuildDirectory(tag, image.Build); err != nil {
			return err
		}
	}
	linkOwners := make(map[string]string)
	for _, name := range SortedKeys(c.Networks) {
		network := c.Networks[name]
		if network.MTU != 0 && (network.MTU < 576 || network.MTU > 65535) {
			return fmt.Errorf("network %q MTU must be between 576 and 65535", name)
		}
		if network.External && network.Name == "" {
			return fmt.Errorf("external network %q requires name", name)
		}
		if network.Link == nil {
			continue
		}
		if version != FormatVersionV3 && version != FormatVersionV4 {
			return fmt.Errorf("network %q link requires stack format 0.3", name)
		}
		if network.External {
			return fmt.Errorf("external network %q cannot declare a managed link", name)
		}
		iface := network.Link.Interface
		if iface == "" || strings.TrimSpace(iface) != iface || len(iface) > 15 {
			return fmt.Errorf("network %q link interface must be a Linux interface name of 1–15 characters", name)
		}
		if owner, exists := linkOwners[iface]; exists {
			return fmt.Errorf("networks %q and %q both link interface %q", owner, name, iface)
		}
		linkOwners[iface] = name
	}
	if len(c.Volumes) != 0 && version != FormatVersionV4 {
		return fmt.Errorf("top-level volumes require stack format 0.4")
	}
	for _, name := range SortedKeys(c.Volumes) {
		configured := c.Volumes[name]
		if strings.TrimSpace(name) == "" || strings.Contains(name, "/") {
			return fmt.Errorf("volume name %q must be a non-empty local name without '/'", name)
		}
		_, err := configured.sizeInBytes()
		if err != nil {
			return fmt.Errorf("volume %q: %w", name, err)
		}
	}
	published := make(map[string]string)
	powerOwners := make(map[string]string)
	volumeOwners := make(map[string]string)
	builds := make(map[string]ImageBuildDefinition)
	buildOwners := make(map[string]string)
	for _, name := range SortedKeys(c.VMs) {
		vm := c.VMs[name]
		if strings.TrimSpace(vm.Image) == "" {
			if vm.imageTagSet {
				return fmt.Errorf("VM %q image tag must not be empty", name)
			}
			return fmt.Errorf("VM %q requires image", name)
		}
		if version == FormatVersion && vm.imageObject {
			return fmt.Errorf("VM %q image build requires stack format 0.2", name)
		}
		if vm.imageObject && vm.ImageBuild == nil {
			return fmt.Errorf("VM %q image mapping requires build", name)
		}
		if vm.ImageBuild != nil {
			if strings.TrimSpace(vm.ImageBuild.Path) == "" {
				return fmt.Errorf("VM %q image build requires path", name)
			}
			if err := vmimage.ValidateBuildArguments(vm.ImageBuild.Args); err != nil {
				return fmt.Errorf("VM %q image build arguments: %w", name, err)
			}
			if err := validateBuildDirectory(vm.Image, vm.ImageBuild.Path); err != nil {
				return err
			}
			definition := ImageBuildDefinition{Tag: vm.Image, Path: vm.ImageBuild.Path, Arguments: vm.ImageBuild.Args}
			if existing, exists := builds[vm.Image]; exists && !sameImageBuild(existing, definition) {
				return fmt.Errorf("VM %q and VM %q declare different builds for image %q", buildOwners[vm.Image], name, vm.Image)
			}
			builds[vm.Image] = definition
			buildOwners[vm.Image] = name
		}
		if vm.SMBIOS != nil && vm.SMBIOS.Manufacturer == "" && vm.SMBIOS.Product == "" && vm.SMBIOS.Serial == "" {
			return fmt.Errorf("VM %q smbios must set at least one of manufacturer, product, or serial", name)
		}
		if len(vm.Volumes) != 0 && version != FormatVersionV4 {
			return fmt.Errorf("VM %q volumes require stack format 0.4", name)
		}
		for _, attachment := range vm.Volumes {
			if strings.TrimSpace(attachment.Source) == "" {
				return fmt.Errorf("VM %q has a volume without a source", name)
			}
			if _, exists := c.Volumes[attachment.Source]; !exists {
				return fmt.Errorf("VM %q references unknown volume %q", name, attachment.Source)
			}
			if owner, exists := volumeOwners[attachment.Source]; exists {
				return fmt.Errorf("VM %q and VM %q both attach volume %q", owner, name, attachment.Source)
			}
			volumeOwners[attachment.Source] = name
		}
		if _, err := architecture.Selection(vm.Arch); err != nil {
			return fmt.Errorf("VM %q architecture: %w", name, err)
		}
		if _, err := acceleration.Parse(vm.Accelerator); err != nil {
			return fmt.Errorf("VM %q accelerator: %w", name, err)
		}
		if _, err := vm.ResolveEnv(func(string) (string, bool) { return "", true }); err != nil {
			return fmt.Errorf("VM %q env: %w", name, err)
		}
		seenNetworks := make(map[string]bool, len(vm.NICs))
		seenMACs := make(map[string]bool, len(vm.NICs))
		for _, nic := range vm.NICs {
			if nic.Network == "" {
				return fmt.Errorf("VM %q has a NIC without a network", name)
			}
			if seenNetworks[nic.Network] {
				return fmt.Errorf("VM %q attaches network %q more than once", name, nic.Network)
			}
			seenNetworks[nic.Network] = true
			if nic.MAC != "" && seenMACs[nic.MAC] {
				return fmt.Errorf("VM %q uses MAC %q more than once", name, nic.MAC)
			}
			seenMACs[nic.MAC] = nic.MAC != ""
		}
		if vm.CPUs < 0 || vm.MemoryMiB < 0 {
			return fmt.Errorf("VM %q CPU and memory overrides must be positive", name)
		}
		if len(vm.Publish) != 0 && !vm.AllowEgress {
			return fmt.Errorf("VM %q publish requires allow_egress: true", name)
		}
		for _, publication := range vm.Publish {
			if publication.Protocol != "tcp" {
				return fmt.Errorf("VM %q publication protocol must be tcp", name)
			}
			if publication.HostPort < 1 || publication.HostPort > 65535 || publication.GuestPort < 1 || publication.GuestPort > 65535 {
				return fmt.Errorf("VM %q publication ports must be between 1 and 65535", name)
			}
			key := fmt.Sprintf("%s/%d", publication.Protocol, publication.HostPort)
			if owner, exists := published[key]; exists {
				return fmt.Errorf("VM %q and VM %q both publish host port %d/%s", owner, name, publication.HostPort, publication.Protocol)
			}
			published[key] = name
		}
		if vm.ReadyTimeout != "" {
			if _, err := time.ParseDuration(vm.ReadyTimeout); err != nil {
				return fmt.Errorf("VM %q has invalid ready_timeout: %w", name, err)
			}
		}
		if vm.WaitReady && vm.Probes != nil && vm.Probes.Override.ReadinessDisabled {
			return fmt.Errorf("VM %q wait_ready conflicts with a disabled readiness probe", name)
		}
		for _, dependency := range vm.DependsOn {
			if dependency == name {
				return fmt.Errorf("VM %q depends on itself", name)
			}
			if _, ok := c.VMs[dependency]; !ok {
				return fmt.Errorf("VM %q references unknown dependency %q", name, dependency)
			}
		}
		if vm.PowerTarget != "" {
			if vm.PowerTarget == name {
				return fmt.Errorf("VM %q cannot use itself as power_target", name)
			}
			if _, ok := c.VMs[vm.PowerTarget]; !ok {
				return fmt.Errorf("VM %q references unknown power_target %q", name, vm.PowerTarget)
			}
			if owner, exists := powerOwners[vm.PowerTarget]; exists {
				return fmt.Errorf("VM %q and VM %q both control power_target %q", owner, name, vm.PowerTarget)
			}
			powerOwners[vm.PowerTarget] = name
		}
	}
	_, err := c.VMOrder()
	return err
}

func validateBuildDirectory(tag, directory string) error {
	directoryInfo, err := os.Stat(directory)
	if err != nil {
		return fmt.Errorf("image %q build directory %q: %w", tag, directory, err)
	}
	if !directoryInfo.IsDir() {
		return fmt.Errorf("image %q build directory %q is not a directory", tag, directory)
	}
	entrypoint := filepath.Join(directory, vmbuild.Entrypoint)
	fileInfo, err := os.Stat(entrypoint)
	if err != nil {
		return fmt.Errorf("image %q build entrypoint %q: %w", tag, entrypoint, err)
	}
	if fileInfo.IsDir() {
		return fmt.Errorf("image %q build entrypoint %q is not a file", tag, entrypoint)
	}
	return nil
}

func sameImageBuild(left, right ImageBuildDefinition) bool {
	if left.Path != right.Path || len(left.Arguments) != len(right.Arguments) {
		return false
	}
	for name, value := range left.Arguments {
		rightValue, exists := right.Arguments[name]
		if !exists || rightValue != value {
			return false
		}
	}
	return true
}

func (c Config) ImageBuilds() map[string]ImageBuildDefinition {
	result := make(map[string]ImageBuildDefinition)
	if c.Version == "" || c.Version == FormatVersion {
		for tag, image := range c.Images {
			result[tag] = ImageBuildDefinition{Tag: tag, Path: image.Build}
		}
		return result
	}
	for _, vm := range c.VMs {
		if vm.ImageBuild == nil {
			continue
		}
		arguments := make(map[string]string, len(vm.ImageBuild.Args))
		for name, value := range vm.ImageBuild.Args {
			arguments[name] = value
		}
		result[vm.Image] = ImageBuildDefinition{Tag: vm.Image, Path: vm.ImageBuild.Path, Arguments: arguments}
	}
	return result
}

func (c Config) VMOrder() ([]string, error) {
	remaining := make(map[string]int, len(c.VMs))
	children := make(map[string][]string, len(c.VMs))
	for name, vm := range c.VMs {
		dependencies := vmDependencies(vm)
		remaining[name] = len(dependencies)
		for _, dependency := range dependencies {
			children[dependency] = append(children[dependency], name)
		}
	}
	var ready []string
	for name, count := range remaining {
		if count == 0 {
			ready = append(ready, name)
		}
	}
	sort.Strings(ready)
	var order []string
	for len(ready) > 0 {
		name := ready[0]
		ready = ready[1:]
		order = append(order, name)
		for _, child := range children[name] {
			remaining[child]--
			if remaining[child] == 0 {
				ready = append(ready, child)
				sort.Strings(ready)
			}
		}
	}
	if len(order) != len(c.VMs) {
		return nil, errors.New("VM dependency graph contains a cycle")
	}
	return order, nil
}

func vmDependencies(vm VMConfig) []string {
	dependencies := make([]string, 0, len(vm.DependsOn)+1)
	seen := make(map[string]struct{}, len(vm.DependsOn)+1)
	for _, dependency := range vm.DependsOn {
		if _, exists := seen[dependency]; exists {
			continue
		}
		seen[dependency] = struct{}{}
		dependencies = append(dependencies, dependency)
	}
	if vm.PowerTarget != "" {
		if _, exists := seen[vm.PowerTarget]; !exists {
			dependencies = append(dependencies, vm.PowerTarget)
		}
	}
	return dependencies
}

func (c Config) ImageFor(vm VMConfig) string {
	return vm.Image
}

func VolumeName(stackName, localName string) string {
	return stackName + "/" + localName
}

func SortedKeys[V any](items map[string]V) []string {
	keys := make([]string, 0, len(items))
	for key := range items {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func Marshal(config Config) ([]byte, error) {
	if config.Version != "" && !supportedFormatVersion(config.Version) {
		return nil, fmt.Errorf("stack format version %q is unsupported; supported versions are %s", config.Version, supportedFormatVersionsDescription())
	}
	if config.Version == "" {
		config.Version = FormatVersion
	}
	config.Source = ""
	return yaml.Marshal(config)
}
