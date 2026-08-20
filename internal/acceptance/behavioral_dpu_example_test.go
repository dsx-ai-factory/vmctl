package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	vmstack "github.com/awrenn/vm/internal/stack"
)

func TestBehavioralDPUExampleTopology(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "behavioral-dpu")
	config, err := vmstack.Load(filepath.Join(root, "vm.yaml"))
	if err != nil {
		t.Fatalf("behavioral DPU stack does not validate: %v", err)
	}
	if len(config.Networks) != 2 || len(config.VMs) != 3 {
		t.Fatalf("topology has %d networks and %d VMs, want two and three", len(config.Networks), len(config.VMs))
	}

	attachments := map[string][]string{}
	for name, machine := range config.VMs {
		if machine.AllowEgress {
			t.Fatalf("%s has a dataplane bypass through egress", name)
		}
		for _, nic := range machine.NICs {
			attachments[nic.Network] = append(attachments[nic.Network], name)
		}
	}
	for _, network := range []string{"host-link", "fabric"} {
		if len(attachments[network]) != 2 {
			t.Fatalf("network %s attachments = %v, want exactly two", network, attachments[network])
		}
	}
	dpu := config.VMs["behavioral-dpu"]
	if dpu.Image != "network-services/dpu" || len(dpu.NICs) != 2 ||
		dpu.NICs[0].Network != "host-link" || dpu.NICs[1].Network != "fabric" {
		t.Fatalf("behavioral DPU does not preserve host/fabric NIC order: %+v", dpu)
	}
	host := config.VMs["dpu-host"]
	peer := config.VMs["fabric-peer"]
	if host.Image != "network-services/endpoint" || peer.Image != host.Image ||
		host.NICs[0].IP != "10.90.0.2/24" || peer.NICs[0].IP != "10.90.0.3/24" {
		t.Fatalf("endpoint configuration is invalid: host=%+v peer=%+v", host, peer)
	}
}

func TestBehavioralDPUExampleOwnsForwardingInsideGuest(t *testing.T) {
	root := filepath.Join("..", "..")
	dpuImage := readBehavioralDPUFile(t, root, "examples", "network-services", "dpu", "Image.pkr.hcl")
	for _, want := range []string{
		"openvswitch-switch", "DPU_HOST_MAC", "DPU_FABRIC_MAC",
		"ovs-vsctl --may-exist add-br", "add-port \"$DPU_BRIDGE\" host0",
		"add-port \"$DPU_BRIDGE\" fabric0", "/run/vm-behavioral-dpu-ready",
	} {
		if !strings.Contains(dpuImage, want) {
			t.Fatalf("DPU image is missing %q", want)
		}
	}

	verify := readBehavioralDPUFile(t, root, "examples", "behavioral-dpu", "verify.sh")
	for _, want := range []string{
		"ovs-vsctl list-ports br-fabric", "ping -c 2 -W 2 10.90.0.3",
		"del-port br-fabric fabric0", "/usr/local/libexec/vm-first-boot",
	} {
		if !strings.Contains(verify, want) {
			t.Fatalf("behavioral DPU verification is missing %q", want)
		}
	}
}

func TestBehavioralDPUAdapterIsFailClosedAndNICoIdentified(t *testing.T) {
	root := filepath.Join("..", "..")
	image := readBehavioralDPUFile(t, root, "examples", "network-services", "dpu", "Image.pkr.hcl")
	adapter := readBehavioralDPUFile(t, root, "examples", "network-services", "dpu", "nico-fnn-adapter.py")
	agentService := readBehavioralDPUFile(t, root, "examples", "network-services", "dpu", "vm-nico-dpu-agent.service")
	for _, want := range []string{"nico-fnn-adapter", "ovs-vsctl --if-exists del-br br-vpc", "DPU_BOOTSTRAP_TOKEN", "DPU_FABRIC_ADDRESS", "DPU_ADMIN_MAC", "DPU_FACTORY_MAC", "rename_interface \"$DPU_ADMIN_MAC\" admin0", "NICO_PXE_URL", "agent_registry=$${NICO_DPU_AGENT_IMAGE%%/*}", "vm-nico-agent.conf", "insecure = true", "00-vm-nico-fabric.network", "Address=$fabric_address", "01-vm-nico-admin.network", "Name=admin0", "DHCP=ipv4", "ClientIdentifier=mac", "UseRoutes=no", "vm-nico-dpu-agent.service"} {
		if !strings.Contains(image, want) {
			t.Fatalf("DPU adapter image contract is missing %q", want)
		}
	}
	for _, want := range []string{"/nvue_v1/revision", "/v1/enroll", "options:key=", "nico-nvue-revision", "ThreadingHTTPServer", "hmac.compare_digest", "pf0hpf_if", `{"build": "HBN 3.2.0"}`, "service_", "journalctl", "recent_log", "enrollment_from_pxe", "configure_bootstrap_routes", "fabric_network", `"dev", "fabric0"`, "admin_nameservers", `run("resolvectl", "dns", "admin0")`, `DATA_DIR / "nameservers"`, "admin0 has no DHCP-provided nameservers", "DPU_ADMIN_CIDR", "DPU_ADMIN_GATEWAY", "NICO_CORE_API", "NICO_PXE_URL", "/api/v0/cloud-init/user-data", "/api/v0/tls/root_ca", "PXE bootstrap pending"} {
		if !strings.Contains(adapter, want) {
			t.Fatalf("behavioral FNN adapter is missing %q", want)
		}
	}
	for _, want := range []string{
		"is-fake-dpu = false", "root_ca", "machine_interface_id", "interface-id =", "version-check-secs = 600",
		`"block_devices": []`, `"infiniband_interfaces": []`, `"gpus": []`,
		`"memory_devices": []`, `"cpu_info": []`, `"switches": []`,
		`Unspecified Base Board Serial Number`, `Unspecified Chassis Board Serial Number`,
		`MACHINE_ID_RE = re.compile(r"spiffe://[^/]+/[^/]+/machine/([a-z0-9]+)")`,
	} {
		if !strings.Contains(adapter, want) {
			t.Fatalf("DPU self-registration contract is missing %q", want)
		}
	}
	if strings.Contains(adapter, "machine/([0-9a-fA-F-]{36})") {
		t.Fatal("DPU certificate parsing must not assume NICo machine IDs are UUIDs")
	}
	if strings.Contains(agentService, "--override-machine-id") {
		t.Fatal("real DPU agent must self-register instead of receiving a tower-selected machine ID")
	}
	if !strings.Contains(agentService, "/data:Z,ro") {
		t.Fatal("real DPU agent must consume the guest-owned hardware discovery snapshot")
	}
}

func readBehavioralDPUFile(t *testing.T, root string, path ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(append([]string{root}, path...)...))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
