package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	vmstack "github.com/awrenn/vm/internal/stack"
)

func TestV0ExampleUsesStackConfig(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "v0", "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "vm stack up -f v0/vm.yaml") {
		t.Fatalf("run script does not use the v0 stack: %q", data)
	}
	config, err := os.ReadFile(filepath.Join("..", "..", "v0", "vm.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vmstack.Load(filepath.Join("..", "..", "v0", "vm.yaml")); err != nil {
		t.Fatalf("v0 stack does not validate: %v", err)
	}
	for _, want := range []string{"nat-gateway:", "pxe-server:", "dhcp-server:", "workload:", "allow_egress: true", "wait_ready: true"} {
		if !strings.Contains(string(config), want) {
			t.Fatalf("v0 config missing %q", want)
		}
	}
	for _, forbidden := range []string{"qemu-system", "qemu-img", " ip ", "nft ", "dnsmasq ", "curl ", "sleep "} {
		if strings.Contains(string(data), forbidden) {
			t.Fatalf("deliverable script contains backend command %q", forbidden)
		}
	}
}

func TestV0RoleAndPXEContractsAreExplicit(t *testing.T) {
	dhcp := read(t, "DHCPServer.pkr.hcl")
	pxe := read(t, "PXEServer.pkr.hcl")
	workload := read(t, "Workload.pkr.hcl")
	for _, want := range []string{"10.77.0.97,10.77.0.110", "dhcp-boot=boot.ipxe", "10.77.0.2"} {
		if !strings.Contains(dhcp, want) {
			t.Fatalf("DHCP build missing %q", want)
		}
	}
	for _, want := range []string{"ubuntu-26.04-live-server-amd64.iso", "ubuntu-server-minimal", "autoinstall", "vm_ssh_authorized_key", "/etc/sudoers.d/90-vm", "vm ALL=(ALL) NOPASSWD:ALL"} {
		if !strings.Contains(pxe, want) {
			t.Fatalf("PXE build missing %q", want)
		}
	}
	for _, want := range []string{"qemu-img create", `"vm.boot_once"  = "network"`} {
		if !strings.Contains(workload, want) {
			t.Fatalf("workload build missing %q", want)
		}
	}
}

func read(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "v0", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
