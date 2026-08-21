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

func TestNICoLocalDPUHandsEnrollmentFromScoutToAgent(t *testing.T) {
	root := filepath.Join("..", "..")
	image := readBehavioralDPUFile(t, root, "examples", "nico-local", "dpu", "Image.pkr.hcl")
	runner := readBehavioralDPUFile(t, root, "examples", "nico-local", "run.sh")
	agentService := readBehavioralDPUFile(t, root, "examples", "nico-local", "dpu", "vm-nico-dpu-agent.service")
	scoutService := readBehavioralDPUFile(t, root, "examples", "nico-local", "dpu", "vm-nico-scout.service")
	for _, want := range []string{"nico_hardware_shim_binary", "nico_hardware_shim_service", "nico_dpu_bootstrap_binary", "nico_scout_binary", "nico-dpu-bootstrap.service", "nico-hardware-shim.service", "vm-nico-scout.service", "/usr/local/bin/nico-hardware-shim", "/usr/local/bin/nico-dpu-bootstrap", "/usr/local/bin/forge-scout", "ovs-vsctl --if-exists del-br br-vpc", "DPU_FABRIC_ADDRESS", "DPU_ADMIN_MAC", "DPU_FACTORY_MAC", "rename_interface \"$DPU_ADMIN_MAC\" admin0", "NICO_PXE_URL", "NICO_DNS_ADDRESSES", "agent_registry=$${NICO_DPU_AGENT_IMAGE%%/*}", "vm-nico-agent.conf", "insecure = true", "00-vm-nico-fabric.network", "Address=$fabric_address", "01-vm-nico-admin.network", "Name=admin0", "DHCP=ipv4", "ClientIdentifier=mac", "UseRoutes=no", "vm-nico-dpu-agent.service"} {
		if !strings.Contains(image, want) {
			t.Fatalf("DPU hardware-shim image contract is missing %q", want)
		}
	}
	if strings.Contains(image, "python3") || strings.Contains(image, "nico-fnn-adapter") {
		t.Fatal("NICo local DPU image must consume the standalone Go shim without a Python adapter")
	}
	for _, want := range []string{"NICO_HARDWARE_SHIM_SOURCE", "NICO_HARDWARE_SHIM_SOURCE/Justfile", "PKR_VAR_nico_hardware_shim_binary", "PKR_VAR_nico_hardware_shim_service", "PKR_VAR_nico_dpu_bootstrap_binary", "PKR_VAR_nico_dpu_bootstrap_service", "PKR_VAR_nico_scout_binary"} {
		if !strings.Contains(runner, want) {
			t.Fatalf("NICo local runner is missing standalone shim integration %q", want)
		}
	}
	if strings.Contains(agentService, "--override-machine-id") {
		t.Fatal("real DPU agent must self-register instead of receiving a tower-selected machine ID")
	}
	for _, want := range []string{"Type=oneshot", "forge-scout", "--mode standalone", "--machine-interface-id=${NICO_MACHINE_INTERFACE_ID}", "BindPaths=/var/lib/nico-hardware-shim/forge:/opt/forge"} {
		if !strings.Contains(scoutService, want) {
			t.Fatalf("real Scout enrollment handoff is missing %q", want)
		}
	}
	if !strings.Contains(agentService, "/var/lib/nico-hardware-shim/data:/data:Z,ro") ||
		!strings.Contains(agentService, "nico-dpu-bootstrap.service") ||
		!strings.Contains(agentService, "Requires=nico-dpu-bootstrap.service vm-nico-scout.service nico-hardware-shim.service") {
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
