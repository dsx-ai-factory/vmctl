package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	vmstack "github.com/awrenn/vm/internal/stack"
)

func TestBMCRedfishExampleHasFiveHostContract(t *testing.T) {
	if _, err := vmstack.Load(filepath.Join("..", "..", "bmc-redfish-examples", "vm.yaml")); err != nil {
		t.Fatalf("BMC stack does not validate: %v", err)
	}
	data := readBMCExample(t, "vm.yaml")
	for _, want := range []string{"bmc-pxe:", "bmc-bmc-1:", "bmc-bmc-2:", "bmc-node-1:", "bmc-node-2:", "network: bmc-redfish"} {
		if !strings.Contains(data, want) {
			t.Fatalf("stack config missing %q", want)
		}
	}
	if strings.Count(data, `mac: "02:00:00:00:00:`) != 5 {
		t.Fatal("stack does not define five deterministic MACs")
	}
	if strings.Count(data, "reboots: 2") != 2 || strings.Count(data, "memory_mib: 10240") != 2 {
		t.Fatal("target VMs must declare two readiness reboots and the validated memory override")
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
	config := readBMCExample(t, "vm.yaml")
	if !strings.Contains(config, "file: ../v0/Workload.pkr.hcl") || !strings.Contains(config, "context: ../v0") {
		t.Fatal("node build does not reuse the v0 workload image definition")
	}
	if !strings.Contains(run, "vm stack up -f bmc-redfish-examples/vm.yaml") {
		t.Fatal("run script does not use stack config")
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
