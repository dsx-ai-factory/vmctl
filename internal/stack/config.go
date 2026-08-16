package stack

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	vmbuild "github.com/awrenn/vm/internal/build"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/guestenv"
	vmprobe "github.com/awrenn/vm/internal/probe"
	"gopkg.in/yaml.v3"
)

type Config struct {
	Name     string                   `yaml:"name,omitempty"`
	Images   map[string]ImageConfig   `yaml:"images,omitempty"`
	Networks map[string]NetworkConfig `yaml:"networks,omitempty"`
	VMs      map[string]VMConfig      `yaml:"vms,omitempty"`
	Source   string                   `yaml:"-"`
}

type ImageConfig struct {
	Build string `yaml:"build"`
}

type NetworkConfig struct {
	Name      string           `yaml:"name,omitempty"`
	MTU       int              `yaml:"mtu,omitempty"`
	External  bool             `yaml:"external,omitempty"`
	CrossNode *CrossNodeConfig `yaml:"cross_node,omitempty"`
}

type CrossNodeConfig struct {
	Segment string `yaml:"segment"`
	VNI     int    `yaml:"vni"`
	Port    int    `yaml:"port,omitempty"`
}

type VMConfig struct {
	Image        string                  `yaml:"image,omitempty"`
	Profile      string                  `yaml:"profile,omitempty"`
	CPUs         int                     `yaml:"cpus,omitempty"`
	MemoryMiB    int                     `yaml:"memory_mib,omitempty"`
	Network      string                  `yaml:"network,omitempty"`
	IP           string                  `yaml:"ip,omitempty"`
	MAC          string                  `yaml:"mac,omitempty"`
	NICs         []NICConfig             `yaml:"nics,omitempty"`
	AllowEgress  bool                    `yaml:"allow_egress,omitempty"`
	Publish      []PortPublicationConfig `yaml:"publish,omitempty"`
	Env          map[string]EnvValue     `yaml:"env,omitempty"`
	WaitReady    bool                    `yaml:"wait_ready,omitempty"`
	ReadyTimeout string                  `yaml:"ready_timeout,omitempty"`
	Probes       *ProbeConfig            `yaml:"probes,omitempty"`
	DependsOn    []string                `yaml:"depends_on,omitempty"`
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
	if node.Kind == yaml.ScalarNode {
		if node.Tag != "!!str" {
			return errors.New("environment value must be a string or value/valueFrom mapping")
		}
		value := node.Value
		v.Value = &value
		v.ValueFrom = nil
		return nil
	}
	if node.Kind != yaml.MappingNode {
		return errors.New("environment value must be a string or value/valueFrom mapping")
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
	data, err := os.ReadFile(abs)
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
	if err := rejectCoercedStrings(&document); err != nil {
		return Config{}, err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var config Config
	if err := decoder.Decode(&config); err != nil {
		return Config{}, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return Config{}, errors.New("stack config contains multiple YAML documents")
		}
		return Config{}, err
	}
	config.Source = abs
	base := filepath.Dir(abs)
	for tag, image := range config.Images {
		image.Build = resolvePath(base, image.Build)
		config.Images[tag] = image
	}
	for name, network := range config.Networks {
		if network.MTU == 0 && !network.External {
			network.MTU = 1500
		}
		if network.CrossNode != nil && network.CrossNode.Port == 0 {
			network.CrossNode.Port = 4789
		}
		config.Networks[name] = network
	}
	for name, vm := range config.VMs {
		legacyNIC := vm.Network != "" || vm.IP != "" || vm.MAC != ""
		if legacyNIC && len(vm.NICs) != 0 {
			return Config{}, fmt.Errorf("VM %q mixes singular network fields with nics", name)
		}
		if len(vm.NICs) == 0 {
			network := vm.Network
			if network == "" {
				network = "default"
			}
			vm.NICs = []NICConfig{{Network: network, IP: vm.IP, MAC: vm.MAC}}
			vm.Network, vm.IP, vm.MAC = "", "", ""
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
	if config.Name == "" {
		config.Name = filepath.Base(base)
	}
	if err := config.Validate(); err != nil {
		return Config{}, err
	}
	return config, nil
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

func rejectCoercedStrings(node *yaml.Node) error {
	stringFields := map[string]bool{
		"name":  true,
		"build": true, "image": true, "profile": true, "network": true,
		"ip": true, "mac": true, "ready_timeout": true, "segment": true,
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
			if key.Value == "env" && value.Kind == yaml.MappingNode {
				for envIndex := 0; envIndex+1 < len(value.Content); envIndex += 2 {
					envKey, envValue := value.Content[envIndex], value.Content[envIndex+1]
					if envKey.Kind != yaml.ScalarNode || envKey.Tag != "!!str" {
						return fmt.Errorf("line %d: env names must be strings", envKey.Line)
					}
					if envValue.Kind == yaml.ScalarNode && envValue.Tag != "!!str" {
						return fmt.Errorf("line %d: env value for %q must be a string or mapping", envValue.Line, envKey.Value)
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
	if strings.TrimSpace(c.Name) == "" {
		return errors.New("stack name must not be empty")
	}
	if len(c.Images) == 0 && len(c.Networks) == 0 && len(c.VMs) == 0 {
		return errors.New("stack must define at least one image, network, or VM")
	}
	for tag, image := range c.Images {
		if strings.TrimSpace(tag) == "" || image.Build == "" {
			return fmt.Errorf("image %q requires build", tag)
		}
		directoryInfo, err := os.Stat(image.Build)
		if err != nil {
			return fmt.Errorf("image %q build directory %q: %w", tag, image.Build, err)
		}
		if !directoryInfo.IsDir() {
			return fmt.Errorf("image %q build directory %q is not a directory", tag, image.Build)
		}
		entrypoint := filepath.Join(image.Build, vmbuild.Entrypoint)
		fileInfo, err := os.Stat(entrypoint)
		if err != nil {
			return fmt.Errorf("image %q build entrypoint %q: %w", tag, entrypoint, err)
		}
		if fileInfo.IsDir() {
			return fmt.Errorf("image %q build entrypoint %q is not a file", tag, entrypoint)
		}
	}
	segments := make(map[string]string)
	vnis := make(map[int]string)
	for name, network := range c.Networks {
		if network.MTU != 0 && (network.MTU < 576 || network.MTU > 65535) {
			return fmt.Errorf("network %q MTU must be between 576 and 65535", name)
		}
		if network.External && network.Name == "" {
			return fmt.Errorf("external network %q requires name", name)
		}
		if network.CrossNode == nil {
			continue
		}
		if network.External {
			return fmt.Errorf("network %q cannot be both external and cross-node", name)
		}
		segment, err := parseUUID(network.CrossNode.Segment)
		if err != nil {
			return fmt.Errorf("network %q cross_node segment: %w", name, err)
		}
		network.CrossNode.Segment = segment
		if owner, exists := segments[segment]; exists {
			return fmt.Errorf("networks %q and %q use the same cross-node segment", owner, name)
		}
		segments[segment] = name
		if network.CrossNode.VNI < 1 || network.CrossNode.VNI > 0xffffff {
			return fmt.Errorf("network %q cross_node VNI must be between 1 and 16777215", name)
		}
		if owner, exists := vnis[network.CrossNode.VNI]; exists {
			return fmt.Errorf("networks %q and %q use the same cross-node VNI %d", owner, name, network.CrossNode.VNI)
		}
		vnis[network.CrossNode.VNI] = name
		if network.CrossNode.Port < 1 || network.CrossNode.Port > 65535 {
			return fmt.Errorf("network %q cross_node port must be between 1 and 65535", name)
		}
	}
	published := make(map[string]string)
	for name, vm := range c.VMs {
		if vm.Image == "" && vm.Profile == "" {
			return fmt.Errorf("VM %q requires image or profile", name)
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
			if nic.Network != "default" {
				if _, ok := c.Networks[nic.Network]; !ok {
					return fmt.Errorf("VM %q references unknown network %q", name, nic.Network)
				}
			}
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
	}
	_, err := c.VMOrder()
	return err
}

func parseUUID(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if len(value) != 36 || value[8] != '-' || value[13] != '-' || value[18] != '-' || value[23] != '-' {
		return "", fmt.Errorf("%q is not a canonical UUID", value)
	}
	for index, char := range value {
		if index == 8 || index == 13 || index == 18 || index == 23 {
			continue
		}
		if !strings.ContainsRune("0123456789abcdef", char) {
			return "", fmt.Errorf("%q is not a canonical UUID", value)
		}
	}
	return value, nil
}

func (c Config) VMOrder() ([]string, error) {
	remaining := make(map[string]int, len(c.VMs))
	children := make(map[string][]string, len(c.VMs))
	for name, vm := range c.VMs {
		remaining[name] = len(vm.DependsOn)
		for _, dependency := range vm.DependsOn {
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

func (c Config) ImageFor(vm VMConfig) string {
	return vm.Image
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
	config.Source = ""
	return yaml.Marshal(config)
}
