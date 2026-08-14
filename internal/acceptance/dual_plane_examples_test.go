package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	vmstack "github.com/awrenn/vm/internal/stack"
)

func TestDualPlaneExampleContract(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "dual-plane")
	config, err := vmstack.Load(filepath.Join(root, "vm.yaml"))
	if err != nil {
		t.Fatalf("dual-plane stack does not validate: %v", err)
	}
	if len(config.VMs) != 2 || config.Networks["admin"].MTU != 1500 || config.Networks["dataplane"].MTU != 1400 {
		t.Fatalf("unexpected dual-plane topology: %+v", config)
	}
	for _, name := range []string{"dual-node-1", "dual-node-2"} {
		vm := config.VMs[name]
		if len(vm.NICs) != 2 || vm.NICs[0].Network != "admin" || vm.NICs[1].Network != "dataplane" || vm.NICs[0].MAC == "" || vm.NICs[1].MAC == "" {
			t.Fatalf("%s NICs = %+v", name, vm.NICs)
		}
	}
	verify, err := os.ReadFile(filepath.Join(root, "verify.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ping -c 2 -I admin0", "ping -c 2 -I dataplane0", "/sys/class/net/admin0/mtu", "/sys/class/net/dataplane0/mtu"} {
		if !strings.Contains(string(verify), want) {
			t.Fatalf("dual-plane verification missing %q", want)
		}
	}
}
