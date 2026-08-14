package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	vmstack "github.com/awrenn/vm/internal/stack"
)

func TestKubernetesThreeNodeExampleContract(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "kubernetes-3-node")
	config, err := vmstack.Load(filepath.Join(root, "vm.yaml"))
	if err != nil {
		t.Fatalf("kubernetes stack does not validate: %v", err)
	}

	if len(config.VMs) != 4 {
		t.Fatalf("got %d VMs, want gateway plus three Kubernetes nodes", len(config.VMs))
	}
	gateway := config.VMs["kube-gateway"]
	if !gateway.AllowEgress || len(gateway.NICs) != 1 || gateway.NICs[0].Network != "cluster" {
		t.Fatalf("gateway must provide cluster egress: %+v", gateway)
	}
	for _, name := range []string{"kube-control-1", "kube-worker-1", "kube-worker-2"} {
		vm, ok := config.VMs[name]
		if !ok {
			t.Fatalf("stack is missing %s", name)
		}
		if vm.AllowEgress {
			t.Fatalf("%s bypasses the gateway", name)
		}
		if len(vm.NICs) != 1 || vm.NICs[0].Network != "cluster" || len(vm.DependsOn) != 1 || vm.DependsOn[0] != "kube-gateway" {
			t.Fatalf("%s is not attached behind the gateway: %+v", name, vm)
		}
	}

	bootstrap := readKubernetesExample(t, root, "bootstrap.sh")
	for _, want := range []string{"INSTALL_K3S_EXEC=server", "INSTALL_K3S_EXEC=agent", "kubectl wait"} {
		if !strings.Contains(bootstrap, want) {
			t.Fatalf("bootstrap script missing %q", want)
		}
	}
	verify := readKubernetesExample(t, root, "verify.sh")
	for _, want := range []string{"vm_cmd shell", "kubectl get nodes", "kube-worker-1", "kube-worker-2"} {
		if !strings.Contains(verify, want) {
			t.Fatalf("verification script missing %q", want)
		}
	}
}

func readKubernetesExample(t *testing.T, root string, path ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(append([]string{root}, path...)...))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
