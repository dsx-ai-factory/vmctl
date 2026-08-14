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

	if len(config.VMs) != 4 {
		t.Fatalf("control-plane tier has %d VMs, want one gateway and three controllers", len(config.VMs))
	}
	if len(config.Networks) != 2 {
		t.Fatalf("control-plane tier has %d networks, want site-controller and oob", len(config.Networks))
	}
	for _, name := range []string{"site-controller", "oob"} {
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

	toolInstaller := read("install-deploy-tools.sh")
	for _, want := range []string{"/tmp/nico-e2e-helm", "mv -f /tmp/nico-e2e-helm"} {
		if !strings.Contains(toolInstaller, want) {
			t.Fatalf("deployment tool installation is missing atomic replacement %q", want)
		}
	}

	controllerImage := read("site-controller/Image.pkr.hcl")
	if !strings.Contains(controllerImage, `disk_size        = "40G"`) {
		t.Fatal("NICo site-controller image must reserve enough disk for Core and its prerequisites")
	}

	deploy := read("deploy-nico.sh")
	for _, want := range []string{
		"NICO_IMAGE_REGISTRY",
		"NICO_CORE_IMAGE_TAG",
		"--skip-dpf --skip-rest --skip-flow",
		"--core-values /opt/nico/lab-values/nico-core.yaml",
		"--metallb-config /opt/nico/lab-values/metallb.yaml",
		"volumeSize: \"2Gi\"",
		"/opt/nico/lab-values/vault.yaml",
		"Install pg_trgm on nico_rest",
	} {
		if !strings.Contains(deploy, want) {
			t.Fatalf("NICo deployment script is missing %q", want)
		}
	}

	buildCore := read("build-nico-core.sh")
	for _, want := range []string{
		"Dockerfile.build-container-x86_64",
		"Dockerfile.runtime-container-x86_64",
		"Dockerfile.release-container-sa-x86_64",
		"nvmetal-carbide:$tag",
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
		"deployment/nico-api",
		"deployment/nico-bmc-proxy",
		"Postgres cluster Running",
		"three Ready Vault replicas",
		"10.120.0.176",
		"curl -kfsS --connect-timeout 5",
		"127\\.0\\.0\\.1:8443[[:space:]]+nico-gateway",
		"https://127.0.0.1:8443/admin/",
		"expected host-published NICo UI to require authentication",
		"unbound PVCs",
	} {
		if !strings.Contains(verifyNICo, want) {
			t.Fatalf("NICo verification is missing %q", want)
		}
	}
}
