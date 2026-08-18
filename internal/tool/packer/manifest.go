package packer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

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

func ReadManifest(directory string) (Artifact, error) {
	path := filepath.Join(directory, ManifestName)
	data, err := os.ReadFile(path)
	if err != nil {
		return Artifact{}, &ManifestError{Problem: ManifestNotFound, Path: path, Cause: err}
	}
	var document manifest
	if err := json.Unmarshal(data, &document); err != nil {
		return Artifact{}, &ManifestError{Problem: ManifestMalformedJSON, Path: path, Cause: err}
	}
	var selected *manifestBuild
	for index := range document.Builds {
		if document.Builds[index].PackerRunUUID == document.LastRunUUID {
			selected = &document.Builds[index]
		}
	}
	if selected == nil && len(document.Builds) > 0 {
		selected = &document.Builds[len(document.Builds)-1]
	}
	if selected == nil {
		return Artifact{}, &ManifestError{Problem: ManifestNoBuild, Path: path}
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
		return Artifact{}, &ManifestError{Problem: ManifestNoDisk, Path: path}
	}
	if !filepath.IsAbs(disk) {
		disk = filepath.Join(directory, disk)
	}
	cpus, err := manifestPositiveInteger(path, "vm.cpus", selected.CustomData["vm.cpus"], 2)
	if err != nil {
		return Artifact{}, err
	}
	memory, err := manifestPositiveInteger(path, "vm.memory_mib", selected.CustomData["vm.memory_mib"], 2048)
	if err != nil {
		return Artifact{}, err
	}
	rawProbes, hasProbes := selected.CustomData["vm.probes"]
	return Artifact{
		Source: path, DiskPath: disk,
		Format:       value(selected.CustomData, "vm.format", "qcow2"),
		Architecture: value(selected.CustomData, "vm.arch", "x86_64"),
		CPUs:         cpus, MemoryMiB: memory,
		BootOnceNetwork:   selected.CustomData["vm.boot_once"] == "network",
		SSHUser:           selected.CustomData["vm.ssh_user"],
		ProbeRegistration: rawProbes, HasProbes: hasProbes,
	}, nil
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
		return 0, &ManifestError{
			Problem: ManifestInvalidField, Path: path, Field: field,
			Received: raw, Expected: "a positive integer", Cause: err,
		}
	}
	return parsed, nil
}
