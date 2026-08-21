package acceptance

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestNICoLocalTeardownOwnsCurrentAndLegacyRuntime(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "nico-local")
	wants := map[string][]string{
		"down.sh":                          {"stack down --force --remove-orphans"},
		"detach-nico.sh":                   {`{"name":"nico-local-tftp","$patch":"delete"}`},
		"pxe-boot-dpus.sh":                 {"NICO_LOCAL_DHCP_SERVER_IMAGE", "export NICO_LOCAL_BMC_IMAGE NICO_LOCAL_DPU_AGENT_IMAGE NICO_LOCAL_DHCP_SERVER_IMAGE"},
		"attach-nico.sh":                   {"nico-local-pxe-autoexec", "192.168.49.201", "192.168.49.231", "rollout restart deployment/nico-local-dhcp-relay"},
		"unexport-networks.sh":             {"unexport_network host nico-vm-host"},
		"refresh-dpu-shim.sh":              {"nico-hardware-shim.service", "nico-flint"},
		filepath.Join("bmc", "run-bmc.sh"): {"podman run --rm --replace --name nico-bmc"},
	}
	for name, fragments := range wants {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for _, fragment := range fragments {
			if !strings.Contains(string(data), fragment) {
				t.Errorf("%s does not contain %q", name, fragment)
			}
		}
	}
	refresh, err := os.ReadFile(filepath.Join(root, "refresh-dpu-shim.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(refresh), "nico-dpu-bootstrap") {
		t.Fatal("DPU hardware refresh must not source agent bootstrap from the HBN shim product")
	}
	runner, err := os.ReadFile(filepath.Join(root, "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, stale := range []string{
		`$NICO_HARDWARE_SHIM_SOURCE/build/linux-arm64/nico-dpu-bootstrap`,
		`$NICO_HARDWARE_SHIM_SOURCE/build/bin/nico-host-discovery`,
		`$NICO_HARDWARE_SHIM_SOURCE/build/bin/nico-redfish-overlay`,
	} {
		if strings.Contains(string(runner), stale) {
			t.Errorf("runner still assigns non-HBN adapter to the shim product: %s", stale)
		}
	}
	manifest, err := os.ReadFile(filepath.Join(root, "vm.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if count := strings.Count(string(manifest), "arch: aarch64"); count != 3 {
		t.Fatalf("NICo local manifest has %d explicit aarch64 DPU selections, want 3", count)
	}
}

func TestMarkdownExampleLinksResolve(t *testing.T) {
	root := filepath.Join("..", "..")
	linkPattern := regexp.MustCompile(`\]\(([^)]+)\)`)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", ".state", "build", "vendor":
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".md" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, match := range linkPattern.FindAllStringSubmatch(string(data), -1) {
			target := strings.SplitN(match[1], "#", 2)[0]
			if target == "" || strings.Contains(target, "://") {
				continue
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(path), filepath.FromSlash(target)))
			if _, err := os.Stat(resolved); err != nil {
				if os.IsNotExist(err) && strings.Contains(filepath.ToSlash(resolved), "/examples/") {
					t.Errorf("%s links to missing example path %s", path, target)
					continue
				}
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
