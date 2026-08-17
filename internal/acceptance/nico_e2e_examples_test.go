package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	vmstack "github.com/awrenn/vm/internal/stack"
)

func TestNICoE2EControlPlaneTopology(t *testing.T) {
	path := filepath.Join("..", "..", "examples", "nico-e2e", "vm.yaml")
	config, err := vmstack.Load(path)
	if err != nil {
		t.Fatalf("NICo stack does not validate: %v", err)
	}

	if len(config.VMs) != 13 {
		t.Fatalf("NICo tier has %d VMs, want gateway, three controllers, tower, two workloads, two DPUs, and four BMCs", len(config.VMs))
	}
	if len(config.Networks) != 5 {
		t.Fatalf("NICo tier has %d networks, want site-controller, OOB, admin, and two private workload links", len(config.Networks))
	}
	for _, name := range []string{"site-controller", "oob", "admin", "workload-1", "workload-2"} {
		if _, ok := config.Networks[name]; !ok {
			t.Fatalf("topology is missing %q network", name)
		}
	}

	gateway := config.VMs["nico-gateway"]
	if gateway.Image != "nico-e2e/gateway" || !gateway.AllowEgress || len(gateway.NICs) != 3 ||
		gateway.NICs[2].Network != "admin" || gateway.NICs[2].IP != "10.124.0.1/24" {
		t.Fatalf("gateway must route the control, OOB, and admin planes: %+v", gateway)
	}
	if len(gateway.Publish) != 1 || gateway.Publish[0].HostPort != 8443 ||
		gateway.Publish[0].GuestPort != 8443 || gateway.Publish[0].Protocol != "tcp" {
		t.Fatalf("gateway must publish the NICo UI on host port 8443: %+v", gateway.Publish)
	}
	for index, variable := range []string{"NICO_GATEWAY_SITE_MAC", "NICO_GATEWAY_OOB_MAC", "NICO_GATEWAY_ADMIN_MAC"} {
		value := gateway.Env[variable].Value
		if value == nil || *value != gateway.NICs[index].MAC {
			t.Fatalf("gateway %s must identify NIC %d by its configured MAC: %+v", variable, index, gateway)
		}
	}

	macs := make(map[string]string)
	for index, name := range []string{"site-controller-1", "site-controller-2", "site-controller-3"} {
		controller, ok := config.VMs[name]
		if !ok {
			t.Fatalf("topology is missing %q", name)
		}
		if controller.AllowEgress || len(controller.NICs) != 2 {
			t.Fatalf("%s must have two isolated NICs and no direct egress: %+v", name, controller)
		}
		if controller.NICs[0].Network != "site-controller" || controller.NICs[1].Network != "oob" {
			t.Fatalf("%s NIC order does not preserve control and OOB planes: %+v", name, controller.NICs)
		}
		if controller.NICs[0].IP != "10.120.0.1"+string(rune('1'+index))+"/24" ||
			controller.NICs[1].IP != "10.121.0.1"+string(rune('1'+index))+"/24" {
			t.Fatalf("%s does not have its stable dual-plane addresses: %+v", name, controller.NICs)
		}
		for _, nic := range controller.NICs {
			if prior, exists := macs[nic.MAC]; exists {
				t.Fatalf("%s and %s share MAC %q", name, prior, nic.MAC)
			}
			macs[nic.MAC] = name
		}
	}
	tower := config.VMs["nico-tower"]
	if !tower.AllowEgress || len(tower.NICs) != 1 || tower.NICs[0].Network != "site-controller" ||
		tower.NICs[0].IP != "10.120.0.10/24" || len(tower.DependsOn) != 5 {
		t.Fatalf("tower must follow all controllers and DPUs on the site-controller plane: %+v", tower)
	}
	token := tower.Env["NICO_TOWER_TOKEN"]
	if token.ValueFrom == nil || token.ValueFrom.Env != "NICO_E2E_TOWER_TOKEN" {
		t.Fatalf("tower token is not sourced at stack-up time: %+v", token)
	}
	adapterToken := tower.Env["NICO_DPU_BOOTSTRAP_TOKEN"]
	if adapterToken.ValueFrom == nil || adapterToken.ValueFrom.Env != "NICO_E2E_DPU_TOKEN" {
		t.Fatalf("tower adapter token is not sourced at stack-up time: %+v", adapterToken)
	}
	for index := 1; index <= 2; index++ {
		workloadName := "nico-workload-" + string(rune('0'+index))
		dpuName := "nico-dpu-" + string(rune('0'+index))
		linkName := "workload-" + string(rune('0'+index))
		workload := config.VMs[workloadName]
		dpu := config.VMs[dpuName]
		if workload.Image != "profile/network-services/endpoint" || dpu.Profile != "network-services/dpu" ||
			len(workload.NICs) != 2 || len(dpu.NICs) != 3 || workload.NICs[0].Network != linkName ||
			workload.NICs[1].Network != "site-controller" ||
			dpu.NICs[0].Network != linkName || dpu.NICs[1].Network != "site-controller" ||
			dpu.NICs[2].Network != "admin" || dpu.NICs[2].IP != "" {
			t.Fatalf("invalid workload/DPU pair %d: workload=%+v dpu=%+v", index, workload, dpu)
		}
		adminMAC := dpu.Env["DPU_ADMIN_MAC"].Value
		factoryMAC := dpu.Env["DPU_FACTORY_MAC"].Value
		pxeURL := dpu.Env["NICO_PXE_URL"].Value
		if adminMAC == nil || *adminMAC != dpu.NICs[2].MAC ||
			factoryMAC == nil || *factoryMAC == *adminMAC ||
			pxeURL == nil || *pxeURL != "http://10.121.0.163:8080" {
			t.Fatalf("%s must bootstrap its real agent from NICo DHCP/PXE: %+v", dpuName, dpu.Env)
		}
		mode := dpu.Env["DPU_CONTROL_MODE"].Value
		if mode == nil || *mode != "nico-dpu-agent" {
			t.Fatalf("%s does not select the real NICo agent path", dpuName)
		}
		for _, role := range []string{"host", "dpu"} {
			bmcName := "nico-" + role + "-bmc-" + string(rune('0'+index))
			bmc := config.VMs[bmcName]
			if bmc.Image != "nico-e2e/bmc" || len(bmc.NICs) != 1 ||
				bmc.NICs[0].Network != "oob" || bmc.NICs[0].IP != "" {
				t.Fatalf("%s must be a DHCP-only OOB BMC guest: %+v", bmcName, bmc)
			}
			configuredRole := bmc.Env["BMC_MACHINE_ROLE"].Value
			if configuredRole == nil || *configuredRole != role {
				t.Fatalf("%s has the wrong Redfish role: %+v", bmcName, configuredRole)
			}
		}
		attachments := 0
		for _, machine := range config.VMs {
			for _, nic := range machine.NICs {
				if nic.Network == linkName {
					attachments++
				}
			}
		}
		if attachments != 2 {
			t.Fatalf("private link %s has %d attachments, want workload and its DPU", linkName, attachments)
		}
	}
}

func TestNICoE2EControlPlaneWorkflow(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "nico-e2e")
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	towerStatus := read("tower/status.py")
	for _, want := range []string{"def last_output():", "last output:"} {
		if !strings.Contains(towerStatus, want) {
			t.Fatalf("tower status endpoint is missing live diagnostic %q", want)
		}
	}

	bootstrap := read("site-controller/first-boot.sh")
	for _, want := range []string{
		"flannel-iface: enp0s3",
		"addresses: [$K3S_OOB_ADDRESS/24]",
		"to: 10.124.0.0/24",
		"via: 10.121.0.1",
		"INSTALL_K3S_SKIP_DOWNLOAD=true",
		"token-auth-file=/etc/rancher/k3s/nico-tower-tokens.csv",
		"K3S_CLUSTER_TOKEN",
		"K3S_CLUSTER_TOKEN must contain exactly 64 hexadecimal characters",
		"vm-nico-k3s-token-fingerprint",
	} {
		if !strings.Contains(bootstrap, want) {
			t.Fatalf("bootstrap script is missing %q", want)
		}
	}

	gatewayImage := read("gateway/Image.pkr.hcl")
	for _, want := range []string{
		"vm-nico-registry-proxy.service",
		"vm-nico-api-proxy.service",
		"vm-nico-dhcp-relay.service",
		"NICO_GATEWAY_ADMIN_MAC",
		"rename_interface \"$NICO_GATEWAY_SITE_MAC\" site0",
		"rename_interface \"$NICO_GATEWAY_OOB_MAC\" oob0",
		"rename_interface \"$NICO_GATEWAY_ADMIN_MAC\" admin0",
		"addresses: [10.124.0.1/24]",
		"dhcrelay -d -4 -i oob0 -i admin0 10.121.0.160",
		"TCP-LISTEN:8443,reuseaddr,fork TCP:10.120.0.176:443",
	} {
		if !strings.Contains(gatewayImage, want) {
			t.Fatalf("gateway image is missing %q", want)
		}
	}
	bmcImage := read("bmc/Image.pkr.hcl")
	bmcBoot := read("bmc/first-boot.sh")
	bmcRun := read("bmc/run-bmc.sh")
	for _, want := range []string{
		"vm-nico-bmc.service",
		"podman",
		`disk_size            = "8G"`,
		"/run/vm-nico-bmc-ready",
	} {
		if !strings.Contains(bmcImage, want) {
			t.Fatalf("BMC image is missing %q", want)
		}
	}
	for _, want := range []string{
		"dhcp4: true",
		"dhcp-identifier: mac",
		"BMC_MAC",
		`if [ "$BMC_MACHINE_ROLE" = dpu ]`,
		"VendorClassIdentifier=NVIDIA/BF/BMC",
	} {
		if !strings.Contains(bmcBoot, want) {
			t.Fatalf("BMC first boot is missing %q", want)
		}
	}
	for _, want := range []string{
		"--machine-role \"$BMC_MACHINE_ROLE\"",
		"--state-backend internal",
		"--hardware-profile generic_ami",
		"--instance-index \"$BMC_INSTANCE_INDEX\"",
		`if [ "$BMC_MACHINE_ROLE" = dpu ]`,
		`set -- "$@" --dpu-index 0`,
	} {
		if !strings.Contains(bmcRun, want) {
			t.Fatalf("BMC runner is missing %q", want)
		}
	}

	versions := read("versions.env")
	if !strings.Contains(versions, "NICO_GIT_REVISION=0838a985c3c4bcd2c38471ff85812f36882968ce") {
		t.Fatal("NICo source revision is not pinned")
	}

	controllerImage := read("site-controller/Image.pkr.hcl")
	if !strings.Contains(controllerImage, `disk_size        = "40G"`) {
		t.Fatal("NICo site-controller image must reserve enough disk for Core and its prerequisites")
	}

	deploy := read("deploy-nico.sh")
	for _, want := range []string{
		"health --wait --timeout 75m nico-tower",
		"verify-nico.sh",
	} {
		if !strings.Contains(deploy, want) {
			t.Fatalf("NICo deployment waiter is missing %q", want)
		}
	}

	towerDeploy := read("tower/deploy.sh")
	for _, want := range []string{
		"cat >>/opt/nico/src/helm-prereqs/.helmignore",
		".cache/",
		".kube/",
		"operators/",
		"NICO_IMAGE_REGISTRY",
		"NICO_CORE_IMAGE_TAG",
		"exactly three Ready Kubernetes nodes",
		"--skip-dpf --skip-flow",
		"NICO_REST_IMAGE_TAG",
		"/opt/nico/bin/nico-agent-enroll",
		"discovering-guest-managed-hosts",
		"--core-values /opt/nico/lab-values/nico-core.yaml",
		"--metallb-config /opt/nico/lab-values/metallb.yaml",
		"volumeSize: \"2Gi\"",
		"machines/bmc/site/root",
		"site_root_password = os.environ['NICO_DPU_BOOTSTRAP_TOKEN'][:20]",
		"expected one upstream Vault KV seed list",
		"nico-e2e-dpu-uefi",
		"nico-e2e-host-uefi",
		"expected one upstream UEFI credential placeholder",
		"/opt/nico/lab-values/vault.yaml",
		"Install pg_trgm on nico_rest",
		"CoreGrpcClient: Successfully connected to server",
		`grep "CoreGrpcClient: Successfully connected to server" >\/dev\/null`,
		"TEMPORAL_INVENTORY_SCHEDULE: \"@every 10s\"",
		"/opt/nico/src/helm-prereqs/values/nico-site-agent.yaml",
		"Waiting for REST Postgres initialization to finish",
		"PostgreSQL init process complete|Skipping initialization",
		"REST Postgres did not finish initialization before Keycloak setup",
		"progress checking-nico-postgresql",
		"progress reconciling-nico-vault-unseal",
		"timeout 15m bash ./unseal_vault.sh",
		"progress checking-nico-vault",
		"progress checking-nico-service-addresses",
		"progress checking-nico-storage",
		"progress probing-nico-api",
		"timeout 6m kubectl wait",
		"--for=jsonpath='{.status.PostgresClusterStatus}'=Running",
		"--for=jsonpath='{.status.readyReplicas}'=3",
		"kubectl --request-timeout=10s get",
		"curl -kfsS --connect-timeout 5 --max-time 20",
		`token: "$NICO_TOWER_TOKEN"`,
		"NICO_TOWER_TOKEN must contain exactly 64 hexadecimal characters",
		"tower Kubernetes token fingerprint:",
	} {
		if !strings.Contains(towerDeploy, want) {
			t.Fatalf("tower deployment script is missing %q", want)
		}
	}
	towerBoot := read("tower/first-boot.sh")
	for _, want := range []string{
		"tail -n 1000",
		"error|failed|failure|timed out|timeout|unavailable|crashloop|back-off",
		`detail=$(printf '%.450s' "$detail")`,
	} {
		if !strings.Contains(towerBoot, want) {
			t.Fatalf("tower failure diagnostics are missing %q", want)
		}
	}
	for _, want := range []string{
		`detail.encode("latin-1", errors="replace").decode("latin-1")`,
		`self.send_header("X-VM-Probe-Detail", detail)`,
	} {
		if !strings.Contains(towerStatus, want) {
			t.Fatalf("tower status endpoint is missing HTTP-header sanitization %q", want)
		}
	}
	if strings.Contains(towerDeploy, `/^# Install pg_trgm on nico_rest/`) {
		t.Fatal("tower deployment must not remove upstream pg_trgm provisioning")
	}
	for _, want := range []string{
		"app.kubernetes.io/name=nico-dhcp",
		".restartCount == 0",
		"statefulset/nico-dns",
		"deployment/nico-unbound",
		"statefulset/nico-ntp",
		"deployment/nico-pxe",
		"service/unbound-external-udp",
		"service/unbound-external-tcp",
		"service/nico-ntp-external-0",
		"service/nico-pxe-external",
		"checking-dpu-compatibility-dns",
		"drill @127.0.0.1",
	} {
		if !strings.Contains(towerDeploy, want) {
			t.Fatalf("tower deployment is missing NICo network-service readiness contract %q", want)
		}
	}
	towerImage := read("tower/Image.pkr.hcl")
	for _, want := range []string{
		"0838a985c3c4bcd2c38471ff85812f36882968ce",
		"sudo git -C /opt/nico/src fetch --depth 1 origin $NICO_GIT_REVISION",
		`transport = "vsock"`,
	} {
		if !strings.Contains(towerImage, want) {
			t.Fatalf("tower image is missing %q", want)
		}
	}
	vpcController := read("tower/nico-vpc.sh")
	for _, want := range []string{
		"/service-account/current",
		"Host: keycloak.nico-rest:8082",
		"networkVirtualizationType:\"FNN\"",
		"routingProfile:\"external\"",
		"flock 9",
		"delete_and_wait",
		"/vpc-prefix",
		"api POST /instance",
		"wait_status \"/instance/$instance_id\" Ready",
		"current=$(hbn_status \"$ip\")",
		"probe 10.120.0.31 10.123.0.3",
	} {
		if !strings.Contains(vpcController, want) {
			t.Fatalf("tower VPC controller is missing %q", want)
		}
	}
	for _, forbidden := range []string{"adapter 10.120", "/v1/config"} {
		if strings.Contains(vpcController, forbidden) {
			t.Fatalf("tower VPC controller retains direct dataplane programming %q", forbidden)
		}
	}
	for _, hostScript := range []string{"run-control-plane.sh", "verify-control-plane.sh", "verify-vpc-state.sh", "verify-vpc-lifecycle.sh"} {
		if strings.Contains(read(hostScript), "vm shell") {
			t.Fatalf("host script %s must not orchestrate guests through vm shell", hostScript)
		}
	}

	buildCore := read("build-nico-core.sh")
	if strings.Contains(towerDeploy, "machine-a-tron") || strings.Contains(buildCore, "machine-a-tron") {
		t.Fatal("NICo E2E must discover guest machines without machine-a-tron")
	}
	agentEnroll := read("tower/nico-agent-enroll.sh")
	for _, want := range []string{
		"api PUT /credential/bmc",
		"api POST /expected-machine",
		"fallbackDPUSerialNumbers",
		"defaultBmcPassword:\"factory_password\"",
		"CURL=(curl --connect-timeout 5 --max-time 20)",
		"sleep 1",
		"kill -KILL \"$keycloak_forward\" \"$rest_forward\"",
		"progress looking-up-nico-site",
		"progress waiting-for-nico-site-registration",
		"deadline=$((SECONDS + 600))",
		"site_status\" = Registered",
		"timed out waiting for NICo site",
		"progress configuring-bmc-credential",
		"progress listing-expected-machines",
		"progress \"registering-expected-machine-$number\"",
		"progress waiting-for-dpu-pxe-bootstrap-and-self-enrollment",
		"DPU agents to bootstrap through NICo DHCP/PXE",
		".agent.bootstrap_pending",
		"progress verifying-site-explorer-dpu-associations",
		".agent.discovery_serial",
		"nico-api-web-basic-auth",
		"https://10.120.0.176/admin/machine.json",
		".associated_dpu_machine_ids",
		".associated_host_machine_id",
		".discovery_info.dmi_data.product_serial",
		"Site Explorer's bidirectional host/DPU associations",
		"deadline=$((SECONDS + 900))",
		"curl --connect-timeout 2 --max-time 5",
		"failed_polls[$index]=$((failed_polls[$index] + 1))",
		"ERROR: DPU \\($number) service: enrolled=\\(.agent.enrolled)",
		"ERROR: DPU \\($number) log: \" + .",
		"cp \"$diagnostic\" /var/lib/nico-tower/failed",
	} {
		if !strings.Contains(agentEnroll, want) {
			t.Fatalf("NICo agent enrollment is missing production BMC discovery step %q", want)
		}
	}
	if strings.Contains(agentEnroll, "seq 1 180") {
		t.Fatal("DPU enrollment and association must use wall-clock deadlines")
	}
	if strings.Contains(agentEnroll, "wait \"$keycloak_forward\" \"$rest_forward\"") {
		t.Fatal("port-forward cleanup must not wait indefinitely after an enrollment failure")
	}
	for _, forbidden := range []string{"/v1/enroll", "dpu_interface_ids", "nico-api-certificate"} {
		if strings.Contains(agentEnroll, forbidden) {
			t.Fatalf("tower must not supply DPU bootstrap identity through %q", forbidden)
		}
	}
	for _, want := range []string{
		"Dockerfile.build-container-x86_64",
		"Dockerfile.runtime-container-x86_64",
		"Dockerfile.release-container-sa-x86_64",
		"nvmetal-carbide:$tag",
		"Dockerfile.$image",
		"forge-dpu-agent:$tag",
		"crates/bmc-mock/Dockerfile",
		"bmc-mock:$tag",
		"nico-rest-api",
		"--platform linux/amd64 --push",
		"pxe/scout-firmware-scripts",
		"disable sparse checkout or use a complete clone",
	} {
		if !strings.Contains(buildCore, want) {
			t.Fatalf("local NICo Core build is missing %q", want)
		}
	}

	coreValues := read("values/nico-core.yaml")
	for _, want := range []string{
		"hostname: nico-api.lab.nico",
		"metallb.universe.tf/loadBalancerIPs: \"10.120.0.176\"",
		"secretName: nico-system.nico.nico-pg-cluster.credentials",
		"site_explorer]",
		"dhcp_servers = [\"10.121.0.160\"]",
		"allow_insecure_discovery = false",
		"site_explorer]\n      enabled = true",
		"[networks.admin]\n      type = \"admin\"\n      prefix = \"10.124.0.0/24\"",
		"[networks.oob]\n      type = \"underlay\"\n      prefix = \"10.121.0.0/24\"",
		"nico-dhcp:\n  enabled: true",
		"metallb.universe.tf/loadBalancerIPs: \"10.121.0.160\"",
		"renewTimer: 30",
		"rebindTimer: 45",
		"validLifetime: 60",
		"nameservers: \"10.121.0.161\"",
		"ntpServer: \"10.121.0.162\"",
		"provisioningServer: \"10.121.0.163\"",
		"nico-dns:\n  enabled: true",
		"nico-dns:\n  enabled: true\n  replicas: 1\n  listenAddress: \"0.0.0.0:53\"",
		"nico-ntp:\n  enabled: true",
		"4.8@sha256:9ee7c0c9ba91d65c4fe9b9b45577a3c1470a887656cafec0b605b96c7b433d0a",
		"nico-pxe:\n  enabled: true",
		"unbound:\n  # Real DPU agents resolve these production compatibility names after",
		"1.22.0@sha256:76906da36d1806f3387338f15dcf8b357c51ce6897fb6450d6ce010460927e90",
		"metallb.universe.tf/loadBalancerIPs: \"10.121.0.161\"",
		"carbide-api.forge",
		"carbide-pxe.forge",
		"carbide-ntp.forge",
		"unbound.forge",
		"# PXE resolves the machine interface from the request source address",
		"externalService:\n    # PXE resolves the machine interface from the request source address, so\n    # the load balancer must preserve each DPU guest's admin address.\n    enabled: true\n    externalTrafficPolicy: Local\n    annotations:\n      metallb.universe.tf/loadBalancerIPs: \"10.121.0.163\"",
		"[fnn.routing_profiles.INTERNAL]",
		"[pools.external-vpc-vni]",
		"[pools.vpc-dpu-lo]",
		"vpc_prefix_drain_time = \"1s\"",
	} {
		if !strings.Contains(coreValues, want) {
			t.Fatalf("NICo Core values are missing %q", want)
		}
	}

	metallb := read("values/metallb.yaml")
	for _, want := range []string{
		"name: nico-lab-internal",
		"- enp0s4",
		"name: nico-lab-external",
		"- enp0s3",
	} {
		if !strings.Contains(metallb, want) {
			t.Fatalf("MetalLB values are missing %q", want)
		}
	}

	verifyNICo := read("verify-nico.sh")
	for _, want := range []string{
		"health -q nico-tower",
		"127\\.0\\.0\\.1:8443[[:space:]]+nico-gateway",
		"https://127.0.0.1:8443/admin/",
		"expected host-published NICo UI to require authentication",
		"two BMC-discovered hosts are associated with self-enrolled real DPU agents",
	} {
		if !strings.Contains(verifyNICo, want) {
			t.Fatalf("NICo verification is missing %q", want)
		}
	}
	if strings.Contains(towerDeploy, "/opt/nico/bin/nico-vpc") ||
		strings.Contains(verifyNICo, "verify-vpc-state.sh") {
		t.Fatal("the BMC association tier must not claim the PXE/scout-dependent VPC workflow")
	}
}
