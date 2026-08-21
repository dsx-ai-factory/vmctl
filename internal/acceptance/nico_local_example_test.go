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
		if dpu.SMBIOSManufacturer != "Nvidia" || dpu.SMBIOSProduct != "BlueField-3 DPU" || dpu.SMBIOSSerial != "MT0200000"+suffix+"0003" {
			t.Fatalf("DPU %d must expose its modeled platform through SMBIOS: %+v", number, dpu)
		}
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
		if dpu.Image != "nico-local/dpu-target" || dpu.NICModel != "virtio-net-pci" || dpu.Firmware != "/usr/share/qemu-efi-aarch64/QEMU_EFI.fd" ||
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
				t.Fatalf("%s %d must route authenticated Redfish power through vm daemon", role, number)
			}
			wantTarget := "nico-local-" + strings.TrimSuffix(role, "-bmc") + "-" + suffix
			if bmc.PowerTarget != wantTarget {
				t.Fatalf("%s %d power target = %q, want %q", role, number, bmc.PowerTarget, wantTarget)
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
	for _, want := range []string{"network export", "Multus", "Expected Machine", "provision.sh", "12 VMs", "five managed L2 networks", "private point-to-point", "PXE", "scout.efi", "real `dpu-agent`", "nico-hardware-shim", "nico-dpu-bootstrap", "verify-agents.sh", "verify-power-control.sh", "192.168.50.0/24", "allow_insecure_discovery", "`power_target`"} {
		if !strings.Contains(string(readme), want) {
			t.Fatalf("NICo local README is missing %q", want)
		}
	}
	for _, want := range []string{"nico-admin-cli", "CreateCredential", "infra-controller source", "RBAC changes"} {
		if !strings.Contains(string(readme), want) {
			t.Fatalf("NICo local README is missing the stock Core credential contract %q", want)
		}
	}
	provision, err := os.ReadFile(filepath.Join(root, "provision.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"/credential/bmc", "/credential/uefi", "NICO_SKIP_CREDENTIALS"} {
		if strings.Contains(string(provision), forbidden) {
			t.Fatalf("NICo local provisioner must not write Core credentials through REST: found %q", forbidden)
		}
	}
	for _, want := range []string{"api GET '/site?pageSize=100'", "api POST /expected-machine"} {
		if !strings.Contains(string(provision), want) {
			t.Fatalf("NICo local provisioner is missing Expected Machine REST operation %q", want)
		}
	}

	runScript, err := os.ReadFile(filepath.Join(root, "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(runScript), "application/vnd.oci.image.index.v1+json") {
		t.Fatal("NICo local registry probe must accept OCI image indexes")
	}
	for _, want := range []string{"build-arm64-nico.sh", "build-dpu-agent.sh", "build-pxe-artifacts.sh", "build-linux-arm64", "NICO_LOCAL_DPU_AGENT_IMAGE", "NICO_HARDWARE_SHIM_SOURCE", "PKR_VAR_nico_scout_binary", "nico-host-discovery", "nico-redfish-overlay", "start-power-controller.sh"} {
		if !strings.Contains(string(runScript), want) {
			t.Fatalf("NICo local runner is missing %q", want)
		}
	}
	if strings.Contains(string(runScript), "network-services/dpu") {
		t.Fatal("NICo local runner must build its DPU image from inside the example")
	}
	for _, name := range []string{
		"Image.pkr.hcl",
		"vm-nico-scout.service",
		"vm-nico-dpu-agent.service",
	} {
		if _, err := os.Stat(filepath.Join(root, "dpu", name)); err != nil {
			t.Fatalf("NICo local DPU image is missing %s: %v", name, err)
		}
	}
	dpuAgentService, err := os.ReadFile(filepath.Join(root, "dpu", "vm-nico-dpu-agent.service"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(dpuAgentService), "PartOf=nico-hardware-shim.service") {
		t.Fatal("real DPU agent must restart with its HBN shim dependency")
	}
	dpuImage, err := os.ReadFile(filepath.Join(root, "dpu", "Image.pkr.hcl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"cloudimg-arm64.img", `qemu_binary          = "qemu-system-aarch64"`, `accelerator          = "tcg"`, `machine_type         = "virt"`, `memory               = 4096`, `cpus                 = 4`, `efi_firmware_code`, `file:output/dpu/serial.log`, `NEEDRESTART_SUSPEND=1`, `"vm.arch"       = "aarch64"`, "build/linux-arm64", "target-arm64-local"} {
		if !strings.Contains(string(dpuImage), want) {
			t.Fatalf("NICo local DPU image is missing arm64 contract %q", want)
		}
	}
	serviceImages, err := os.ReadFile(filepath.Join(root, "arm64-services.Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--platform=$BUILDPLATFORM", "debian:bookworm-slim", "forge-dpu-agent", "forge-dhcp-server", "libudev.so.1"} {
		if !strings.Contains(string(serviceImages), want) {
			t.Fatalf("NICo local service image is missing arm64 contract %q", want)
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
	for _, want := range []string{"build/bin/vm", `"$VM_BIN" setup`, `"$VM_BIN" --state-dir "$STATE_DIR" list -q`, "vm-daemon.service", "host vsock port"} {
		if !strings.Contains(string(startPower), want) {
			t.Fatalf("NICo local power daemon launcher is missing %q", want)
		}
	}
	for _, forbidden := range []string{"systemd-run --user", "--pair", "NICO_VM_POWER_CONTROLLER_BIN"} {
		if strings.Contains(string(startPower), forbidden) {
			t.Fatalf("NICo local power daemon launcher retains legacy controller contract %q", forbidden)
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

	pxeBootDPUs, err := os.ReadFile(filepath.Join(root, "pxe-boot-dpus.sh"))
	if err != nil {
		t.Fatalf("read pxe-boot-dpus.sh: %v", err)
	}
	for _, want := range []string{"uname -m", `guest_arch" = "aarch64"`, "stale $guest_arch VM; recreating it as aarch64"} {
		if !strings.Contains(string(pxeBootDPUs), want) {
			t.Fatalf("pxe-boot-dpus.sh does not detect stale non-aarch64 DPUs: missing %q", want)
		}
	}
	imagerNetwork, err := os.ReadFile(filepath.Join(root, "boot-artifacts", "dhcp.network"))
	if err != nil {
		t.Fatalf("read imager DHCP profile: %v", err)
	}
	for _, want := range []string{"Path=pci-0000:00:03.0", "DHCP=yes", "ClientIdentifier=mac"} {
		if !strings.Contains(string(imagerNetwork), want) {
			t.Fatalf("imager DHCP profile does not isolate the admin NIC: missing %q", want)
		}
	}
	buildPXEArtifacts, err := os.ReadFile(filepath.Join(root, "build-pxe-artifacts.sh"))
	if err != nil {
		t.Fatalf("read build-pxe-artifacts.sh: %v", err)
	}
	if !strings.Contains(string(buildPXEArtifacts), `qcow-extra/etc/systemd/network/dhcp.network`) {
		t.Fatal("PXE artifact build does not install the admin-only DHCP profile")
	}
	for _, want := range []string{"build/bin/vm", "shell \"$machine\"", "uname -m", `guest_arch" = "aarch64"`, "refusing to install the aarch64 DPU boundary", "tar -C \"$staged\" -xf -", "for attempt in $(seq 1 60)", "build-linux-arm64", "build/linux-arm64/nico-hardware-shim", "target-arm64-local/aarch64-unknown-linux-gnu/release/forge-scout", "nico-flint", "/usr/local/bin/flint", "nico-dpu-bootstrap.service", "nico-hardware-shim.service", "vm-nico-scout.service", "vm-nico-dpu-agent.service"} {
		if !strings.Contains(string(refreshDPUShim), want) {
			t.Fatalf("NICo local DPU shim refresh is missing %q", want)
		}
	}

	attachScript, err := os.ReadFile(filepath.Join(root, "attach-nico.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"nico-local-pxe-artifacts", "x86_pxe_boot_url_override", "arm_pxe_boot_url_override", "initial_dpu_agent_upgrade_policy", "CARBIDE_STATIC_PXE_URL", "nico-vm-admin", "nico-vm-fabric", "192.168.49.202/24"} {
		if !strings.Contains(string(attachScript), want) {
			t.Fatalf("NICo local attachment is missing %q", want)
		}
	}
	if strings.Contains(string(attachScript), "nico-vm-host-") {
		t.Fatal("NICo attachment must not require host-link bridges that are not Multus attachments")
	}
	if !strings.Contains(string(attachScript), "rollout restart deployment/nico-pxe") {
		t.Fatal("NICo local attachment must refresh the mutable local PXE artifact tag")
	}
	for _, want := range []string{"ready_pod()", `select(.status.phase == "Running")`, `.type == "Ready"`, "sort_by(.metadata.creationTimestamp)"} {
		if !strings.Contains(string(attachScript), want) {
			t.Fatalf("NICo local attachment must select a live pod for verification: missing %q", want)
		}
	}
	pxePatch, err := os.ReadFile(filepath.Join(root, "k8s", "pxe-patch.json"))
	if err != nil {
		t.Fatal(err)
	}
	var patch map[string]any
	if err := json.Unmarshal(pxePatch, &patch); err != nil {
		t.Fatalf("NICo local PXE deployment patch is not valid JSON: %v", err)
	}
	if !strings.Contains(string(pxePatch), "cp -a /aarch64/.") || strings.Contains(string(pxePatch), "cp -a /x86_64/.") {
		t.Fatal("NICo local PXE deployment must stage the ARM64 artifact tree")
	}
	for _, artifact := range []string{"ipxe.efi", "qcow-imager.efi", "scout.efi", "nico-local-dpu.qcow2"} {
		if !strings.Contains(string(pxePatch), `test -s \"$destination/$artifact\"`) || !strings.Contains(string(pxePatch), artifact) {
			t.Fatalf("NICo local PXE init container must validate %q", artifact)
		}
	}
	for _, want := range []string{"nico-local-tftp", "/usr/local/bin/nico-local-tftpd", `"containerPort": 69`, `"protocol": "UDP"`} {
		if !strings.Contains(string(pxePatch), want) {
			t.Fatalf("NICo local PXE deployment must include the ARM iPXE TFTP handoff: missing %q", want)
		}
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
	for _, want := range []string{"NICO_LOCAL_DPU_NUMBERS", "blank_targets", "mktemp", "image: nico-local/dpu-target", "awk -v targets=", `stack validate -f "$recreate_manifest"`, "stack down --force", `stack up -f "$recreate_manifest"`, "NICO_LOCAL_DPU_AGENT_IMAGE"} {
		if !strings.Contains(string(pxeBootScript), want) {
			t.Fatalf("NICo local PXE recreation helper is missing %q", want)
		}
	}
	if strings.Contains(string(pxeBootScript), `stack up -f "$example_dir/vm.yaml"`) {
		t.Fatal("NICo local PXE recreation must not evaluate unrelated retained VMs")
	}
	artifactBuildScript, err := os.ReadFile(filepath.Join(root, "build-pxe-artifacts.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"boot-artifacts/disk-imaging.sh", "boot-artifacts/nico-local-disk-imaging.service", "multi-user.target.wants/nico-local-disk-imaging.service", "boot-artifacts/arm64.ipxe", "bin-arm64-efi/ipxe.efi", "CROSS_COMPILE=aarch64-linux-gnu-", "qcow-imager-aarch64", "nico-local-tftpd", "/aarch64/", "--package=qemu-block-extra"} {
		if !strings.Contains(string(artifactBuildScript), want) {
			t.Fatalf("NICo local artifact builder is missing %q", want)
		}
	}
	if strings.Contains(string(artifactBuildScript), "bin-arm64-efi/snponly.efi") {
		t.Fatal("NICo local PXE build must use iPXE's native ARM drivers for emulated virtio-net")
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
	diskImagingService, err := os.ReadFile(filepath.Join(root, "boot-artifacts", "nico-local-disk-imaging.service"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"After=network-online.target", "ExecStart=/opt/forge/disk_imaging.sh", "StandardOutput=journal+console", "WantedBy=multi-user.target"} {
		if !strings.Contains(string(diskImagingService), want) {
			t.Fatalf("NICo local disk imaging service is missing %q", want)
		}
	}

	relay, err := os.ReadFile(filepath.Join(root, "k8s", "dhcp-relay.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(relay), "2>/dev/termination-log") {
		t.Fatal("NICo local DHCP relay must preserve startup failures in its container status")
	}
	if !strings.Contains(string(relay), `in (b"\x02", b"\x05")`) {
		t.Fatal("NICo local DHCP relay must advertise the ARM HTTP boot URL in both DHCPOFFER and DHCPACK")
	}
	for _, want := range []string{"ADMIN_CLIENT_MACS", "BLANK_DPU_CLIENT_MACS", "020000010002", "192.168.49.1", "192.168.50.1", "def option_end", "replace_option(message, 54", "remove_option(message, 82)", "metadata_by_client", "for code in (5, 60, 93)", "for code in (43, 60)", "PXE_SERVER", "PXE_TFTP_SERVER_NAME", "PXE_HTTP_BOOT_URL", "PXE_TFTP_BOOT_FILE", "message[20:24] = PXE_SERVER", "append_option(message, 66, PXE_TFTP_SERVER_NAME)", "option_value(message, 67) is None", "next-server=", "SO_BINDTODEVICE", "select.select"} {
		if !strings.Contains(string(relay), want) {
			t.Fatalf("NICo local DHCP relay is missing %q", want)
		}
	}
	if !strings.Contains(string(relay), "/public/blobs/internal/aarch64/scout.efi") {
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
