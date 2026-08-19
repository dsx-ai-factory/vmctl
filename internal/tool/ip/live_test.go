package ip

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/awrenn/vm/internal/subprocess"
)

type recordingCommandRunner struct {
	specs  []subprocess.Spec
	failAt int
	err    error
}

type validatingCommandRunner struct{}

func (validatingCommandRunner) Run(ctx context.Context, spec subprocess.Spec) error {
	spec.Executable = "sh"
	spec.Arguments = []string{"-c", "exit 0"}
	spec.ExtraFiles = nil
	return subprocess.Run(ctx, spec)
}

func (validatingCommandRunner) Output(ctx context.Context, spec subprocess.Spec) ([]byte, error) {
	spec.Executable = "sh"
	spec.Arguments = []string{"-c", "exit 0"}
	spec.ExtraFiles = nil
	return subprocess.Output(ctx, spec)
}

func (r *recordingCommandRunner) Run(_ context.Context, spec subprocess.Spec) error {
	r.specs = append(r.specs, spec)
	if len(r.specs) == r.failAt {
		return r.err
	}
	return nil
}

func (r *recordingCommandRunner) Output(_ context.Context, spec subprocess.Spec) ([]byte, error) {
	r.specs = append(r.specs, spec)
	if len(r.specs) == r.failAt {
		return nil, r.err
	}
	return nil, nil
}

func TestLiveOwnsBridgeAndTapCommandConstruction(t *testing.T) {
	runner := &recordingCommandRunner{}
	client := &Live{runner: runner}
	if err := client.EnsureBridge(t.Context(), 4242, Bridge{Name: "vmbtest", MTU: 1500}); err != nil {
		t.Fatal(err)
	}
	if err := client.EnsureTap(t.Context(), 4242, Tap{Name: "vmttest", Bridge: "vmbtest", MTU: 1500}); err != nil {
		t.Fatal(err)
	}
	if len(runner.specs) != 2 {
		t.Fatalf("commands = %#v", runner.specs)
	}
	for _, spec := range runner.specs {
		joined := spec.Executable + " " + strings.Join(spec.Arguments, " ")
		if spec.Executable != "nsenter" || !strings.Contains(joined, "--target 4242") || !strings.Contains(joined, "--net -- sh") {
			t.Fatalf("namespace command = %q", joined)
		}
	}
	bridge := strings.Join(runner.specs[0].Arguments, " ")
	tap := strings.Join(runner.specs[1].Arguments, " ")
	for _, want := range []string{"ip link add", "vmbtest", "1500"} {
		if !strings.Contains(bridge, want) {
			t.Fatalf("bridge command missing %q: %q", want, bridge)
		}
	}
	for _, want := range []string{"ip tuntap add", "vmttest", "vmbtest", "1500"} {
		if !strings.Contains(tap, want) {
			t.Fatalf("TAP command missing %q: %q", want, tap)
		}
	}
}

func TestDeleteTapOperationPassesManagedSubprocessValidation(t *testing.T) {
	client := &Live{runner: validatingCommandRunner{}}
	if err := client.DeleteTap(t.Context(), 4242, "vmttest"); err != nil {
		t.Fatalf("DeleteTap() error = %v, want a valid managed subprocess operation", err)
	}
}

func TestLivePublishesExportThroughSemanticRequest(t *testing.T) {
	runner := &recordingCommandRunner{}
	client := &Live{
		runner: runner,
		enter: func(_ context.Context, pid int) (int, func(), error) {
			if pid != 4242 {
				t.Fatalf("namespace PID = %d", pid)
			}
			return 5252, func() {}, nil
		},
	}
	export := Export{
		HostInterface: "vmxhost", NetworkInterface: "vmxpeer", HostMAC: "02:00:00:00:00:01",
		Bridge: "vmbtest", Alias: "vm-export:test", MTU: 9000,
	}
	if err := client.PublishExport(t.Context(), 4242, export); err != nil {
		t.Fatal(err)
	}
	if len(runner.specs) != 6 {
		t.Fatalf("publish commands = %#v", runner.specs)
	}
	joined := make([]string, 0, len(runner.specs))
	for _, spec := range runner.specs {
		joined = append(joined, spec.Executable+" "+strings.Join(spec.Arguments, " "))
	}
	all := strings.Join(joined, "\n")
	for _, want := range []string{
		"ip link add name vmxhost address 02:00:00:00:00:01 mtu 9000 type veth peer name vmxpeer",
		"ip link set dev vmxhost alias vm-export:test",
		"ip link set dev vmxpeer netns 5252",
		"ip link set dev vmxpeer alias vm-export:test",
		"ip link set dev vmxpeer mtu 9000 master vmbtest up",
		"ip link set dev vmxhost up",
	} {
		if !strings.Contains(all, want) {
			t.Fatalf("publish commands missing %q:\n%s", want, all)
		}
	}
}

func TestLivePublishRollsBackHostLinkAfterFailure(t *testing.T) {
	cause := errors.New("move failed")
	runner := &recordingCommandRunner{failAt: 3, err: cause}
	client := &Live{runner: runner, enter: func(context.Context, int) (int, func(), error) { return 5252, func() {}, nil }}
	err := client.PublishExport(t.Context(), 4242, Export{HostInterface: "vmxhost", NetworkInterface: "vmxpeer", MTU: 1500})
	if !errors.Is(err, cause) {
		t.Fatalf("PublishExport error = %v", err)
	}
	last := runner.specs[len(runner.specs)-1]
	if last.Operation != "rollback network export" || strings.Join(last.Arguments, " ") != "link delete vmxhost" {
		t.Fatalf("rollback command = %#v", last)
	}
}

func TestManagedIPCommandFailureWritesConfiguredDebugLog(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "debug")
	t.Setenv(subprocess.DebugDirectoryEnvironment, directory)
	err := (liveRunner{}).Run(t.Context(), subprocess.Spec{
		Operation: "network command test", Executable: filepath.Join(t.TempDir(), "missing-ip-tool"), Arguments: []string{"arg"},
	})
	var failure *subprocess.Failure
	if !errors.As(err, &failure) || failure.LogPath == "" {
		t.Fatalf("network command error = %v, failure = %#v", err, failure)
	}
	data, readErr := os.ReadFile(failure.LogPath)
	if readErr != nil || !strings.Contains(string(data), "operation: network command test") {
		t.Fatalf("debug log = %q, %v", data, readErr)
	}
}
