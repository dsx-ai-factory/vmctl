package qemu

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/qmp"
	"github.com/awrenn/vm/internal/subprocess"
)

type Runner interface {
	Run(context.Context, string, []*os.File, ...string) error
}

type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, name string, files []*os.File, args ...string) error {
	return subprocess.Run(ctx, subprocess.Spec{Operation: "qemu start", Executable: name, Arguments: args, ExtraFiles: files})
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

var errInvalidPIDFile = errors.New("invalid QEMU PID file")

func New(runtimeDir string) *Backend {
	return &Backend{RuntimeDir: runtimeDir, Runner: ExecRunner{}, QMP: qmp.NewClient()}
}

func (b *Backend) Start(ctx context.Context, machine domain.Machine, attachment domain.NetworkAttachment, options backend.StartOptions) (*domain.Runtime, error) {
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
		return nil, pathDiagnostic("machine runtime directory cannot be created", machine.Name, "", dir, err)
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
			return nil, pathDiagnostic("stale machine runtime socket cannot be removed", machine.Name, "guest agent", runtime.GuestAgentPath, err)
		}
	}
	if registeredProvider(machine, "cloud-init") {
		runtime.SerialPath = filepath.Join(dir, "cloud-init.sock")
		if err := os.Remove(runtime.SerialPath); err != nil && !os.IsNotExist(err) {
			return nil, pathDiagnostic("stale machine runtime socket cannot be removed", machine.Name, "cloud-init serial", runtime.SerialPath, err)
		}
	}
	executable, args, err := b.command(machine, *runtime, attachment, options)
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
	if !options.WaitForCloudInit || runtime.SerialPath == "" {
		if err := b.Runner.Run(ctx, executable, files, args...); err != nil {
			// QEMU daemonizes before the launcher observes its exit status. If the
			// daemon wrote a live PID file, it successfully started despite the
			// launcher's non-zero result; keep it managed instead of orphaning it.
			if waitForQEMUProcess(ctx, runtime.PIDFile, runtime.QMPPath) {
				started = true
				return runtime, nil
			}
			return nil, qemuStartError(machine, runtime.LogPath, err)
		}
		started = true
		return runtime, nil
	}

	// QEMU waits for the cloud-init probe connection before running the guest.
	// Run it asynchronously so lifecycle startup can persist the runtime and the
	// readiness runner can connect to the socket and release QEMU.
	runErr := make(chan error, 1)
	go func() { runErr <- b.Runner.Run(ctx, executable, files, args...) }()
	for {
		if _, err := os.Stat(runtime.SerialPath); err == nil {
			started = true
			return runtime, nil
		}
		select {
		case err := <-runErr:
			return nil, qemuStartError(machine, runtime.LogPath, err)
		case <-ctx.Done():
			return nil, qemuStartError(machine, runtime.LogPath, ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func qemuProcessAlive(pidFile string) bool {
	data, err := os.ReadFile(pidFile)
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}

func waitForQEMUProcess(ctx context.Context, pidFile, qmpPath string) bool {
	deadline := time.NewTimer(60 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if qemuProcessAlive(pidFile) || qemuSocketExists(qmpPath) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-deadline.C:
			return false
		case <-ticker.C:
		}
	}
}

func qemuSocketExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode()&os.ModeSocket != 0
}

func qemuStartError(machine domain.Machine, logPath string, cause error) error {
	if cause == nil {
		cause = errors.New("QEMU startup ended without a result")
	}
	executable := "qemu-system-x86_64"
	if machine.Arch == "aarch64" || machine.Arch == "arm64" {
		executable = "qemu-system-aarch64"
	}
	summary := "machine could not be started"
	hint := ""
	if errors.Is(cause, exec.ErrNotFound) || errors.Is(cause, os.ErrNotExist) {
		summary = "QEMU is not installed"
		hint = "install QEMU and retry"
	}
	fields := []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "executable", Value: executable}}
	if logPath != "" {
		fields = append(fields, diagnostic.Field{Label: "QEMU log", Value: logPath})
	}
	if os.Getenv("VM_SHOW_ORIGINAL_ERROR") != "" {
		if original := strings.TrimSpace(cause.Error()); original != "" {
			fields = append(fields, diagnostic.Field{Label: "original error", Value: original})
		}
		if detailed, ok := cause.(interface{ DebugOutput() string }); ok {
			if output := strings.TrimSpace(detailed.DebugOutput()); output != "" {
				fields = append(fields, diagnostic.Field{Label: "QEMU stderr", Value: output})
			}
		}
	}
	return &diagnostic.Error{
		Code:    diagnostic.CodeUnavailable,
		Summary: summary, Fields: fields, Hint: hint,
		Cause: cause,
	}
}

func pathDiagnostic(summary, machine, socket, path string, cause error) error {
	reason := "filesystem error"
	code := diagnostic.CodeUnavailable
	if errors.Is(cause, os.ErrPermission) {
		reason, code = "permission denied", diagnostic.CodePermission
	}
	fields := []diagnostic.Field{{Label: "machine", Value: machine}}
	if socket != "" {
		fields = append(fields, diagnostic.Field{Label: "socket", Value: socket})
	}
	fields = append(fields, diagnostic.Field{Label: "expected path", Value: path}, diagnostic.Field{Label: "reason", Value: reason})
	return &diagnostic.Error{Code: code, Summary: summary, Fields: fields, Cause: cause}
}

func (b *Backend) Stop(ctx context.Context, machine domain.Machine) error {
	if err := b.execute(ctx, machine, "system_powerdown"); err != nil {
		return err
	}
	return processWaitError(machine, "graceful", waitForExit(ctx, machine.Runtime.PIDFile), ctx)
}

func (b *Backend) Kill(ctx context.Context, machine domain.Machine) error {
	if err := b.execute(ctx, machine, "quit"); err != nil {
		return err
	}
	return processWaitError(machine, "forced", waitForExit(ctx, machine.Runtime.PIDFile), ctx)
}

func waitForExit(ctx context.Context, pidFile string) error {
	data, err := os.ReadFile(pidFile)
	if err != nil {
		return fmt.Errorf("read QEMU PID file: %w", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid < 1 {
		return fmt.Errorf("%w: %s", errInvalidPIDFile, pidFile)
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
	operation := map[string]string{"stop": "freeze", "cont": "resume", "system_powerdown": "request shutdown", "quit": "force stop"}[command]
	if machine.Runtime == nil || machine.Runtime.QMPPath == "" {
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "machine runtime information is incomplete", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "missing field", Value: "QMP endpoint"}}, Hint: "inspect the machine and recreate it if its runtime state is corrupt"}
	}
	if err := b.QMP.Execute(ctx, machine.Runtime.QMPPath, command); err != nil {
		return qmpControlError(machine, operation, err)
	}
	return nil
}

func qmpControlError(machine domain.Machine, operation string, cause error) error {
	path := ""
	if machine.Runtime != nil {
		path = machine.Runtime.QMPPath
	}
	if errors.Is(cause, os.ErrNotExist) {
		return &diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "machine control socket was not found", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "expected path", Value: path}}, Hint: fmt.Sprintf("run 'vm inspect %s' to check whether the machine is still running", machine.Name), Cause: cause}
	}
	if errors.Is(cause, os.ErrPermission) {
		return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "machine control socket cannot be opened", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "expected path", Value: path}, {Label: "reason", Value: "permission denied"}}, Hint: "verify ownership and permissions for the state directory", Cause: cause}
	}
	if errors.Is(cause, context.DeadlineExceeded) {
		return &diagnostic.Error{Code: diagnostic.CodeTimeout, Summary: "machine control operation timed out", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "operation", Value: operation}}, Cause: cause}
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine control channel is unavailable", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "operation", Value: operation}}, Hint: fmt.Sprintf("run 'vm inspect %s' to check the machine runtime", machine.Name), Cause: cause}
}

func processWaitError(machine domain.Machine, mode string, cause error, ctx context.Context) error {
	if cause == nil {
		return nil
	}
	pidPath := machine.Runtime.PIDFile
	if errors.Is(cause, os.ErrNotExist) {
		return &diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "machine process information was not found", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "expected path", Value: pidPath}}, Hint: fmt.Sprintf("run 'vm inspect %s' to reconcile its runtime state", machine.Name), Cause: cause}
	}
	if errors.Is(cause, errInvalidPIDFile) {
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "machine process information is invalid", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "source", Value: pidPath}}, Hint: "recreate the machine if its runtime state cannot be reconciled", Cause: cause}
	}
	if ctx.Err() != nil {
		summary := "machine did not stop before the timeout"
		hint := fmt.Sprintf("run 'vm kill %s' to force the machine to stop", machine.Name)
		if mode == "forced" {
			summary, hint = "machine did not exit after a forced stop", "inspect the process and QEMU log before retrying"
		}
		return &diagnostic.Error{Code: diagnostic.CodeTimeout, Summary: summary, Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Hint: hint, Cause: cause}
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine process cannot be inspected", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: cause}
}

func (b *Backend) command(machine domain.Machine, runtime domain.Runtime, attachment domain.NetworkAttachment, options backend.StartOptions) (string, []string, error) {
	var executable, machineType string
	switch machine.Arch {
	case "", "x86_64", "amd64":
		executable, machineType = "qemu-system-x86_64", "q35,accel=kvm"
	case "aarch64", "arm64":
		executable, machineType = "qemu-system-aarch64", "virt,accel=kvm"
	default:
		return "", nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "machine architecture is not supported", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "received architecture", Value: machine.Arch}, {Label: "supported architectures", Value: "x86_64, amd64, aarch64, arm64"}}}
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
		wait := "off"
		if options.WaitForCloudInit {
			wait = "on"
		}
		args = append(args,
			"-chardev", "socket,id=probe-cloudinit,path="+runtime.SerialPath+",server=on,wait="+wait,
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
