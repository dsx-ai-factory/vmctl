package build

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/probe"
)

type Runner interface {
	Run(context.Context, string, []string, string, ...string) error
}

type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, dir string, environment []string, executable string, args ...string) error {
	command := exec.CommandContext(ctx, executable, args...)
	command.Dir = dir
	command.Env = append(os.Environ(), environment...)
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	if err := command.Run(); err != nil {
		return fmt.Errorf("%s %s: %w", executable, strings.Join(args, " "), err)
	}
	return nil
}

type Packer struct{ Runner Runner }

const Entrypoint = "Image.pkr.hcl"

func NewPacker() Packer { return Packer{Runner: ExecRunner{}} }

func (p Packer) Build(ctx context.Context, directory string, variables map[string]string) (domain.Image, error) {
	absDirectory, err := filepath.Abs(directory)
	if err != nil {
		return domain.Image{}, fmt.Errorf("resolve build directory: %w", err)
	}
	info, err := os.Stat(absDirectory)
	if err != nil {
		return domain.Image{}, fmt.Errorf("build directory %q: %w", absDirectory, err)
	}
	if !info.IsDir() {
		return domain.Image{}, fmt.Errorf("build directory %q is not a directory", absDirectory)
	}
	entrypoint := filepath.Join(absDirectory, Entrypoint)
	info, err = os.Stat(entrypoint)
	if err != nil {
		return domain.Image{}, fmt.Errorf("build entrypoint %q: %w", entrypoint, err)
	}
	if info.IsDir() {
		return domain.Image{}, fmt.Errorf("build entrypoint %q is not a file", entrypoint)
	}
	environment := packerEnvironment(variables)
	if err := p.Runner.Run(ctx, absDirectory, environment, "packer", "init", Entrypoint); err != nil {
		return domain.Image{}, err
	}
	if err := p.Runner.Run(ctx, absDirectory, environment, "packer", "build", "-force", Entrypoint); err != nil {
		return domain.Image{}, err
	}
	return ReadManifest(filepath.Join(absDirectory, "packer-manifest.json"), absDirectory)
}

type manifest struct {
	LastRunUUID string          `json:"last_run_uuid"`
	Builds      []manifestBuild `json:"builds"`
}

type manifestBuild struct {
	ArtifactID    string            `json:"artifact_id"`
	PackerRunUUID string            `json:"packer_run_uuid"`
	Files         []manifestFile    `json:"files"`
	CustomData    map[string]string `json:"custom_data"`
}

type manifestFile struct {
	Name string `json:"name"`
}

func ReadManifest(path, contextDir string) (domain.Image, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return domain.Image{}, fmt.Errorf("read Packer manifest %q: %w", path, err)
	}
	var manifest manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return domain.Image{}, fmt.Errorf("decode Packer manifest: %w", err)
	}
	var selected *manifestBuild
	for index := range manifest.Builds {
		if manifest.Builds[index].PackerRunUUID == manifest.LastRunUUID {
			selected = &manifest.Builds[index]
		}
	}
	if selected == nil && len(manifest.Builds) > 0 {
		selected = &manifest.Builds[len(manifest.Builds)-1]
	}
	if selected == nil {
		return domain.Image{}, fmt.Errorf("Packer manifest contains no builds")
	}

	disk := selected.CustomData["vm.disk_path"]
	if disk == "" {
		for _, file := range selected.Files {
			if strings.HasSuffix(strings.ToLower(file.Name), ".qcow2") || strings.HasSuffix(strings.ToLower(file.Name), ".raw") {
				disk = file.Name
				break
			}
		}
	}
	if disk == "" {
		disk = selected.ArtifactID
	}
	if disk == "" {
		return domain.Image{}, fmt.Errorf("Packer manifest does not identify a disk artifact")
	}
	if !filepath.IsAbs(disk) {
		disk = filepath.Join(contextDir, disk)
	}
	image := domain.Image{
		DiskPath:        disk,
		Format:          value(selected.CustomData, "vm.format", "qcow2"),
		Arch:            value(selected.CustomData, "vm.arch", "x86_64"),
		CPUs:            integer(selected.CustomData["vm.cpus"], 2),
		MemoryMiB:       integer(selected.CustomData["vm.memory_mib"], 2048),
		BootOnceNetwork: selected.CustomData["vm.boot_once"] == "network",
		SSHUser:         selected.CustomData["vm.ssh_user"],
	}
	if raw, ok := selected.CustomData["vm.probes"]; ok {
		if strings.TrimSpace(raw) == "" {
			return domain.Image{}, fmt.Errorf("vm.probes: value must not be empty")
		}
		image.Probes, err = probe.DecodeRegistration(raw)
		if err != nil {
			return domain.Image{}, fmt.Errorf("decode Packer manifest custom_data: %w", err)
		}
	}
	return image, nil
}

func packerEnvironment(variables map[string]string) []string {
	keys := make([]string, 0, len(variables))
	for key := range variables {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([]string, 0, len(keys))
	for _, key := range keys {
		result = append(result, "PKR_VAR_"+key+"="+variables[key])
	}
	return result
}

func value(values map[string]string, key, fallback string) string {
	if values[key] == "" {
		return fallback
	}
	return values[key]
}

func integer(raw string, fallback int) int {
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed < 1 {
		return fallback
	}
	return parsed
}
