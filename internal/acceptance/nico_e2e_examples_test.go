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

	if len(config.VMs) != 9 {
		t.Fatalf("NICo tier has %d VMs, want gateway, three controllers, tower, two workloads, and two DPUs", len(config.VMs))
	}
	if len(config.Networks) != 4 {
		t.Fatalf("NICo tier has %d networks, want site-controller, oob, and two private workload links", len(config.Networks))
	}
	for _, name := range []string{"site-controller", "oob", "workload-1", "workload-2"} {
		if _, ok := config.Networks[name]; !ok {
			t.Fatalf("topology is missing %q network", name)
		}
	}

	gateway := config.VMs["nico-gateway"]
	if !gateway.AllowEgress || len(gateway.NICs) != 2 {
		t.Fatalf("gateway must be the dual-plane egress VM: %+v", gateway)
	}
	if len(gateway.Publish) != 1 || gateway.Publish[0].HostPort != 8443 ||
		gateway.Publish[0].GuestPort != 8443 || gateway.Publish[0].Protocol != "tcp" {
		t.Fatalf("gateway must publish the NICo UI on host port 8443: %+v", gateway.Publish)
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
	adapterToken := tower.Env["NICO_DPU_ADAPTER_TOKEN"]
	if adapterToken.ValueFrom == nil || adapterToken.ValueFrom.Env != "NICO_E2E_DPU_TOKEN" {
		t.Fatalf("tower adapter token is not sourced at stack-up time: %+v", adapterToken)
	}
	for index := 1; index <= 2; index++ {
		workloadName := "nico-workload-" + string(rune('0'+index))
		dpuName := "nico-dpu-" + string(rune('0'+index))
		linkName := "workload-" + string(rune('0'+index))
		workload := config.VMs[workloadName]
		dpu := config.VMs[dpuName]
		if workload.Profile != "network-services/endpoint" || dpu.Profile != "network-services/dpu" ||
			len(workload.NICs) != 1 || len(dpu.NICs) != 2 || workload.NICs[0].Network != linkName ||
			dpu.NICs[0].Network != linkName || dpu.NICs[1].Network != "site-controller" {
			t.Fatalf("invalid workload/DPU pair %d: workload=%+v dpu=%+v", index, workload, dpu)
		}
		mode := dpu.Env["DPU_CONTROL_MODE"].Value
		if mode == nil || *mode != "nico-fnn-adapter" {
			t.Fatalf("%s does not select the behavioral NICo adapter", dpuName)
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

	bootstrap := read("bootstrap.sh")
	for _, want := range []string{
		"flannel-iface: enp0s3",
		"addresses: [$oob_address/24]",
		"vm-nico-registry-proxy.service",
		"vm-nico-api-proxy.service",
		"TCP-LISTEN:8443,reuseaddr,fork TCP:10.120.0.176:443",
		"INSTALL_K3S_SKIP_DOWNLOAD=true",
		"token-auth-file=/etc/rancher/k3s/nico-tower-tokens.csv",
	} {
		if !strings.Contains(bootstrap, want) {
			t.Fatalf("bootstrap script is missing %q", want)
		}
	}

	verify := read("verify-control-plane.sh")
	for _, want := range []string{
		"ping -c 1 -W 2 10.120.0.1",
		"ping -c 1 -W 2 10.121.0.1",
		"expected exactly three Ready site-controller nodes",
	} {
		if !strings.Contains(verify, want) {
			t.Fatalf("verification script is missing %q", want)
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
		"health --wait --timeout 45m nico-tower",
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
		"/opt/nico/bin/nico-vpc apply",
		"--core-values /opt/nico/lab-values/nico-core.yaml",
		"--metallb-config /opt/nico/lab-values/metallb.yaml",
		"volumeSize: \"2Gi\"",
		"/opt/nico/lab-values/vault.yaml",
		"Install pg_trgm on nico_rest",
		"CoreGrpcClient: Successfully connected to server",
		"TEMPORAL_INVENTORY_SCHEDULE: \"@every 10s\"",
	} {
		if !strings.Contains(towerDeploy, want) {
			t.Fatalf("tower deployment script is missing %q", want)
		}
	}
	if strings.Contains(towerDeploy, `/^# Install pg_trgm on nico_rest/`) {
		t.Fatal("tower deployment must not remove upstream pg_trgm provisioning")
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
		"adapter 10.120.0.21 PUT",
		"adapter 10.120.0.22 PUT",
		"adapter 10.120.0.21 DELETE",
		"adapter 10.120.0.22 DELETE",
	} {
		if !strings.Contains(vpcController, want) {
			t.Fatalf("tower VPC controller is missing %q", want)
		}
	}

	buildCore := read("build-nico-core.sh")
	for _, want := range []string{
		"Dockerfile.build-container-x86_64",
		"Dockerfile.runtime-container-x86_64",
		"Dockerfile.release-container-sa-x86_64",
		"nvmetal-carbide:$tag",
		"Dockerfile.$image",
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
		"nico-dhcp:\n  enabled: false",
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
		"verify-vpc-state.sh",
	} {
		if !strings.Contains(verifyNICo, want) {
			t.Fatalf("NICo verification is missing %q", want)
		}
	}
}
