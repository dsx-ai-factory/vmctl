package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestMultusNetworkExportExampleUsesStockHostDevice(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "multus-network-export")
	readme := readMultusExportExample(t, root, "README.md")
	nad := readMultusExportExample(t, root, "host-device.nad.yaml.in")
	pod := readMultusExportExample(t, root, "pod.yaml")
	for name, data := range map[string]string{"host-device.nad.yaml.in": nad, "pod.yaml": pod} {
		var value any
		if err := yaml.Unmarshal([]byte(data), &value); err != nil {
			t.Fatalf("%s is invalid YAML: %v", name, err)
		}
	}
	for _, want := range []string{`"type": "host-device"`, `"device": "${VM_EXPORT_INTERFACE}"`} {
		if !strings.Contains(nad, want) {
			t.Fatalf("NetworkAttachmentDefinition template missing %q", want)
		}
	}
	for _, want := range []string{"vm network export --format json default", "vm network unexport default", "k8s.v1.cni.cncf.io/networks: vm-default"} {
		if !strings.Contains(readme+pod, want) {
			t.Fatalf("Multus example missing %q", want)
		}
	}
	for _, forbidden := range []string{"custom CNI", "vm-cni", "adapter binary"} {
		if strings.Contains(readme+nad+pod, forbidden) {
			t.Fatalf("Multus example contains rejected adapter concept %q", forbidden)
		}
	}
}

func readMultusExportExample(t *testing.T, root string, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
