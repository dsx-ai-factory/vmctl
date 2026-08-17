package qemu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	vmbackend "github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/subprocess"
)

func TestQEMUStartErrorHidesRawLog(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "qemu.log")
	if err := os.WriteFile(logPath, []byte("earlier detail\nqemu-system: failed to open /dev/example: Permission denied\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cause := errors.New("exit status 1")
	err := qemuStartError(domain.Machine{Name: "client"}, logPath, cause)
	want := "machine could not be started\n" +
		"  machine: client\n" +
		"  executable: qemu-system-x86_64\n" +
		"  QEMU log: " + logPath
	if err.Error() != want || !errors.Is(err, cause) || strings.Contains(err.Error(), "failed to open") {
		t.Fatalf("start error = %q, want %q", err.Error(), want)
	}
}

func TestQEMUStartErrorShowsOriginalErrorWhenRequested(t *testing.T) {
	t.Setenv("VM_SHOW_ORIGINAL_ERROR", "1")
	err := qemuStartError(domain.Machine{Name: "client"}, "", errors.New("exit status 1"))
	if !strings.Contains(err.Error(), "original error: exit status 1") {
		t.Fatalf("verbose start error = %q", err)
	}
}

func TestQEMUStartFailureWritesConfiguredDebugLog(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "debug")
	t.Setenv(subprocess.DebugDirectoryEnvironment, directory)
	t.Setenv("PATH", t.TempDir())
	backend := New(t.TempDir())
	_, err := backend.Start(context.Background(), domain.Machine{ID: "id", Name: "node", Arch: "x86_64", CPUs: 1, MemoryMiB: 512}, domain.NetworkAttachment{}, vmbackend.StartOptions{})
	var failure *subprocess.Failure
	if !errors.As(err, &failure) || failure.LogPath == "" || !strings.Contains(err.Error(), "debug log: "+failure.LogPath) {
		t.Fatalf("start error = %v, failure = %#v", err, failure)
	}
	data, readErr := os.ReadFile(failure.LogPath)
	if readErr != nil || !strings.Contains(string(data), "operation: qemu start") || !strings.Contains(string(data), "executable: qemu-system-x86_64") {
		t.Fatalf("debug log = %q, %v", data, readErr)
	}
}

type recordingRunner struct {
	name  string
	args  []string
	files []*os.File
}

func TestWaitForExitAcceptsExitedProcess(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "qemu.pid")
	if err := os.WriteFile(pidFile, []byte("4194303\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := waitForExit(context.Background(), pidFile); err != nil {
		t.Fatal(err)
	}
}

func (r *recordingRunner) Run(_ context.Context, name string, files []*os.File, args ...string) error {
	r.name, r.args, r.files = name, args, files
	return nil
}

type recordingQMP struct {
	socket  string
	command string
	output  string
	err     error
}

func (q *recordingQMP) HumanMonitorCommand(_ context.Context, socket, command string) (string, error) {
	q.socket, q.command = socket, command
	return q.output, nil
}

func (q *recordingQMP) Execute(_ context.Context, socket, command string) error {
	q.socket, q.command = socket, command
	return q.err
}

func TestStartBuildsDirectQEMUCommand(t *testing.T) {
	runner := &recordingRunner{}
	backend := &Backend{RuntimeDir: t.TempDir(), Runner: runner, QMP: &recordingQMP{}}
	machine := domain.Machine{ID: "id", Name: "node", Arch: "x86_64", CPUs: 4, MemoryMiB: 4096, DiskPath: "/images/node.qcow2", ConfigDrivePath: "/machines/id/config-drive.img", BootOnceNetwork: true, VsockCID: 42}
	attachment := domain.NetworkAttachment{NICs: []domain.NICAttachment{{Tap: "vmtabcdef"}}, AllowEgress: true}
	runtime, err := backend.Start(context.Background(), machine, attachment, vmbackend.StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if runner.name != "qemu-system-x86_64" {
		t.Fatalf("executable = %q", runner.name)
	}
	joined := strings.Join(runner.args, " ")
	for _, want := range []string{"q35,accel=kvm", "-smp 4", "-m 4096", "/images/node.qcow2", "file=/machines/id/config-drive.img,if=virtio,format=raw,readonly=on", runtime.QMPPath, "ifname=vmtabcdef", "user,id=egress", "once=n,order=cn", "addr=0x3", "addr=0x4", "addr=0x5,guest-cid=42"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("QEMU args missing %q: %s", want, joined)
		}
	}
}

func TestStartReappliesPortPublicationsToEgress(t *testing.T) {
	runner := &recordingRunner{}
	backend := &Backend{RuntimeDir: t.TempDir(), Runner: runner, QMP: &recordingQMP{}}
	machine := domain.Machine{
		ID: "id", Name: "web", Arch: "x86_64", CPUs: 1, MemoryMiB: 512, AllowEgress: true,
		Publications: []domain.PortPublication{{ListenAddress: "127.0.0.1", HostPort: 8888, GuestPort: 80, Protocol: "tcp"}},
	}
	if _, err := backend.Start(context.Background(), machine, domain.NetworkAttachment{AllowEgress: true}, vmbackend.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	if joined := strings.Join(runner.args, " "); !strings.Contains(joined, "user,id=egress,hostfwd=tcp:127.0.0.1:8888-:80") {
		t.Fatalf("QEMU args omit publication: %s", joined)
	}
}

func TestPublishAndUnpublishUseEgressHMPCommands(t *testing.T) {
	q := &recordingQMP{output: "host forwarding rule for tcp:127.0.0.1:8888 removed\r\n"}
	backend := &Backend{QMP: q}
	machine := domain.Machine{Name: "web", Runtime: &domain.Runtime{QMPPath: "/qmp"}}
	publication := domain.PortPublication{ListenAddress: "127.0.0.1", HostPort: 8888, GuestPort: 80, Protocol: "tcp"}
	q.output = ""
	if err := backend.Publish(context.Background(), machine, publication); err != nil {
		t.Fatal(err)
	}
	if q.command != "hostfwd_add egress tcp:127.0.0.1:8888-:80" {
		t.Fatalf("publish command = %q", q.command)
	}
	q.output = "host forwarding rule for tcp:127.0.0.1:8888 removed\r\n"
	if err := backend.Unpublish(context.Background(), machine, publication); err != nil {
		t.Fatal(err)
	}
	if q.command != "hostfwd_remove egress tcp:127.0.0.1:8888" {
		t.Fatalf("unpublish command = %q", q.command)
	}
}

func TestStartPassesRootlessNetworkFileDescriptors(t *testing.T) {
	runner := &recordingRunner{}
	backend := &Backend{RuntimeDir: t.TempDir(), Runner: runner, QMP: &recordingQMP{}}
	machine := domain.Machine{ID: "id", Name: "node", Arch: "x86_64", CPUs: 1, MemoryMiB: 512}
	tap, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	netns, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	userns, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	_, err = backend.Start(context.Background(), machine, domain.NetworkAttachment{NICs: []domain.NICAttachment{{Tap: "vmttest", TapFile: tap}}, NamespaceFile: netns, UserNamespaceFile: userns}, vmbackend.StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if runner.name != "qemu-system-x86_64" {
		t.Fatalf("executable = %q, want direct QEMU", runner.name)
	}
	joined := strings.Join(runner.args, " ")
	for _, want := range []string{"tap,id=l2,fd=3", "fd=4,set=1,opaque=vm-network-namespace", "fd=5,set=2,opaque=vm-user-namespace"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("namespaced QEMU args missing %q: %s", want, joined)
		}
	}
	if len(runner.files) != 3 {
		t.Fatalf("passed files = %d, want TAP and two namespaces", len(runner.files))
	}
}

func TestStartPassesOrderedMultiNICFileDescriptors(t *testing.T) {
	runner := &recordingRunner{}
	backend := &Backend{RuntimeDir: t.TempDir(), Runner: runner, QMP: &recordingQMP{}}
	machine := domain.Machine{
		ID: "id", Name: "node", Arch: "x86_64", CPUs: 1, MemoryMiB: 512, AllowEgress: true,
		NICs: []domain.MachineNIC{
			{NetworkID: "admin-id", NetworkName: "admin", MAC: "02:00:00:00:00:11"},
			{NetworkID: "data-id", NetworkName: "data", MAC: "02:00:00:00:00:12"},
		},
	}
	first, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	second, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	netns, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	userns, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	attachment := domain.NetworkAttachment{
		NICs: []domain.NICAttachment{
			{NetworkID: "admin-id", Tap: "tap-admin", TapFile: first},
			{NetworkID: "data-id", Tap: "tap-data", TapFile: second},
		},
		NamespaceFile: netns, UserNamespaceFile: userns, AllowEgress: true,
	}
	runtime, err := backend.Start(context.Background(), machine, attachment, vmbackend.StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(runner.args, " ")
	for _, want := range []string{
		"tap,id=l2,fd=3", "addr=0x3,netdev=l2,mac=02:00:00:00:00:11",
		"tap,id=l2-1,fd=4", "addr=0x4,netdev=l2-1,mac=02:00:00:00:00:12",
		"fd=5,set=1,opaque=vm-network-namespace", "fd=6,set=2,opaque=vm-user-namespace", "addr=0x7,netdev=egress",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("multi-NIC QEMU args missing %q: %s", want, joined)
		}
	}
	if len(runner.files) != 4 || len(runtime.NICs) != 2 || runtime.NICs[1].Tap != "tap-data" {
		t.Fatalf("files/runtime = %d %#v", len(runner.files), runtime)
	}
}

func TestLifecycleUsesQMP(t *testing.T) {
	q := &recordingQMP{}
	backend := &Backend{QMP: q}
	machine := domain.Machine{Name: "node", Runtime: &domain.Runtime{QMPPath: "/run/qmp.sock"}}
	if err := backend.Freeze(context.Background(), machine); err != nil {
		t.Fatal(err)
	}
	if q.socket != "/run/qmp.sock" || q.command != "stop" {
		t.Fatalf("QMP call = %q %q", q.socket, q.command)
	}
	if err := backend.Unfreeze(context.Background(), machine); err != nil {
		t.Fatal(err)
	}
	if q.command != "cont" {
		t.Fatalf("unfreeze QMP command = %q", q.command)
	}
	pidFile := filepath.Join(t.TempDir(), "qemu.pid")
	if err := os.WriteFile(pidFile, []byte("4194303\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	machine.Runtime.PIDFile = pidFile
	if err := backend.Stop(context.Background(), machine); err != nil {
		t.Fatal(err)
	}
	if q.command != "system_powerdown" {
		t.Fatalf("stop QMP command = %q", q.command)
	}
}

func TestLifecycleQMPFailuresAreStructured(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "missing", err: os.ErrNotExist, want: "control socket was not found"},
		{name: "permission", err: os.ErrPermission, want: "control socket cannot be opened"},
		{name: "timeout", err: context.DeadlineExceeded, want: "operation timed out"},
		{name: "other", err: errors.New("transport failed"), want: "control channel is unavailable"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			backend := &Backend{QMP: &recordingQMP{err: test.err}}
			machine := domain.Machine{Name: "node", Runtime: &domain.Runtime{QMPPath: "/state/qmp.sock"}}
			err := backend.Unfreeze(context.Background(), machine)
			if err == nil || !strings.Contains(err.Error(), test.want) || !errors.Is(err, test.err) {
				t.Fatalf("Unfreeze error = %v", err)
			}
		})
	}
	backend := &Backend{QMP: &recordingQMP{}}
	if err := backend.Unfreeze(context.Background(), domain.Machine{Name: "node"}); err == nil || !strings.Contains(err.Error(), "runtime information is incomplete") {
		t.Fatalf("missing runtime error = %v", err)
	}
}

func TestKillImmediatelyQuitsQEMU(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "qemu.pid")
	if err := os.WriteFile(pidFile, []byte("4194303\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	q := &recordingQMP{}
	backend := &Backend{QMP: q}
	machine := domain.Machine{Name: "node", Runtime: &domain.Runtime{PIDFile: pidFile, QMPPath: "/run/qmp.sock"}}
	if err := backend.Kill(context.Background(), machine); err != nil {
		t.Fatal(err)
	}
	if q.socket != "/run/qmp.sock" || q.command != "quit" {
		t.Fatalf("QMP call = %q %q, want quit", q.socket, q.command)
	}
}

func TestCommandAppliesHardwareProfile(t *testing.T) {
	backend := &Backend{}
	machine := domain.Machine{
		Name: "arm", Arch: "aarch64", MachineType: "virt", CPUModel: "max",
		NICModel: "e1000", Firmware: "/firmware/aavmf.fd", CPUs: 2, MemoryMiB: 1024,
	}
	_, args, err := backend.command(machine, domain.Runtime{}, domain.NetworkAttachment{NICs: []domain.NICAttachment{{Tap: "vmttest"}}}, vmbackend.StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"virt,accel=kvm", "-cpu max", "-bios /firmware/aavmf.fd", "e1000,addr=0x3"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("profiled QEMU args missing %q: %s", want, joined)
		}
	}
}

func TestStartExposesOnlyRegisteredProbeTransports(t *testing.T) {
	runner := &recordingRunner{}
	runtimeDir := t.TempDir()
	machineDir := filepath.Join(runtimeDir, "id")
	if err := os.MkdirAll(machineDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"guest-agent.sock", "cloud-init.sock"} {
		if err := os.WriteFile(filepath.Join(machineDir, name), []byte("stale"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	backend := &Backend{RuntimeDir: runtimeDir, Runner: runner, QMP: &recordingQMP{}}
	machine := domain.Machine{ID: "id", Name: "node", Arch: "x86_64", CPUs: 1, MemoryMiB: 512, Probes: &domain.ProbeRegistration{
		Readiness: &domain.ProbeSpec{Provider: "cloud-init"}, Health: &domain.ProbeSpec{Provider: "guest-agent"},
	}}
	runtime, err := backend.Start(context.Background(), machine, domain.NetworkAttachment{}, vmbackend.StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if runtime.BootID == "" || runtime.GuestAgentPath == "" || runtime.SerialPath == "" {
		t.Fatalf("runtime = %#v", runtime)
	}
	joined := strings.Join(runner.args, " ")
	for _, want := range []string{"org.qemu.guest_agent.0", runtime.GuestAgentPath, "chardev:probe-cloudinit", runtime.SerialPath} {
		if !strings.Contains(joined, want) {
			t.Fatalf("QEMU args missing %q: %s", want, joined)
		}
	}
	_, gatedArgs, err := backend.command(machine, *runtime, domain.NetworkAttachment{}, vmbackend.StartOptions{WaitForCloudInit: true})
	if err != nil || !strings.Contains(strings.Join(gatedArgs, " "), "server=on,wait=on") {
		t.Fatalf("cloud-init chardev is not gated on probe connection: %v %v", err, gatedArgs)
	}
	for _, path := range []string{runtime.GuestAgentPath, runtime.SerialPath} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("stale socket %q not removed: %v", path, err)
		}
	}
}
