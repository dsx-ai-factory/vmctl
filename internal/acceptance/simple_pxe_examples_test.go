package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	vmstack "github.com/awrenn/vm/internal/stack"
)

func TestSimplePXEExampleUsesStackConfig(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "examples", "simple-pxe", "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "vm stack up -f examples/simple-pxe/vm.yaml") {
		t.Fatalf("run script does not use the simple-pxe stack: %q", data)
	}
	config, err := os.ReadFile(filepath.Join("..", "..", "examples", "simple-pxe", "vm.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vmstack.Load(filepath.Join("..", "..", "examples", "simple-pxe", "vm.yaml")); err != nil {
		t.Fatalf("simple-pxe stack does not validate: %v", err)
	}
	for _, want := range []string{"nat-gateway:", "pxe-server:", "dhcp-server:", "workload:", "allow_egress: true", "wait_ready: true", "DHCP_CIDR: {value: 10.77.0.0/24}", "provider: cloud-init"} {
		if !strings.Contains(string(config), want) {
			t.Fatalf("simple-pxe config missing %q", want)
		}
	}
	for _, forbidden := range []string{"qemu-system", "qemu-img", " ip ", "nft ", "dnsmasq ", "curl ", "sleep "} {
		if strings.Contains(string(data), forbidden) {
			t.Fatalf("deliverable script contains backend command %q", forbidden)
		}
	}
}

func TestSimplePXERoleAndPXEContractsAreExplicit(t *testing.T) {
	dhcp := readSimplePXE(t, "dhcp-server", "Image.pkr.hcl")
	pxe := readSimplePXE(t, "pxe-server", "Image.pkr.hcl")
	workload := readSimplePXE(t, "workload", "Image.pkr.hcl")
	for _, want := range []string{"/etc/vm/environment", "DHCP_CIDR", `ip -o link show`, "ipaddress.ip_network", "dhcp-range=", "dhcp-boot=boot.ipxe", "VM-GUEST-ENV/1 READY"} {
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

func readSimplePXE(t *testing.T, path ...string) string {
	t.Helper()
	parts := append([]string{"..", "..", "examples", "simple-pxe"}, path...)
	data, err := os.ReadFile(filepath.Join(parts...))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
