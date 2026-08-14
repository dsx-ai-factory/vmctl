package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	vmstack "github.com/awrenn/vm/internal/stack"
)

func TestBMCRedfishExampleHasDualPlaneContract(t *testing.T) {
	config, err := vmstack.Load(filepath.Join("..", "..", "examples", "bmc-redfish", "vm.yaml"))
	if err != nil {
		t.Fatalf("BMC stack does not validate: %v", err)
	}
	if len(config.VMs) != 6 || len(config.Networks) != 2 {
		t.Fatalf("topology has %d VMs and %d networks, want six VMs and two networks", len(config.VMs), len(config.Networks))
	}
	for _, name := range []string{"admin", "dataplane"} {
		if _, ok := config.Networks[name]; !ok {
			t.Fatalf("topology is missing %q network", name)
		}
	}
	nat := config.VMs["bmc-nat"]
	natNICs := nat.NICs
	if !nat.AllowEgress || len(natNICs) != 2 || natNICs[0].Network != "dataplane" || natNICs[1].Network != "admin" {
		t.Fatalf("NAT does not span dataplane and admin with egress: %+v", nat)
	}
	for _, name := range []string{"bmc-pxe", "bmc-bmc-1", "bmc-bmc-2"} {
		if len(config.VMs[name].NICs) != 1 || config.VMs[name].NICs[0].Network != "admin" {
			t.Fatalf("%s is not admin-only: %+v", name, config.VMs[name])
		}
	}
	for _, name := range []string{"bmc-node-1", "bmc-node-2"} {
		if len(config.VMs[name].NICs) != 1 || config.VMs[name].NICs[0].Network != "dataplane" || config.VMs[name].AllowEgress {
			t.Fatalf("%s is not dataplane-only behind NAT: %+v", name, config.VMs[name])
		}
	}
	data := readBMCExample(t, "vm.yaml")
	for _, want := range []string{"bmc-nat:", "bmc-pxe:", "bmc-bmc-1:", "bmc-bmc-2:", "bmc-node-1:", "bmc-node-2:"} {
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
	controller := readBMCExample(t, "pxe-server", "pxe-controller.py")
	redfish := readBMCExample(t, "bmc", "redfish-service.py")
	pxe := readBMCExample(t, "pxe-server", "Image.pkr.hcl")
	nat := readBMCExample(t, "nat-gateway", "Image.pkr.hcl")
	run := readBMCExample(t, "run.sh")
	verify := readBMCExample(t, "verify.sh")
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
	for _, want := range []string{"dhcp-host=set:admin,02:00:00:00:00:11", "dhcp-host=set:dataplane,02:00:00:00:00:22", "dhcp-option=tag:admin,option:dns-server,10.90.0.1", "dhcp-option=tag:dataplane,option:dns-server,10.91.0.1", "ubuntu-26.04-live-server-amd64.iso", "dhcp-boot=boot.ipxe"} {
		if !strings.Contains(pxe, want) {
			t.Fatalf("PXE image missing %q", want)
		}
	}
	for _, want := range []string{"10.91.0.1/24", "10.90.0.1/24", "dhcrelay", "dnsmasq", "server=10.0.2.3", "net.ipv4.ip_forward=1", "masquerade"} {
		if !strings.Contains(nat, want) {
			t.Fatalf("NAT image missing %q", want)
		}
	}
	config := readBMCExample(t, "vm.yaml")
	if !strings.Contains(config, "directory: ../simple-pxe/workload") {
		t.Fatal("node build does not reuse the simple-pxe workload build directory")
	}
	if !strings.Contains(run, `vm stack up --build -f "$example_dir/vm.yaml"`) {
		t.Fatal("run script does not build the current stack config")
	}
	for _, want := range []string{"vm shell bmc-nat -- ip -4 address show dev enp0s3 | grep", `vm shell "$node" -- ip route get 10.90.0.2 | grep`} {
		if !strings.Contains(verify, want) {
			t.Fatalf("verification script missing host-side pipeline %q", want)
		}
	}
}

func readBMCExample(t *testing.T, path ...string) string {
	t.Helper()
	parts := append([]string{"..", "..", "examples", "bmc-redfish"}, path...)
	data, err := os.ReadFile(filepath.Join(parts...))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
