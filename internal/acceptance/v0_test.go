package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestV0ScriptKeepsEightCommandContract(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "v0", "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	var builds, runs int
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "vm build ") {
			builds++
		}
		if strings.HasPrefix(line, "vm run ") {
			runs++
			if strings.Contains(line, " --network ") || strings.Contains(line, " -d ") {
				t.Fatalf("run must use implicit default network and detached default: %s", line)
			}
		}
	}
	if builds != 4 || runs != 4 {
		t.Fatalf("script has %d builds and %d runs, want 4 and 4", builds, runs)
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
	if !strings.Contains(pxe, `ds=nocloud-net\;s=http://10.77.0.2/autoinstall/`) {
		t.Fatal("PXE boot script must escape the NoCloud datasource semicolon for iPXE")
	}
	for _, want := range []string{"ubuntu-26.04-live-server-amd64.iso", "ubuntu-server-minimal", "autoinstall", "vm_ssh_authorized_key"} {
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
