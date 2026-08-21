package acceptance

import (
	"encoding/json"
	"errors"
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
	if len(config.Networks) != 5 {
		t.Fatalf("NICo local stack has %d networks, want two shared planes and three private host links", len(config.Networks))
	}
	for _, name := range []string{"bmc-admin", "fabric", "host-link-1", "host-link-2", "host-link-3"} {
		if _, ok := config.Networks[name]; !ok {
			t.Fatalf("NICo local stack is missing network %q", name)
		}
	}

	for number := 1; number <= 3; number++ {
		suffix := strconv.Itoa(number)
		host := config.VMs["nico-local-host-"+suffix]
		dpu := config.VMs["nico-local-dpu-"+suffix]
		hostLink := "host-link-" + suffix
		if host.Image != "nico-local/node" || host.NICModel != "virtio-net-pci,romfile=/usr/lib/ipxe/qemu/compat-256k-efi-virtio.rom" || host.Firmware != "/usr/share/ovmf/OVMF.fd" ||
			len(host.NICs) != 2 || host.NICs[0].Network != "bmc-admin" || host.NICs[1].Network != hostLink {
			t.Fatalf("host %d must span its PXE admin and private host-link planes: %+v", number, host)
		}
		if host.Env["ENDPOINT_MANAGEMENT_DHCP"].Value == nil || *host.Env["ENDPOINT_MANAGEMENT_DHCP"].Value != "true" {
			t.Fatalf("host %d must DHCP its NICo discovery interface", number)
		}
		for _, key := range []string{"NICO_HOST_DISCOVERY_MAC", "NICO_HOST_DISCOVERY_SERIAL", "NICO_CORE_API", "NICO_CORE_ADDRESS", "NICO_HOST_ADMIN_FALLBACK_ADDRESS", "NICO_PXE_URL"} {
			if _, ok := host.Env[key]; !ok {
				t.Fatalf("host %d is missing discovery environment contract %q", number, key)
			}
		}
		if dpu.Image != "nico-local/dpu-target" || dpu.NICModel != "virtio-net-pci,romfile=/usr/lib/ipxe/qemu/compat-256k-efi-virtio.rom" || dpu.Firmware != "/usr/share/ovmf/OVMF.fd" ||
			len(dpu.NICs) != 3 || dpu.NICs[0].Network != "bmc-admin" ||
			dpu.NICs[1].Network != "fabric" || dpu.NICs[2].Network != hostLink || !dpu.AllowEgress {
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
			if bmc.Env["NICO_REDFISH_POWER_VSOCK_PORT"].Value == nil || *bmc.Env["NICO_REDFISH_POWER_VSOCK_PORT"].Value != "4051" {
				t.Fatalf("%s %d must route authenticated Redfish power through the Go host controller", role, number)
			}
			if role == "dpu-bmc" && (bmc.Env["NICO_REDFISH_SYSTEM_ID"].Value == nil || *bmc.Env["NICO_REDFISH_SYSTEM_ID"].Value != "Bluefield") {
				t.Fatalf("DPU BMC %d must target the mock's Bluefield ComputerSystem", number)
			}
		}
		hostBMC := config.VMs["nico-local-host-bmc-"+suffix]
		if _, ok := hostBMC.Env["NICO_REDFISH_HOST_MAC"]; !ok {
			t.Fatalf("host BMC %d is missing the Go Redfish overlay interface", number)
		}
	}

	readme, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"network export", "Multus", "Expected Machine", "provision.sh", "12 VMs", "five managed L2 networks", "private point-to-point", "PXE", "scout.efi", "real `dpu-agent`", "nico-hardware-shim", "nico-dpu-bootstrap", "verify-agents.sh", "verify-power-control.sh", "192.168.50.0/24", "allow_insecure_discovery", "nico-vm-power-controller"} {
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
	for _, want := range []string{"build-dpu-agent.sh", "build-pxe-artifacts.sh", "NICO_LOCAL_DPU_AGENT_IMAGE", "NICO_HARDWARE_SHIM_SOURCE", "nico-host-discovery", "nico-redfish-overlay", "start-power-controller.sh"} {
		if !strings.Contains(string(runScript), want) {
			t.Fatalf("NICo local runner is missing %q", want)
		}
	}
	if strings.Contains(string(runScript), "network-services/dpu") {
		t.Fatal("NICo local runner must build its DPU image from inside the example")
	}
	for _, name := range []string{
		"Image.pkr.hcl",
		"vm-nico-dpu-agent.service",
	} {
		if _, err := os.Stat(filepath.Join(root, "dpu", name)); err != nil {
			t.Fatalf("NICo local DPU image is missing %s: %v", name, err)
		}
	}
	for _, name := range []string{"nico-fnn-adapter.py", "vm-nico-fnn-adapter.service"} {
		if _, err := os.Stat(filepath.Join(root, "dpu", name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("NICo local DPU image must not own obsolete Python shim file %s", name)
		}
	}
	bmcRunner, err := os.ReadFile(filepath.Join(root, "bmc", "run-bmc.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(bmcRunner), "--port 8443") || strings.Contains(string(bmcRunner), "port=443") {
		t.Fatal("both BMC roles must run behind the Go Redfish overlay on port 8443")
	}
	startPower, err := os.ReadFile(filepath.Join(root, "start-power-controller.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"systemd-run --user", "build/bin/vm", "nico-vm-power-controller", "nico-local-host-bmc-$number=nico-local-host-$number", "nico-local-dpu-bmc-$number=nico-local-dpu-$number"} {
		if !strings.Contains(string(startPower), want) {
			t.Fatalf("NICo local power controller launcher is missing %q", want)
		}
	}
	verifyPower, err := os.ReadFile(filepath.Join(root, "verify-power-control.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ForceRestart", "/proc/sys/kernel/random/boot_id", "shell \"$bmc\"", "shell \"$target\"", "system_id=Bluefield", "/run/nico-hardware-shim-ready"} {
		if !strings.Contains(string(verifyPower), want) {
			t.Fatalf("NICo local power verification is missing %q", want)
		}
	}
	bmcFirstBoot, err := os.ReadFile(filepath.Join(root, "bmc", "first-boot.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(bmcFirstBoot), "systemctl enable --now vm-nico-bmc.service nico-redfish-overlay.service") {
		t.Fatal("both BMC roles must enable the Go Redfish overlay")
	}
	refreshDPUShim, err := os.ReadFile(filepath.Join(root, "refresh-dpu-shim.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"build/bin/vm", "shell \"$machine\"", "tar -C \"$staged\" -xf -", "for attempt in $(seq 1 60)", "nico-dpu-bootstrap.service", "nico-hardware-shim.service", "vm-nico-dpu-agent.service"} {
		if !strings.Contains(string(refreshDPUShim), want) {
			t.Fatalf("NICo local DPU shim refresh is missing %q", want)
		}
	}

	attachScript, err := os.ReadFile(filepath.Join(root, "attach-nico.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"nico-local-pxe-artifacts", "x86_pxe_boot_url_override", "initial_dpu_agent_upgrade_policy", "CARBIDE_STATIC_PXE_URL", "nico-vm-host-1", "192.168.49.202/24"} {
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
	refreshHosts, err := os.ReadFile(filepath.Join(root, "refresh-host-discovery.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"host-bmc-[123]", "dpu-bmc-[123]", "stack down --force", "stack up", "DPU-agent VMs remained running"} {
		if !strings.Contains(string(refreshHosts), want) {
			t.Fatalf("NICo local host discovery refresh is missing %q", want)
		}
	}
	if strings.Contains(string(refreshHosts), `stack up -f "$example_dir/vm.yaml"`) || !strings.Contains(string(refreshHosts), `stack up -f "$refresh_manifest"`) {
		t.Fatal("host discovery refresh must not evaluate unrelated mutable DPU image tags")
	}
	refreshBMCs, err := os.ReadFile(filepath.Join(root, "refresh-bmc-overlay.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"awk '", "nico-local-(host|dpu)-bmc-[123]", `stack validate -f "$refresh_manifest"`, `stack up -f "$refresh_manifest"`, "start-power-controller.sh"} {
		if !strings.Contains(string(refreshBMCs), want) {
			t.Fatalf("NICo local BMC refresh is missing scoped rollout contract %q", want)
		}
	}
	if strings.Contains(string(refreshBMCs), `stack up -f "$example_dir/vm.yaml"`) {
		t.Fatal("BMC refresh must not evaluate unrelated mutable host/DPU image tags")
	}
	for _, want := range []string{"blank_targets", "mktemp", "image: nico-local/dpu-target", "stack validate", "stack down --force", "stack up", "NICO_LOCAL_DPU_AGENT_IMAGE"} {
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
	for _, want := range []string{"ADMIN_CLIENT_MACS", "BLANK_DPU_CLIENT_MACS", "020000010002", "192.168.49.1", "192.168.50.1", "def option_end", "replace_option(message, 54", "remove_option(message, 82)", "metadata_by_client", "for code in (5, 60, 93)", "PXE_BOOT_URL", "option_value(message, 67) is None", "SO_BINDTODEVICE", "select.select"} {
		if !strings.Contains(string(relay), want) {
			t.Fatalf("NICo local DHCP relay is missing %q", want)
		}
	}
	if !strings.Contains(string(relay), "/public/blobs/internal/x86_64/scout.efi") {
		t.Fatal("NICo local blank-DPU bootstrap must use the NICo-hosted scout UKI directly")
	}

	configureVpc, err := os.ReadFile(filepath.Join(root, "configure-vpc.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"NICO_REST_TOKEN_FILE", "127.0.0.1:30388/v2/org/ncx/nico",
		"/service-account/current", "/tenant/current", "/expected-machine?pageSize=100", "/machine/$host1_id?includeMetadata=true", "/vpc-prefix",
		"rest POST /ipblock", "rest POST /allocation", "rest POST /vpc", "rest POST /instance", "rest DELETE",
		"nico-local-two-hosts", "nico-local-host-network", "020000010004",
		"020000020004", "020000030004", "networkVirtualizationType: \"FNN\"",
		"nico-local-site-network", "nico-local-network-allocation", "10.123.0.8",
		"vpcPrefixId: $prefix", "isPhysical: true", "NICO_LOCAL_VPC_REBOOT_HOSTS",
		"stop \"nico-local-host-$number\"", "start \"nico-local-host-$number\"",
	} {
		if !strings.Contains(string(configureVpc), want) {
			t.Fatalf("NICo local VPC configuration is missing %q", want)
		}
	}
	if strings.Contains(string(configureVpc), "client_secret") {
		t.Fatal("NICo local VPC configuration must consume a bearer token, not a client secret")
	}
	deploymentFailures, err := os.ReadFile(filepath.Join(repoRoot(t), "DEPLOYMENT_FAILURES.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"V1-MOCK", "large-ai-factory", "cluster seed-data contamination"} {
		if !strings.Contains(string(deploymentFailures), want) {
			t.Fatalf("deployment failure notes are missing %q", want)
		}
	}

	verifyVpc, err := os.ReadFile(filepath.Join(root, "verify-vpc.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"10.123.0.12", "10.123.0.13", "10.123.0.11", "dump-flows",
		"has no NICo dataplane but still owns br-vpc",
		"dl_vlan", "mod_vlan_vid", "strip_vlan", "push_vlan", "pop_vlan",
	} {
		if !strings.Contains(string(verifyVpc), want) {
			t.Fatalf("NICo local VPC verification is missing %q", want)
		}
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}
