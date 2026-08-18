package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	vmstack "github.com/awrenn/vm/internal/stack"
)

func TestGettingStartedExampleContract(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "getting-started")
	config, err := vmstack.Load(filepath.Join(root, "stack.yaml"))
	if err != nil {
		t.Fatalf("getting-started stack does not validate: %v", err)
	}

	for image, directory := range map[string]string{
		"getting-started/network": "network",
		"getting-started/ubuntu":  "worker",
	} {
		want, err := filepath.Abs(filepath.Join(root, directory))
		if err != nil {
			t.Fatal(err)
		}
		if got := config.Images[image].Build; got != want {
			t.Fatalf("image %q build directory = %q, want %q", image, got, want)
		}
	}

	ubuntu, ok := config.VMs["ubuntu"]
	if !ok || ubuntu.Probes == nil || ubuntu.Probes.Override == nil || ubuntu.Probes.Override.Readiness == nil {
		t.Fatalf("Ubuntu VM does not define a readiness probe: %+v", ubuntu)
	}
	readiness := ubuntu.Probes.Override.Readiness
	wantCommand := []string{"sh", "-c", "cloud-init status --wait >/dev/null && ip -4 -o address show scope global | grep -Fq ' inet 10.78.0.'"}
	if readiness.Provider != "ssh" || readiness.Timeout.Duration() != 30*time.Second || readiness.User != "vm" || strings.Join(readiness.Command, "\x00") != strings.Join(wantCommand, "\x00") {
		t.Fatalf("unexpected Ubuntu readiness command: %+v", readiness)
	}
	worker := readGettingStartedFile(t, root, "worker", "Image.pkr.hcl")
	protect, restore, apply := strings.Index(worker, "umask 077"), strings.Index(worker, "umask 022"), strings.Index(worker, "netplan apply")
	if protect < 0 || restore < protect || apply < restore {
		t.Fatal("worker image does not protect the netplan input and restore its umask before applying it")
	}
	network := readGettingStartedFile(t, root, "network", "Image.pkr.hcl")
	for name, image := range map[string]string{"network": network, "worker": worker} {
		if strings.Contains(image, "vm-vsock-ssh.service") || strings.Contains(image, "socat VSOCK-LISTEN") {
			t.Fatalf("%s image shadows the native systemd AF_VSOCK SSH socket", name)
		}
	}

	guide := readGettingStartedFile(t, "..", "..", "GETTING_STARTED.md")
	for _, want := range []string{
		"build: network", "build: worker",
		"provider: ssh", "cloud-init status --wait >/dev/null", "grep -Fq ' inet 10.78.0.'",
		"--retry 10 --retry-delay 1 --retry-all-errors",
		"vm start ubuntu\nvm stack up -f examples/getting-started/stack.yaml\nvm shell ubuntu -- uptime",
		"## 8. Join a network across two hosts", "## 9. Clean up",
	} {
		if !strings.Contains(guide, want) {
			t.Fatalf("getting-started guide is missing %q", want)
		}
	}
	for _, stale := range []string{"../kubernetes-3-node/gateway", "../cross-node-dhcp/node", "VM-CROSS-NODE-DHCP/1", "VM-GETTING-STARTED/1", "vm destroy hello"} {
		if strings.Contains(guide, stale) {
			t.Fatalf("getting-started guide contains stale content %q", stale)
		}
	}
}

func readGettingStartedFile(t *testing.T, path ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(path...))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
