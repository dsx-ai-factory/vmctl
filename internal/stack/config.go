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
	Builds   map[string]BuildConfig   `yaml:"builds,omitempty"`
	Networks map[string]NetworkConfig `yaml:"networks,omitempty"`
	VMs      map[string]VMConfig      `yaml:"vms,omitempty"`
	Source   string                   `yaml:"-"`
}

type BuildConfig struct {
	Directory string `yaml:"directory"`
	Tag       string `yaml:"tag"`
}

type NetworkConfig struct {
	Name     string `yaml:"name,omitempty"`
	MTU      int    `yaml:"mtu,omitempty"`
	External bool   `yaml:"external,omitempty"`
}

type VMConfig struct {
	Build        string                  `yaml:"build,omitempty"`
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
	Env          map[string]string       `yaml:"env,omitempty"`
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
		return Config{}, fmt.Errorf("resolve config path: %w", err)
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return Config{}, fmt.Errorf("read stack config: %w", err)
	}
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return Config{}, fmt.Errorf("decode stack config: %w", err)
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
		return Config{}, fmt.Errorf("decode stack config: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return Config{}, errors.New("stack config contains multiple YAML documents")
		}
		return Config{}, fmt.Errorf("decode stack config: %w", err)
	}
	config.Source = abs
	base := filepath.Dir(abs)
	for name, build := range config.Builds {
		build.Directory = resolvePath(base, build.Directory)
		config.Builds[name] = build
	}
	for name, network := range config.Networks {
		if network.MTU == 0 && !network.External {
			network.MTU = 1500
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
		"name": true, "directory": true, "tag": true,
		"build": true, "image": true, "profile": true, "network": true,
		"ip": true, "mac": true, "ready_timeout": true,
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
					if envValue.Kind != yaml.ScalarNode || envValue.Tag != "!!str" {
						return fmt.Errorf("line %d: env value for %q must be a string", envValue.Line, envKey.Value)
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
	if len(c.Builds) == 0 && len(c.Networks) == 0 && len(c.VMs) == 0 {
		return errors.New("stack must define at least one build, network, or VM")
	}
	for name, build := range c.Builds {
		if name == "" || build.Directory == "" || build.Tag == "" {
			return fmt.Errorf("build %q requires directory and tag", name)
		}
		directoryInfo, err := os.Stat(build.Directory)
		if err != nil {
			return fmt.Errorf("build %q directory %q: %w", name, build.Directory, err)
		}
		if !directoryInfo.IsDir() {
			return fmt.Errorf("build %q directory %q is not a directory", name, build.Directory)
		}
		entrypoint := filepath.Join(build.Directory, vmbuild.Entrypoint)
		fileInfo, err := os.Stat(entrypoint)
		if err != nil {
			return fmt.Errorf("build %q entrypoint %q: %w", name, entrypoint, err)
		}
		if fileInfo.IsDir() {
			return fmt.Errorf("build %q entrypoint %q is not a file", name, entrypoint)
		}
	}
	for name, network := range c.Networks {
		if network.MTU != 0 && (network.MTU < 576 || network.MTU > 65535) {
			return fmt.Errorf("network %q MTU must be between 576 and 65535", name)
		}
		if network.External && network.Name == "" {
			return fmt.Errorf("external network %q requires name", name)
		}
	}
	published := make(map[string]string)
	for name, vm := range c.VMs {
		if (vm.Build == "") == (vm.Image == "") {
			return fmt.Errorf("VM %q must set exactly one of build or image", name)
		}
		if vm.Build != "" {
			if _, ok := c.Builds[vm.Build]; !ok {
				return fmt.Errorf("VM %q references unknown build %q", name, vm.Build)
			}
		}
		if err := guestenv.Validate(vm.Env); err != nil {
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
	if vm.Image != "" {
		return vm.Image
	}
	return c.Builds[vm.Build].Tag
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
