package qemu

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/qmp"
)

type Runner interface {
	Run(context.Context, string, []*os.File, ...string) error
}

type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, name string, files []*os.File, args ...string) error {
	command := exec.CommandContext(ctx, name, args...)
	command.ExtraFiles = files
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, output)
	}
	return nil
}

type Commander interface {
	Execute(context.Context, string, string) error
	HumanMonitorCommand(context.Context, string, string) (string, error)
}

type Backend struct {
	RuntimeDir string
	Runner     Runner
	QMP        Commander
}

func New(runtimeDir string) *Backend {
	return &Backend{RuntimeDir: runtimeDir, Runner: ExecRunner{}, QMP: qmp.NewClient()}
}

func (b *Backend) Start(ctx context.Context, machine domain.Machine, attachment domain.NetworkAttachment) (*domain.Runtime, error) {
	for _, nic := range attachment.NICs {
		if nic.TapFile != nil {
			defer nic.TapFile.Close()
		}
	}
	if attachment.NamespaceFile != nil {
		defer attachment.NamespaceFile.Close()
	}
	if attachment.UserNamespaceFile != nil {
		defer attachment.UserNamespaceFile.Close()
	}
	started := false
	if attachment.NamespaceHolderPID > 0 {
		defer func() {
			if !started {
				_ = syscall.Kill(attachment.NamespaceHolderPID, syscall.SIGTERM)
			}
		}()
	}
	dir := filepath.Join(b.RuntimeDir, machine.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create machine runtime directory: %w", err)
	}
	runtime := &domain.Runtime{
		PIDFile:      filepath.Join(dir, "qemu.pid"),
		QMPPath:      filepath.Join(dir, "qmp.sock"),
		LogPath:      filepath.Join(dir, "qemu.log"),
		BootID:       strconv.FormatInt(time.Now().UTC().UnixNano(), 36),
		NamespacePID: attachment.NamespacePID,
	}
	for _, nic := range attachment.NICs {
		runtime.NICs = append(runtime.NICs, domain.RuntimeNIC{NetworkID: nic.NetworkID, Tap: nic.Tap})
	}
	if registeredProvider(machine, "guest-agent") {
		runtime.GuestAgentPath = filepath.Join(dir, "guest-agent.sock")
		if err := os.Remove(runtime.GuestAgentPath); err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("remove stale guest-agent socket: %w", err)
		}
	}
	if registeredProvider(machine, "cloud-init") {
		runtime.SerialPath = filepath.Join(dir, "cloud-init.sock")
		if err := os.Remove(runtime.SerialPath); err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("remove stale cloud-init serial socket: %w", err)
		}
	}
	executable, args, err := b.command(machine, *runtime, attachment)
	if err != nil {
		return nil, err
	}
	files := []*os.File{}
	for _, nic := range attachment.NICs {
		if nic.TapFile != nil {
			files = append(files, nic.TapFile)
		}
	}
	if attachment.NamespaceFile != nil {
		files = append(files, attachment.NamespaceFile)
	}
	if attachment.UserNamespaceFile != nil {
		files = append(files, attachment.UserNamespaceFile)
	}
	if err := b.Runner.Run(ctx, executable, files, args...); err != nil {
		return nil, qemuStartError(machine, runtime.LogPath, err)
	}
	started = true
	return runtime, nil
}

func qemuStartError(machine domain.Machine, logPath string, cause error) error {
	reason := "QEMU exited before startup completed"
	if data, err := os.ReadFile(logPath); err == nil {
		if summary := summarizeQEMUDiagnostic(string(data)); summary != "" {
			reason = summary
		}
	}
	return &diagnostic.Error{
		Code:    diagnostic.CodeUnavailable,
		Summary: "could not start machine",
		Fields: []diagnostic.Field{
			{Label: "machine", Value: machine.Name},
			{Label: "reason", Value: reason},
		},
		Hint:  "run `vm doctor` and retry the machine start",
		Cause: cause,
	}
}

func summarizeQEMUDiagnostic(value string) string {
	lines := strings.Split(strings.TrimSpace(value), "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		line := strings.Join(strings.Fields(lines[index]), " ")
		if line == "" {
			continue
		}
		if len(line) > 300 {
			line = line[:297] + "..."
		}
		return line
	}
	return ""
}

func (b *Backend) Stop(ctx context.Context, machine domain.Machine) error {
	if err := b.execute(ctx, machine, "system_powerdown"); err != nil {
		return err
	}
	return waitForExit(ctx, machine.Runtime.PIDFile)
}

func (b *Backend) Kill(ctx context.Context, machine domain.Machine) error {
	if err := b.execute(ctx, machine, "quit"); err != nil {
		return err
	}
	return waitForExit(ctx, machine.Runtime.PIDFile)
}

func waitForExit(ctx context.Context, pidFile string) error {
	data, err := os.ReadFile(pidFile)
	if err != nil {
		return fmt.Errorf("read QEMU PID file: %w", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid < 1 {
		return fmt.Errorf("invalid QEMU PID file %q", pidFile)
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		err := syscall.Kill(pid, 0)
		if err == syscall.ESRCH {
			return nil
		}
		if err != nil && err != syscall.EPERM {
			return fmt.Errorf("inspect QEMU process %d: %w", pid, err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for QEMU process %d: %w", pid, ctx.Err())
		case <-ticker.C:
		}
	}
}

func (b *Backend) Freeze(ctx context.Context, machine domain.Machine) error {
	return b.execute(ctx, machine, "stop")
}

func (b *Backend) Unfreeze(ctx context.Context, machine domain.Machine) error {
	return b.execute(ctx, machine, "cont")
}

func (b *Backend) execute(ctx context.Context, machine domain.Machine, command string) error {
	if machine.Runtime == nil || machine.Runtime.QMPPath == "" {
		return fmt.Errorf("machine %q has no QMP endpoint", machine.Name)
	}
	return b.QMP.Execute(ctx, machine.Runtime.QMPPath, command)
}

func (b *Backend) command(machine domain.Machine, runtime domain.Runtime, attachment domain.NetworkAttachment) (string, []string, error) {
	var executable, machineType string
	switch machine.Arch {
	case "", "x86_64", "amd64":
		executable, machineType = "qemu-system-x86_64", "q35,accel=kvm"
	case "aarch64", "arm64":
		executable, machineType = "qemu-system-aarch64", "virt,accel=kvm"
	default:
		return "", nil, fmt.Errorf("unsupported architecture %q", machine.Arch)
	}
	if machine.MachineType != "" {
		machineType = machine.MachineType + ",accel=kvm"
	}
	cpuModel := machine.CPUModel
	if cpuModel == "" {
		cpuModel = "host"
	}
	args := []string{
		"-name", machine.Name,
		"-machine", machineType,
		"-cpu", cpuModel,
		"-smp", strconv.Itoa(machine.CPUs),
		"-m", strconv.Itoa(machine.MemoryMiB),
		"-display", "none",
		"-daemonize",
		"-pidfile", runtime.PIDFile,
		"-qmp", "unix:" + runtime.QMPPath + ",server=on,wait=off",
		"-D", runtime.LogPath,
	}
	if machine.Firmware != "" {
		args = append(args, "-bios", machine.Firmware)
	}
	diskPath := machine.DiskPath
	if diskPath == "" {
		diskPath = machine.Image
	}
	if diskPath != "" {
		args = append(args, "-drive", "file="+diskPath+",if=virtio,format=qcow2")
	}
	if machine.ConfigDrivePath != "" {
		args = append(args, "-drive", "file="+machine.ConfigDrivePath+",if=virtio,format=raw,readonly=on")
	}
	if machine.BootOnceNetwork {
		// Fall back to PXE while the disk is still unbootable. This permits a
		// provisioning environment to reboot into a second PXE stage before the
		// installed disk takes precedence on the following reset.
		args = append(args, "-boot", "once=n,order=cn")
	}
	if machine.VsockCID >= 3 {
		args = append(args, "-device", "vhost-vsock-pci,addr=0x5,guest-cid="+strconv.FormatUint(uint64(machine.VsockCID), 10))
	}
	if runtime.GuestAgentPath != "" {
		args = append(args,
			"-device", "virtio-serial-pci,addr=0x6,id=probe-serial-bus",
			"-chardev", "socket,id=probe-qga,path="+runtime.GuestAgentPath+",server=on,wait=off",
			"-device", "virtserialport,bus=probe-serial-bus.0,chardev=probe-qga,name=org.qemu.guest_agent.0")
	}
	if runtime.SerialPath != "" {
		args = append(args,
			"-chardev", "socket,id=probe-cloudinit,path="+runtime.SerialPath+",server=on,wait=off",
			"-serial", "chardev:probe-cloudinit")
	}
	nicModel := machine.NICModel
	if nicModel == "" {
		nicModel = "virtio-net-pci"
	}
	nextFD := 3
	for index, attachmentNIC := range attachment.NICs {
		if attachmentNIC.Tap == "" {
			continue
		}
		backendID := "l2"
		if index > 0 {
			backendID += "-" + strconv.Itoa(index)
		}
		device := nicModel + ",addr=" + pciAddress(index) + ",netdev=" + backendID
		if index < len(machine.NICs) && machine.NICs[index].MAC != "" {
			device += ",mac=" + machine.NICs[index].MAC
		}
		tapBackend := "tap,id=" + backendID + ",ifname=" + attachmentNIC.Tap + ",script=no,downscript=no"
		if attachmentNIC.TapFile != nil {
			tapBackend = "tap,id=" + backendID + ",fd=" + strconv.Itoa(nextFD)
			nextFD++
		}
		args = append(args,
			"-netdev", tapBackend,
			"-device", device)
	}
	if attachment.NamespaceFile != nil {
		args = append(args, "-add-fd", "fd="+strconv.Itoa(nextFD)+",set=1,opaque=vm-network-namespace")
		nextFD++
	}
	if attachment.UserNamespaceFile != nil {
		args = append(args, "-add-fd", "fd="+strconv.Itoa(nextFD)+",set=2,opaque=vm-user-namespace")
	}
	if attachment.AllowEgress {
		usernet := "user,id=egress"
		for _, publication := range machine.Publications {
			usernet += fmt.Sprintf(",hostfwd=%s:%s:%d-:%d", publication.Protocol, publication.ListenAddress, publication.HostPort, publication.GuestPort)
		}
		args = append(args,
			"-netdev", usernet,
			"-device", nicModel+",addr="+pciAddress(len(attachment.NICs))+",netdev=egress")
	}
	return executable, args, nil
}

func pciAddress(index int) string {
	address := 3
	for current := 0; current < index; current++ {
		address++
		if address == 5 {
			address = 7
		}
	}
	return fmt.Sprintf("0x%x", address)
}

func registeredProvider(machine domain.Machine, provider string) bool {
	if machine.Probes == nil {
		return false
	}
	return machine.Probes.Readiness != nil && machine.Probes.Readiness.Provider == provider ||
		machine.Probes.Health != nil && machine.Probes.Health.Provider == provider
}
