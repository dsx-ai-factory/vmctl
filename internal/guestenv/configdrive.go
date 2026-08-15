package guestenv

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	filebackend "github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/fat12"
)

const (
	ConfigDriveName = "config-drive.img"
	EnvironmentPath = "/etc/vm/environment"
	FirstBootHook   = "/usr/local/libexec/vm-first-boot"
	configDriveSize = 2 * 1024 * 1024
	maxVariables    = 256
	maxEncodedSize  = 64 * 1024
)

func RenderEnvironment(values map[string]string) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var result strings.Builder
	for _, key := range keys {
		value := strings.ReplaceAll(values[key], "'", "'\\''")
		fmt.Fprintf(&result, "%s='%s'\n", key, value)
	}
	return result.String()
}

func Validate(values map[string]string) error {
	if len(values) > maxVariables {
		return fmt.Errorf("environment has %d variables, maximum is %d", len(values), maxVariables)
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	encodedSize := 0
	for _, name := range keys {
		if name == "" || !isNameStart(name[0]) {
			return fmt.Errorf("invalid name %q", name)
		}
		for index := 1; index < len(name); index++ {
			if !isNamePart(name[index]) {
				return fmt.Errorf("invalid name %q", name)
			}
		}
		if strings.ContainsAny(values[name], "\x00\r\n") {
			return fmt.Errorf("%q contains a NUL or newline", name)
		}
		encodedSize += len(name) + len(values[name]) + 4
		if encodedSize > maxEncodedSize {
			return fmt.Errorf("encoded environment exceeds %d bytes", maxEncodedSize)
		}
	}
	return nil
}

func isNameStart(value byte) bool {
	return value == '_' || value >= 'A' && value <= 'Z' || value >= 'a' && value <= 'z'
}

func isNamePart(value byte) bool {
	return isNameStart(value) || value >= '0' && value <= '9'
}

func RenderUserData(values map[string]string) string {
	var result strings.Builder
	result.WriteString("#cloud-config\nwrite_files:\n")
	result.WriteString("  - path: " + EnvironmentPath + "\n")
	result.WriteString("    owner: root:root\n")
	result.WriteString("    permissions: '0600'\n")
	result.WriteString("    content: |\n")
	for line := range strings.Lines(RenderEnvironment(values)) {
		result.WriteString("      " + line)
	}
	result.WriteString("runcmd:\n")
	result.WriteString("  - [sh, -c, 'if [ -x " + FirstBootHook + " ]; then exec " + FirstBootHook + "; fi']\n")
	return result.String()
}

func CreateConfigDrive(machineDir, machineID string, values map[string]string) (string, error) {
	if len(values) == 0 {
		return "", nil
	}
	if err := Validate(values); err != nil {
		return "", fmt.Errorf("validate guest environment: %w", err)
	}
	if err := os.MkdirAll(machineDir, 0o700); err != nil {
		return "", fmt.Errorf("create machine directory: %w", err)
	}
	temporary, err := os.CreateTemp(machineDir, ".config-drive-*")
	if err != nil {
		return "", fmt.Errorf("create temporary config drive: %w", err)
	}
	temporaryPath := temporary.Name()
	if err := temporary.Close(); err != nil {
		os.Remove(temporaryPath)
		return "", fmt.Errorf("close temporary config drive: %w", err)
	}
	if err := os.Remove(temporaryPath); err != nil {
		return "", fmt.Errorf("prepare temporary config drive: %w", err)
	}
	defer os.Remove(temporaryPath)

	storage, err := filebackend.CreateFromPath(temporaryPath, configDriveSize)
	if err != nil {
		return "", fmt.Errorf("create config drive: %w", err)
	}
	fs, err := fat12.Create(storage, configDriveSize, 0, 512, "CIDATA", true)
	if err != nil {
		storage.Close()
		return "", fmt.Errorf("format config drive: %w", err)
	}
	files := []struct {
		name, content string
	}{
		{name: "/meta-data", content: "instance-id: vm-" + machineID + "\n"},
		{name: "/user-data", content: RenderUserData(values)},
	}
	for _, seedFile := range files {
		file, createErr := fs.OpenFile(seedFile.name, os.O_CREATE|os.O_TRUNC|os.O_RDWR)
		if createErr != nil {
			storage.Close()
			return "", fmt.Errorf("create %s: %w", seedFile.name, createErr)
		}
		if _, writeErr := file.Write([]byte(seedFile.content)); writeErr != nil {
			file.Close()
			storage.Close()
			return "", fmt.Errorf("write %s: %w", seedFile.name, writeErr)
		}
		if closeErr := file.Close(); closeErr != nil {
			storage.Close()
			return "", fmt.Errorf("close %s: %w", seedFile.name, closeErr)
		}
	}
	if err := fs.Close(); err != nil {
		storage.Close()
		return "", fmt.Errorf("close config filesystem: %w", err)
	}
	if err := storage.Close(); err != nil {
		return "", fmt.Errorf("close config drive: %w", err)
	}
	if err := os.Chmod(temporaryPath, 0o600); err != nil {
		return "", fmt.Errorf("protect config drive: %w", err)
	}
	destination := filepath.Join(machineDir, ConfigDriveName)
	if err := os.Rename(temporaryPath, destination); err != nil {
		return "", fmt.Errorf("install config drive: %w", err)
	}
	return destination, nil
}
