package build

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/probe"
	"github.com/awrenn/vm/internal/subprocess"
)

type Runner interface {
	Run(context.Context, string, []string, string, ...string) error
}

type ExecRunner struct {
	Stdout io.Writer
	Stderr io.Writer
}

func (r ExecRunner) Run(ctx context.Context, dir string, environment []string, executable string, args ...string) error {
	operation := "packer command"
	if len(args) != 0 && (args[0] == "init" || args[0] == "build") {
		operation = "packer " + args[0]
	}
	stdout, stderr := r.Stdout, r.Stderr
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	return subprocess.Run(ctx, subprocess.Spec{
		Operation: operation, Executable: executable, Arguments: args, Directory: dir,
		Environment: environment, Stdout: stdout, Stderr: stderr,
	})
}

type Packer struct{ Runner Runner }

const Entrypoint = "Image.pkr.hcl"

func NewPacker() Packer { return Packer{Runner: ExecRunner{}} }

func (p Packer) Build(ctx context.Context, directory string, variables map[string]string) (domain.Image, error) {
	absDirectory, err := filepath.Abs(directory)
	if err != nil {
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "image build directory is invalid", Fields: []diagnostic.Field{{Label: "received path", Value: directory}}, Cause: err}
	}
	info, err := os.Stat(absDirectory)
	if err != nil {
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "image build directory was not found", Fields: []diagnostic.Field{{Label: "expected path", Value: absDirectory}}, Hint: "correct the image build path or create the directory", Cause: err}
	}
	if !info.IsDir() {
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "expected an image build directory", Fields: []diagnostic.Field{{Label: "expected path", Value: absDirectory}, {Label: "found", Value: "regular file"}}}
	}
	entrypoint := filepath.Join(absDirectory, Entrypoint)
	info, err = os.Stat(entrypoint)
	if err != nil {
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "image build entrypoint was not found", Fields: []diagnostic.Field{{Label: "expected path", Value: entrypoint}}, Hint: "add 'Image.pkr.hcl' or correct the build directory", Cause: err}
	}
	if info.IsDir() {
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "expected an image build entrypoint file", Fields: []diagnostic.Field{{Label: "expected path", Value: entrypoint}, {Label: "found", Value: "directory"}}}
	}
	environment := packerEnvironment(variables)
	if err := p.Runner.Run(ctx, absDirectory, environment, "packer", "init", Entrypoint); err != nil {
		return domain.Image{}, packerFailure("image builder initialization failed", absDirectory, err)
	}
	if err := p.Runner.Run(ctx, absDirectory, environment, "packer", "build", "-force", Entrypoint); err != nil {
		return domain.Image{}, packerFailure("image build failed", absDirectory, err)
	}
	return ReadManifest(filepath.Join(absDirectory, "packer-manifest.json"), absDirectory)
}

func packerFailure(summary, directory string, cause error) error {
	if errors.Is(cause, exec.ErrNotFound) || errors.Is(cause, os.ErrNotExist) {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "image builder is not installed", Fields: []diagnostic.Field{{Label: "required executable", Value: "packer"}}, Hint: "install Packer and retry", Cause: cause}
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Fields: []diagnostic.Field{{Label: "build directory", Value: directory}, {Label: "builder", Value: "packer"}}, Cause: cause}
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
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "image build manifest was not found", Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Hint: "inspect the Packer build output and retry", Cause: err}
	}
	var manifest manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image build manifest is invalid", Fields: []diagnostic.Field{{Label: "source", Value: path}, {Label: "problem", Value: "malformed JSON"}}, Cause: err}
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
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image build manifest has no completed build", Fields: []diagnostic.Field{{Label: "source", Value: path}}}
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
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image build manifest does not identify a disk artifact", Fields: []diagnostic.Field{{Label: "source", Value: path}}, Hint: "set custom_data vm.disk_path or include a .qcow2 or .raw artifact"}
	}
	if !filepath.IsAbs(disk) {
		disk = filepath.Join(contextDir, disk)
	}
	cpus, err := manifestPositiveInteger(path, "vm.cpus", selected.CustomData["vm.cpus"], 2)
	if err != nil {
		return domain.Image{}, err
	}
	memory, err := manifestPositiveInteger(path, "vm.memory_mib", selected.CustomData["vm.memory_mib"], 2048)
	if err != nil {
		return domain.Image{}, err
	}
	image := domain.Image{
		DiskPath:        disk,
		Format:          value(selected.CustomData, "vm.format", "qcow2"),
		Arch:            value(selected.CustomData, "vm.arch", "x86_64"),
		CPUs:            cpus,
		MemoryMiB:       memory,
		BootOnceNetwork: selected.CustomData["vm.boot_once"] == "network",
		SSHUser:         selected.CustomData["vm.ssh_user"],
	}
	if raw, ok := selected.CustomData["vm.probes"]; ok {
		if strings.TrimSpace(raw) == "" {
			return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image build metadata is invalid", Fields: []diagnostic.Field{{Label: "source", Value: path}, {Label: "field", Value: "vm.probes"}, {Label: "problem", Value: "value must not be empty"}}}
		}
		image.Probes, err = probe.DecodeRegistration(raw)
		if err != nil {
			return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image build metadata is invalid", Fields: []diagnostic.Field{{Label: "source", Value: path}, {Label: "field", Value: "vm.probes"}, {Label: "problem", Value: "probe registration is invalid"}}, Cause: err}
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

func manifestPositiveInteger(path, field, raw string, fallback int) (int, error) {
	if raw == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed < 1 {
		return 0, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image build metadata is invalid", Fields: []diagnostic.Field{{Label: "source", Value: path}, {Label: "field", Value: field}, {Label: "received value", Value: raw}, {Label: "expected", Value: "a positive integer"}}, Cause: err}
	}
	return parsed, nil
}
