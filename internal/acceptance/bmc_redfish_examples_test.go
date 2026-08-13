package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBMCRedfishExampleHasFiveHostContract(t *testing.T) {
	data := readBMCExample(t, "run.sh")
	var builds, runs, bmcs, nodes int
	for _, line := range strings.Split(data, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "vm build ") {
			builds++
		}
		if strings.HasPrefix(line, "vm run ") {
			runs++
			if !strings.Contains(line, "--network bmc-redfish") {
				t.Fatalf("run is not isolated on the example network: %s", line)
			}
			if strings.Contains(line, "--name bmc-bmc-") {
				bmcs++
			}
			if strings.Contains(line, "--name bmc-node-") {
				nodes++
			}
			if !strings.Contains(line, "--mac 02:00:00:00:00:") {
				t.Fatalf("run is missing deterministic MAC: %s", line)
			}
		}
	}
	if builds != 3 || runs != 5 || bmcs != 2 || nodes != 2 {
		t.Fatalf("builds=%d runs=%d BMCs=%d nodes=%d, want 3, 5, 2, 2", builds, runs, bmcs, nodes)
	}
}

func TestBMCRedfishExampleContainsInventoryResetInstallHandoff(t *testing.T) {
	controller := readBMCExample(t, "pxe-controller.py")
	redfish := readBMCExample(t, "redfish-service.py")
	pxe := readBMCExample(t, "PXEServer.pkr.hcl")
	run := readBMCExample(t, "run.sh")
	for _, want := range []string{"inventory_user_data", "install_user_data", "redfish_reset", `set_stage(name, "install")`, `"ResetType": "ForceRestart"`} {
		if !strings.Contains(controller, want) {
			t.Fatalf("PXE controller missing %q", want)
		}
	}
	for _, want := range []string{"/redfish/v1/Systems/1", "ComputerSystem.Reset", "ResetGeneration", "ssl.PROTOCOL_TLS_SERVER"} {
		if !strings.Contains(redfish, want) {
			t.Fatalf("Redfish service missing %q", want)
		}
	}
	for _, want := range []string{"dhcp-host=02:00:00:00:00:11", "dhcp-host=02:00:00:00:00:22", "ubuntu-26.04-live-server-amd64.iso", "dhcp-boot=boot.ipxe"} {
		if !strings.Contains(pxe, want) {
			t.Fatalf("PXE image missing %q", want)
		}
	}
	if !strings.Contains(run, "-f v0/Workload.pkr.hcl v0") {
		t.Fatal("node build does not reuse the v0 workload image definition")
	}
}

func readBMCExample(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "bmc-redfish-examples", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
