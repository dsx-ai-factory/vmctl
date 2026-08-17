package profile

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const ProtocolVersion = 1

type Defaults struct {
	Arch        string            `yaml:"arch,omitempty" json:"arch,omitempty"`
	MachineType string            `yaml:"machine_type,omitempty" json:"machine_type,omitempty"`
	CPUModel    string            `yaml:"cpu_model,omitempty" json:"cpu_model,omitempty"`
	CPUs        int               `yaml:"cpus,omitempty" json:"cpus,omitempty"`
	MemoryMiB   int               `yaml:"memory_mib,omitempty" json:"memory_mib,omitempty"`
	NICModel    string            `yaml:"nic_model,omitempty" json:"nic_model,omitempty"`
	Firmware    string            `yaml:"firmware,omitempty" json:"firmware,omitempty"`
	NICs        []NIC             `yaml:"nics,omitempty" json:"nics,omitempty"`
	AllowEgress bool              `yaml:"allow_egress,omitempty" json:"allow_egress,omitempty"`
	Environment map[string]string `yaml:"environment,omitempty" json:"environment,omitempty"`
}

type Catalog struct {
	ProtocolVersion int          `json:"protocol_version"`
	Suite           string       `json:"suite"`
	Description     string       `json:"description,omitempty"`
	Profiles        []Definition `json:"profiles"`
}

type suiteFile struct {
	Name        string   `yaml:"name"`
	Description string   `yaml:"description,omitempty"`
	Defaults    Defaults `yaml:"defaults,omitempty"`
}

type profileFile struct {
	Name        string   `yaml:"name"`
	Description string   `yaml:"description,omitempty"`
	Image       Image    `yaml:"image"`
	Defaults    Defaults `yaml:"defaults,omitempty"`
}

type EmbeddedSuite struct {
	catalog Catalog
	fsys    fs.FS
	root    string
	byName  map[string]Definition
}

func LoadEmbedded(fsys fs.FS, root string) (*EmbeddedSuite, error) {
	root = strings.Trim(path.Clean(root), "/")
	if root == "." || !fs.ValidPath(root) {
		return nil, fmt.Errorf("invalid embedded profile root %q", root)
	}
	var metadata suiteFile
	if err := decodeYAMLFile(fsys, path.Join(root, "defaults.yaml"), &metadata); err != nil {
		return nil, err
	}
	if !validName(metadata.Name) {
		return nil, fmt.Errorf("profile suite has invalid name %q", metadata.Name)
	}
	entries, err := fs.ReadDir(fsys, root)
	if err != nil {
		return nil, fmt.Errorf("read embedded profile root: %w", err)
	}
	suite := &EmbeddedSuite{fsys: fsys, root: root, byName: make(map[string]Definition)}
	suite.catalog = Catalog{ProtocolVersion: ProtocolVersion, Suite: metadata.Name, Description: metadata.Description}
	for _, entry := range entries {
		if !entry.IsDir() {
			if entry.Name() != "defaults.yaml" {
				return nil, fmt.Errorf("unexpected file %q in embedded profile root", entry.Name())
			}
			continue
		}
		var configured profileFile
		profilePath := path.Join(root, entry.Name(), "profile.yaml")
		if err := decodeYAMLFile(fsys, profilePath, &configured); err != nil {
			return nil, err
		}
		if !validName(configured.Name) || configured.Name != entry.Name() {
			return nil, fmt.Errorf("profile directory %q has invalid or mismatched name %q", entry.Name(), configured.Name)
		}
		if configured.Image.Name == "" || configured.Image.Build == "" {
			return nil, fmt.Errorf("profile %q must declare image name and build directory", configured.Name)
		}
		if path.IsAbs(configured.Image.Build) || !fs.ValidPath(configured.Image.Build) || configured.Image.Build == "." {
			return nil, fmt.Errorf("profile %q has invalid build directory %q", configured.Name, configured.Image.Build)
		}
		buildRoot := path.Join(root, entry.Name(), configured.Image.Build)
		info, err := fs.Stat(fsys, buildRoot)
		if err != nil {
			return nil, fmt.Errorf("profile %q build directory is unavailable: %w", configured.Name, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("profile %q build path %q is not a directory", configured.Name, configured.Image.Build)
		}
		if _, err := fs.Stat(fsys, path.Join(buildRoot, "Image.pkr.hcl")); err != nil {
			return nil, fmt.Errorf("profile %q build entrypoint is unavailable: %w", configured.Name, err)
		}
		defaults := mergeDefaults(metadata.Defaults, configured.Defaults)
		definition := Definition{
			ProtocolVersion: ProtocolVersion, Suite: metadata.Name, LocalName: configured.Name,
			Name: metadata.Name + "/" + configured.Name, Description: configured.Description,
			Arch: defaults.Arch, MachineType: defaults.MachineType, CPUModel: defaults.CPUModel,
			CPUs: defaults.CPUs, MemoryMiB: defaults.MemoryMiB, NICModel: defaults.NICModel,
			Firmware: defaults.Firmware, NICs: defaults.NICs, AllowEgress: defaults.AllowEgress,
			Environment: defaults.Environment, Image: configured.Image,
		}
		definition.BuildDigest, err = digestTree(fsys, buildRoot)
		if err != nil {
			return nil, fmt.Errorf("digest profile %q build directory: %w", definition.Name, err)
		}
		definition.DefinitionDigest, err = digestDefinition(definition)
		if err != nil {
			return nil, err
		}
		if err := validateDefinition(definition); err != nil {
			return nil, err
		}
		suite.catalog.Profiles = append(suite.catalog.Profiles, definition)
		suite.byName[configured.Name] = definition
	}
	if len(suite.catalog.Profiles) == 0 {
		return nil, errors.New("profile suite contains no profiles")
	}
	sort.Slice(suite.catalog.Profiles, func(i, j int) bool { return suite.catalog.Profiles[i].Name < suite.catalog.Profiles[j].Name })
	return suite, nil
}

func (s *EmbeddedSuite) Catalog() Catalog { return s.catalog }

func (s *EmbeddedSuite) Definition(name string) (Definition, error) {
	definition, ok := s.byName[name]
	if !ok {
		return Definition{}, fmt.Errorf("profile %q not found in suite %q", name, s.catalog.Suite)
	}
	return definition, nil
}

func (s *EmbeddedSuite) WriteBuildContext(w io.Writer, name string) error {
	definition, err := s.Definition(name)
	if err != nil {
		return err
	}
	buildRoot := path.Join(s.root, name, definition.Image.Build)
	writer := tar.NewWriter(w)
	err = fs.WalkDir(s.fsys, buildRoot, func(filePath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if filePath == buildRoot {
			return nil
		}
		relative := strings.TrimPrefix(filePath, buildRoot+"/")
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !entry.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported embedded build entry %q", relative)
		}
		header := &tar.Header{Name: relative, Mode: int64(info.Mode().Perm()), Size: info.Size()}
		if entry.IsDir() {
			header.Typeflag, header.Size = tar.TypeDir, 0
		} else {
			header.Typeflag = tar.TypeReg
		}
		if err := writer.WriteHeader(header); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		file, err := s.fsys.Open(filePath)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(writer, file)
		closeErr := file.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
	if err != nil {
		_ = writer.Close()
		return err
	}
	return writer.Close()
}

func ServeEmbedded(fsys fs.FS, root string) {
	suite, err := LoadEmbedded(fsys, root)
	if err != nil {
		serveFailure(err)
	}
	if len(os.Args) == 2 && os.Args[1] == "catalog" {
		if err := json.NewEncoder(os.Stdout).Encode(suite.Catalog()); err != nil {
			serveFailure(err)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "describe" {
		definition, err := suite.Definition(os.Args[2])
		if err != nil {
			serveFailure(err)
		}
		if err := json.NewEncoder(os.Stdout).Encode(definition); err != nil {
			serveFailure(err)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "build-context" {
		if err := suite.WriteBuildContext(os.Stdout, os.Args[2]); err != nil {
			serveFailure(err)
		}
		return
	}
	fmt.Fprintln(os.Stderr, "usage: vm-profile-<suite> catalog|describe <profile>|build-context <profile>")
	os.Exit(2)
}

func serveFailure(err error) {
	fmt.Fprintf(os.Stderr, "profile suite: %v\n", err)
	os.Exit(1)
}

func decodeYAMLFile(fsys fs.FS, name string, target any) error {
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		return fmt.Errorf("open %s: %w", name, err)
	}
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return fmt.Errorf("decode %s: %w", name, err)
	}
	if err := validateYAMLNode(&document); err != nil {
		return fmt.Errorf("decode %s: %w", name, err)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode %s: %w", name, err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return fmt.Errorf("decode %s: multiple YAML documents are not allowed", name)
		}
		return fmt.Errorf("decode %s: %w", name, err)
	}
	return nil
}

func validateYAMLNode(node *yaml.Node) error {
	if node.Kind == yaml.AliasNode || node.Anchor != "" {
		return fmt.Errorf("line %d: YAML aliases and anchors are not supported", node.Line)
	}
	if node.Kind == yaml.MappingNode {
		seen := make(map[string]struct{}, len(node.Content)/2)
		for index := 0; index+1 < len(node.Content); index += 2 {
			key := node.Content[index]
			if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
				return fmt.Errorf("line %d: YAML mapping keys must be strings", key.Line)
			}
			if _, exists := seen[key.Value]; exists {
				return fmt.Errorf("line %d: duplicate field %q", key.Line, key.Value)
			}
			seen[key.Value] = struct{}{}
		}
	}
	for _, child := range node.Content {
		if err := validateYAMLNode(child); err != nil {
			return err
		}
	}
	return nil
}

func mergeDefaults(base, override Defaults) Defaults {
	result := base
	if override.Arch != "" {
		result.Arch = override.Arch
	}
	if override.MachineType != "" {
		result.MachineType = override.MachineType
	}
	if override.CPUModel != "" {
		result.CPUModel = override.CPUModel
	}
	if override.CPUs != 0 {
		result.CPUs = override.CPUs
	}
	if override.MemoryMiB != 0 {
		result.MemoryMiB = override.MemoryMiB
	}
	if override.NICModel != "" {
		result.NICModel = override.NICModel
	}
	if override.Firmware != "" {
		result.Firmware = override.Firmware
	}
	if len(override.NICs) != 0 {
		result.NICs = append([]NIC(nil), override.NICs...)
	}
	if override.AllowEgress {
		result.AllowEgress = true
	}
	result.Environment = cloneMap(base.Environment)
	if len(override.Environment) != 0 && result.Environment == nil {
		result.Environment = make(map[string]string, len(override.Environment))
	}
	for key, value := range override.Environment {
		result.Environment[key] = value
	}
	return result
}

func cloneMap(source map[string]string) map[string]string {
	if len(source) == 0 {
		return nil
	}
	result := make(map[string]string, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}

func digestTree(fsys fs.FS, root string) (string, error) {
	hasher := sha256.New()
	err := fs.WalkDir(fsys, root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == root || entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported file type at %q", name)
		}
		relative := strings.TrimPrefix(name, root+"/")
		mode := fs.FileMode(0o600)
		if info.Mode().Perm()&0o111 != 0 {
			mode = 0o700
		}
		fmt.Fprintf(hasher, "%s\x00%o\x00%d\x00", relative, mode, info.Size())
		file, err := fsys.Open(name)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(hasher, file)
		closeErr := file.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
	if err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(hasher.Sum(nil)), nil
}

// DigestBuildContext returns the stable digest used to bind an extracted build
// directory to its embedded profile definition.
func DigestBuildContext(fsys fs.FS, root string) (string, error) {
	return digestTree(fsys, strings.Trim(path.Clean(root), "/"))
}

func digestDefinition(definition Definition) (string, error) {
	definition.DefinitionDigest = ""
	data, err := json.Marshal(definition)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

func validateDefinition(definition Definition) error {
	if definition.Arch == "" {
		return fmt.Errorf("profile %q has no architecture", definition.Name)
	}
	if definition.CPUs < 1 || definition.MemoryMiB < 1 {
		return fmt.Errorf("profile %q has invalid resource defaults", definition.Name)
	}
	seen := make(map[string]struct{}, len(definition.NICs))
	optional := false
	for _, nic := range definition.NICs {
		if !validName(nic.Role) {
			return fmt.Errorf("profile %q has invalid NIC role %q", definition.Name, nic.Role)
		}
		if _, exists := seen[nic.Role]; exists {
			return fmt.Errorf("profile %q repeats NIC role %q", definition.Name, nic.Role)
		}
		if optional && !nic.Optional {
			return fmt.Errorf("profile %q has required NIC role %q after an optional role", definition.Name, nic.Role)
		}
		optional = optional || nic.Optional
		seen[nic.Role] = struct{}{}
	}
	return nil
}

func validName(name string) bool {
	if name == "" {
		return false
	}
	for index, character := range name {
		if (character >= 'a' && character <= 'z') || (character >= '0' && character <= '9') || (index > 0 && (character == '-' || character == '_')) {
			continue
		}
		return false
	}
	return true
}
