package acceptance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	vmstack "github.com/awrenn/vm/internal/stack"
)

func TestNICoLocalExampleTopology(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "nico-local")
	config, err := vmstack.Load(filepath.Join(root, "vm.yaml"))
	if err != nil {
		t.Fatalf("NICo local stack does not validate: %v", err)
	}
	if len(config.VMs) != 12 {
		t.Fatalf("NICo local stack has %d VMs, want three host/DPU/BMC quartets", len(config.VMs))
	}
	if len(config.Networks) != 3 {
		t.Fatalf("NICo local stack has %d networks, want bmc-admin, fabric, and host", len(config.Networks))
	}
	for _, name := range []string{"bmc-admin", "fabric", "host"} {
		if _, ok := config.Networks[name]; !ok {
			t.Fatalf("NICo local stack is missing network %q", name)
		}
	}

	for number := 1; number <= 3; number++ {
		suffix := strconv.Itoa(number)
		host := config.VMs["nico-local-host-"+suffix]
		dpu := config.VMs["nico-local-dpu-"+suffix]
		if host.Image != "nico-local/node" || len(host.NICs) != 1 || host.NICs[0].Network != "host" {
			t.Fatalf("host %d must be host-link-only: %+v", number, host)
		}
		if dpu.Image != "nico-local/dpu-target" || dpu.NICModel != "virtio-net-pci,romfile=/usr/lib/ipxe/qemu/compat-256k-efi-virtio.rom" || dpu.Firmware != "/usr/share/ovmf/OVMF.fd" ||
			len(dpu.NICs) != 3 || dpu.NICs[0].Network != "bmc-admin" ||
			dpu.NICs[1].Network != "fabric" || dpu.NICs[2].Network != "host" || !dpu.AllowEgress {
			t.Fatalf("DPU %d must PXE boot with admin first and span all three planes: %+v", number, dpu)
		}
		for _, key := range []string{"DPU_CONTROL_MODE", "DPU_ADMIN_CIDR", "NICO_CORE_API", "NICO_PXE_URL", "NICO_DPU_AGENT_IMAGE"} {
			if _, ok := dpu.Env[key]; !ok {
				t.Fatalf("DPU %d is missing environment contract %q", number, key)
			}
		}
		for _, role := range []string{"host-bmc", "dpu-bmc"} {
			bmc := config.VMs["nico-local-"+role+"-"+suffix]
			if bmc.Image != "nico-local/bmc" || len(bmc.NICs) != 1 || bmc.NICs[0].Network != "bmc-admin" || !bmc.AllowEgress {
				t.Fatalf("%s %d must expose Redfish on bmc-admin with pull-only egress: %+v", role, number, bmc)
			}
		}
	}

	readme, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"network export", "Multus", "Expected Machine", "provision.sh", "12 VMs", "three managed L2 networks", "PXE", "scout.efi", "real `dpu-agent`", "verify-agents.sh", "192.168.50.0/24", "allow_insecure_discovery"} {
		if !strings.Contains(string(readme), want) {
			t.Fatalf("NICo local README is missing %q", want)
		}
	}

	runScript, err := os.ReadFile(filepath.Join(root, "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(runScript), "application/vnd.oci.image.index.v1+json") {
		t.Fatal("NICo local registry probe must accept OCI image indexes")
	}
	for _, want := range []string{"build-dpu-agent.sh", "build-pxe-artifacts.sh", "NICO_LOCAL_DPU_AGENT_IMAGE"} {
		if !strings.Contains(string(runScript), want) {
			t.Fatalf("NICo local runner is missing %q", want)
		}
	}
	if strings.Contains(string(runScript), "network-services/dpu") {
		t.Fatal("NICo local runner must build its DPU image from inside the example")
	}
	for _, name := range []string{
		"Image.pkr.hcl",
		"nico-fnn-adapter.py",
		"vm-nico-dpu-agent.service",
		"vm-nico-fnn-adapter.service",
	} {
		if _, err := os.Stat(filepath.Join(root, "dpu", name)); err != nil {
			t.Fatalf("NICo local DPU image is missing %s: %v", name, err)
		}
	}

	attachScript, err := os.ReadFile(filepath.Join(root, "attach-nico.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"nico-local-pxe-artifacts", "x86_pxe_boot_url_override", "initial_dpu_agent_upgrade_policy", "CARBIDE_STATIC_PXE_URL", "nico-vm-host", "192.168.49.202/24"} {
		if !strings.Contains(string(attachScript), want) {
			t.Fatalf("NICo local attachment is missing %q", want)
		}
	}
	if !strings.Contains(string(attachScript), "rollout restart deployment/nico-pxe") {
		t.Fatal("NICo local attachment must refresh the mutable local PXE artifact tag")
	}
	pxePatch, err := os.ReadFile(filepath.Join(root, "k8s", "pxe-patch.json"))
	if err != nil {
		t.Fatal(err)
	}
	var patch map[string]any
	if err := json.Unmarshal(pxePatch, &patch); err != nil {
		t.Fatalf("NICo local PXE deployment patch is not valid JSON: %v", err)
	}
	pxeBootScript, err := os.ReadFile(filepath.Join(root, "pxe-boot-dpus.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"blank_targets", "mktemp", "stack validate", "stack down --force", "stack up", "NICO_LOCAL_DPU_AGENT_IMAGE"} {
		if !strings.Contains(string(pxeBootScript), want) {
			t.Fatalf("NICo local PXE recreation helper is missing %q", want)
		}
	}
	artifactBuildScript, err := os.ReadFile(filepath.Join(root, "build-pxe-artifacts.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"boot-artifacts/disk-imaging.sh", "--package=qemu-block-extra"} {
		if !strings.Contains(string(artifactBuildScript), want) {
			t.Fatalf("NICo local artifact builder is missing %q", want)
		}
	}
	if strings.Contains(string(artifactBuildScript), "network-services/dpu") {
		t.Fatal("NICo local artifact builder must consume the example-owned DPU image")
	}
	diskImager, err := os.ReadFile(filepath.Join(root, "boot-artifacts", "disk-imaging.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"set -euo pipefail", "sha256sum", "qemu-img convert", "-f qcow2", "\"$image_url\" \"$image_disk\""} {
		if !strings.Contains(string(diskImager), want) {
			t.Fatalf("NICo local bounded-memory disk imager is missing %q", want)
		}
	}
	if strings.Contains(string(diskImager), "curl -O") {
		t.Fatal("NICo local disk imager must not stage the full qcow in its RAM-backed root")
	}

	relay, err := os.ReadFile(filepath.Join(root, "k8s", "dhcp-relay.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ADMIN_CLIENT_MACS", "192.168.49.1", "192.168.50.1", "def option_end", "replace_option(message, 54", "remove_option(message, 82)", "metadata_by_client", "for code in (5, 60, 93)", "PXE_BOOT_URL", "option_value(message, 67) is None", "SO_BINDTODEVICE", "select.select"} {
		if !strings.Contains(string(relay), want) {
			t.Fatalf("NICo local DHCP relay is missing %q", want)
		}
	}
}
