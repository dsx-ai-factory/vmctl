package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	vmstack "github.com/awrenn/vm/internal/stack"
)

func TestPortPublishExampleContract(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "port-publish")
	config, err := vmstack.Load(filepath.Join(root, "vm.yaml"))
	if err != nil {
		t.Fatalf("port-publish stack does not validate: %v", err)
	}
	web := config.VMs["publish-nginx"]
	if !web.AllowEgress || len(web.Publish) != 1 || web.Publish[0].HostPort != 8888 || web.Publish[0].GuestPort != 80 || web.Publish[0].Protocol != "tcp" {
		t.Fatalf("unexpected publication contract: %+v", web)
	}
	image, err := os.ReadFile(filepath.Join(root, "web", "Image.pkr.hcl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"packages:", "nginx", "/var/www/html/index.html", "vm-index.html", "vm port publishing reached nginx"} {
		if !strings.Contains(string(image), want) {
			t.Fatalf("image build missing %q", want)
		}
	}
	verify, err := os.ReadFile(filepath.Join(root, "verify.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"publish list publish-nginx", "http://127.0.0.1:8888/", `"$body" = "$expected"`} {
		if !strings.Contains(string(verify), want) {
			t.Fatalf("host verification missing %q", want)
		}
	}
}
