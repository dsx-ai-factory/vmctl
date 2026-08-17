package network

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
	"unsafe"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/macaddr"
	"github.com/awrenn/vm/internal/state"
	"github.com/awrenn/vm/internal/subprocess"
)

type CommandRunner interface {
	Run(context.Context, string, ...string) error
}

type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, name string, args ...string) error {
	return subprocess.Run(ctx, subprocess.Spec{Operation: "network command", Executable: name, Arguments: args})
}

type NamespaceProcesses interface {
	Start(context.Context) (int, error)
	Restore(context.Context, int) (int, error)
	Stop(int) error
	Alive(int) bool
}

type ExecNamespaceProcesses struct{}

func (ExecNamespaceProcesses) Start(ctx context.Context) (int, error) {
	hostNamespace, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		return 0, fmt.Errorf("inspect host network namespace: %w", err)
	}
	command := exec.Command("unshare", "--user", "--map-root-user", "--net", "--", "sleep", "infinity")
	return startNamespaceProcess(ctx, command, func(targetNamespace string) bool {
		return targetNamespace != hostNamespace
	})
}

func (ExecNamespaceProcesses) Restore(ctx context.Context, qemuPID int) (int, error) {
	netNamespace, err := retainedNamespace(qemuPID, "net:[")
	if err != nil {
		return 0, fmt.Errorf("find retained network namespace: %w", err)
	}
	userNamespace, err := retainedNamespace(qemuPID, "user:[")
	if err != nil {
		return 0, fmt.Errorf("find retained user namespace: %w", err)
	}
	wantedNamespace, err := os.Readlink(netNamespace)
	if err != nil {
		return 0, fmt.Errorf("inspect retained network namespace: %w", err)
	}
	command := exec.Command("nsenter", "--user="+userNamespace, "--preserve-credentials",
		"--net="+netNamespace, "--", "sleep", "infinity")
	return startNamespaceProcess(ctx, command, func(targetNamespace string) bool {
		return targetNamespace == wantedNamespace
	})
}

func retainedNamespace(pid int, prefix string) (string, error) {
	directory := fmt.Sprintf("/proc/%d/fd", pid)
	entries, err := os.ReadDir(directory)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		path := filepath.Join(directory, entry.Name())
		target, readErr := os.Readlink(path)
		if readErr == nil && strings.HasPrefix(target, prefix) {
			return path, nil
		}
	}
	return "", fmt.Errorf("QEMU process %d has no %s namespace file descriptor", pid, strings.TrimSuffix(prefix, ":["))
}

func startNamespaceProcess(ctx context.Context, command *exec.Cmd, ready func(string) bool) (int, error) {
	if err := command.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return 0, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "a required networking tool is not installed", Fields: []diagnostic.Field{{Label: "required executable", Value: command.Args[0]}, {Label: "provided by", Value: networkingPackage(command.Args[0])}}, Hint: "install " + networkingPackage(command.Args[0]) + " and retry", Cause: err}
		}
		return 0, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "rootless network namespace could not start", Fields: []diagnostic.Field{{Label: "executable", Value: command.Args[0]}}, Hint: "run 'vm doctor' to inspect host networking support", Cause: err}
	}
	pid := command.Process.Pid
	go func() { _ = command.Wait() }()

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if !processAlive(pid) {
			return 0, &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "rootless network namespace could not start", Fields: []diagnostic.Field{{Label: "executable", Value: command.Args[0]}, {Label: "reason", Value: "blocked by host security policy"}}, Hint: "run 'just setup-dev' to authorize the repository-built vm executable"}
		}
		targetNamespace, readErr := os.Readlink(fmt.Sprintf("/proc/%d/ns/net", pid))
		if readErr == nil && ready(targetNamespace) {
			return pid, nil
		}
		select {
		case <-ctx.Done():
			_ = syscall.Kill(pid, syscall.SIGTERM)
			return 0, &diagnostic.Error{Code: diagnostic.CodeTimeout, Summary: "rootless network namespace did not become ready", Fields: []diagnostic.Field{{Label: "timeout", Value: "15s"}}, Hint: "run 'vm doctor' to inspect host networking support", Cause: ctx.Err()}
		case <-ticker.C:
		}
	}
}

func networkingPackage(executable string) string {
	switch filepath.Base(executable) {
	case "unshare", "nsenter":
		return "util-linux"
	case "ip":
		return "iproute2"
	default:
		return filepath.Base(executable)
	}
}

func (ExecNamespaceProcesses) Stop(pid int) error {
	if pid < 1 {
		return nil
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && err != syscall.ESRCH {
		return err
	}
	return nil
}

func (ExecNamespaceProcesses) Alive(pid int) bool { return processAlive(pid) }

type LinuxManager struct {
	Store                 *state.Store
	Runner                CommandRunner
	Processes             NamespaceProcesses
	RuntimeDir            string
	OpenTap               func(context.Context, int, string) (*os.File, error)
	OpenNetNS             func(int) (*os.File, error)
	OpenUserNS            func(int) (*os.File, error)
	LookupHostLink        func(string) (HostLink, bool, error)
	LookupExportNamespace func() (ExportNamespace, bool)
	EnterExportNamespace  func(context.Context, ExportNamespace) (int, func(), error)
	EnterPairNamespace    func(context.Context, ExportNamespace, string) (int, error)
	StartPairNamespace    func(context.Context, string) (int, error)
	PairOutput            func(context.Context, string, ...string) ([]byte, error)
	PairProcessAlive      func(int) bool
	PairAnchorOwned       func(int, string) bool
	EffectiveUID          func() int
}

func NewLinuxManager(store *state.Store, runtimeDir string) *LinuxManager {
	return &LinuxManager{
		Store: store, Runner: ExecRunner{}, Processes: ExecNamespaceProcesses{}, RuntimeDir: runtimeDir,
	}
}

func (m *LinuxManager) Prepare(ctx context.Context, machine domain.Machine) (domain.NetworkAttachment, error) {
	anchor, holder, err := m.namespace(ctx)
	if err != nil {
		return domain.NetworkAttachment{}, networkPreparationError(machine, "create or recover shared network namespace", "", "", err)
	}
	attachment := domain.NetworkAttachment{
		NamespacePID: anchor, NamespaceHolderPID: holder, AllowEgress: machine.AllowEgress,
	}
	if err := m.reconcileBridges(ctx, anchor); err != nil {
		_ = m.Processes.Stop(holder)
		return domain.NetworkAttachment{}, networkPreparationError(machine, "prepare network bridges", "", "", err)
	}
	openTap := m.OpenTap
	if openTap == nil {
		openTap = openTapFile
	}
	for index, nic := range machine.NICs {
		network, resolveErr := m.resolve(nic.NetworkName)
		if resolveErr != nil {
			m.cleanupPrepared(ctx, anchor, holder, attachment.NICs)
			return domain.NetworkAttachment{}, resolveErr
		}
		tap := tapName(machine.ID, network.ID, index)
		if err := m.prepareTap(ctx, anchor, network, tap); err != nil {
			m.cleanupPrepared(ctx, anchor, holder, attachment.NICs)
			return domain.NetworkAttachment{}, networkPreparationError(machine, "attach TAP interface to bridge", network.Name, tap, err)
		}
		tapFile, openErr := openTap(ctx, anchor, tap)
		if openErr != nil {
			_ = m.releaseTap(ctx, anchor, tap)
			m.cleanupPrepared(ctx, anchor, holder, attachment.NICs)
			return domain.NetworkAttachment{}, networkPreparationError(machine, "open TAP interface", network.Name, tap, openErr)
		}
		attachment.NICs = append(attachment.NICs, domain.NICAttachment{
			NetworkID: network.ID, Bridge: network.Bridge, Tap: tap, MTU: network.MTU, TapFile: tapFile,
		})
	}
	openNetNS := m.OpenNetNS
	if openNetNS == nil {
		openNetNS = func(pid int) (*os.File, error) { return os.Open(fmt.Sprintf("/proc/%d/ns/net", pid)) }
	}
	attachment.NamespaceFile, err = openNetNS(anchor)
	if err != nil {
		m.cleanupPrepared(ctx, anchor, holder, attachment.NICs)
		return domain.NetworkAttachment{}, networkPreparationError(machine, "retain network namespace", "", "", err)
	}
	openUserNS := m.OpenUserNS
	if openUserNS == nil {
		openUserNS = func(pid int) (*os.File, error) { return os.Open(fmt.Sprintf("/proc/%d/ns/user", pid)) }
	}
	attachment.UserNamespaceFile, err = openUserNS(anchor)
	if err != nil {
		_ = attachment.NamespaceFile.Close()
		m.cleanupPrepared(ctx, anchor, holder, attachment.NICs)
		return domain.NetworkAttachment{}, networkPreparationError(machine, "retain user namespace", "", "", err)
	}
	return attachment, nil
}

func networkPreparationError(machine domain.Machine, stage, network, iface string, cause error) error {
	var structured *diagnostic.Error
	if errors.As(cause, &structured) {
		return cause
	}
	fields := []diagnostic.Field{{Label: "machine", Value: machine.Name}}
	if network != "" {
		fields = append(fields, diagnostic.Field{Label: "network", Value: network})
	}
	if iface != "" {
		fields = append(fields, diagnostic.Field{Label: "interface", Value: iface})
	}
	fields = append(fields, diagnostic.Field{Label: "stage", Value: stage})
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine network preparation failed", Fields: fields, Hint: "run 'vm doctor' to inspect host networking support", Cause: cause}
}

func (m *LinuxManager) cleanupPrepared(ctx context.Context, anchor, holder int, nics []domain.NICAttachment) {
	for _, nic := range nics {
		if nic.TapFile != nil {
			_ = nic.TapFile.Close()
		}
		_ = m.releaseTap(ctx, anchor, nic.Tap)
	}
	_ = m.Processes.Stop(holder)
}

func openTapFile(ctx context.Context, namespacePID int, tap string) (*os.File, error) {
	sockets, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_DGRAM, 0)
	if err != nil {
		return nil, err
	}
	parent := os.NewFile(uintptr(sockets[0]), "tap-fd-parent")
	child := os.NewFile(uintptr(sockets[1]), "tap-fd-child")
	defer parent.Close()
	defer child.Close()
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	arguments := []string{"--target", strconv.Itoa(namespacePID), "--user", "--preserve-credentials", "--net", "--", executable, "_tap-open", tap, "3"}
	if _, err := subprocess.Output(ctx, subprocess.Spec{Operation: "tap helper", Executable: "nsenter", Arguments: arguments, ExtraFiles: []*os.File{child}}); err != nil {
		return nil, fmt.Errorf("open TAP helper: %w", err)
	}
	message := make([]byte, 1)
	control := make([]byte, syscall.CmsgSpace(4))
	_, controlBytes, _, _, err := syscall.Recvmsg(sockets[0], message, control, 0)
	if err != nil {
		return nil, err
	}
	messages, err := syscall.ParseSocketControlMessage(control[:controlBytes])
	if err != nil || len(messages) != 1 {
		return nil, fmt.Errorf("TAP helper returned no file descriptor")
	}
	fds, err := syscall.ParseUnixRights(&messages[0])
	if err != nil || len(fds) != 1 {
		return nil, fmt.Errorf("TAP helper returned invalid file descriptor")
	}
	return os.NewFile(uintptr(fds[0]), tap), nil
}

func SendTapFile(tap string, socketFD int) error {
	file, err := os.OpenFile("/dev/net/tun", os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	request := make([]byte, 40)
	copy(request[:16], tap)
	*(*uint16)(unsafe.Pointer(&request[16])) = 0x0002 | 0x1000 // IFF_TAP | IFF_NO_PI
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, file.Fd(), 0x400454ca, uintptr(unsafe.Pointer(&request[0])))
	if errno != 0 {
		return errno
	}
	return syscall.Sendmsg(socketFD, []byte{1}, syscall.UnixRights(int(file.Fd())), nil, 0)
}

func (m *LinuxManager) Release(ctx context.Context, attachment domain.NetworkAttachment) error {
	if len(attachment.NICs) == 0 {
		return nil
	}
	anchor := attachment.NamespacePID
	if anchor == 0 || !m.Processes.Alive(anchor) {
		anchor = m.existingNamespace()
	}
	if anchor == 0 {
		return nil
	}
	// TAPs and their containing namespace are disposable runtime state. The
	// namespace anchor can disappear between discovery and nsenter when QEMU
	// exits, and the kernel removes all of its links when the namespace closes.
	// A stale TAP in a namespace retained by another VM is also safe: Prepare
	// reconciles it before reuse, and the namespace eventually disappears.
	for _, nic := range attachment.NICs {
		_ = m.releaseTap(ctx, anchor, nic.Tap)
	}
	machines, err := m.Store.List()
	if err != nil {
		return err
	}
	running := 0
	for _, machine := range machines {
		if machine.State != domain.MachineStopped && machine.Runtime != nil && machine.Runtime.NamespacePID == anchor {
			running++
		}
	}
	if running <= 1 {
		_ = m.Processes.Stop(anchor)
	}
	return nil
}

func (m *LinuxManager) Destroy(ctx context.Context, network domain.Network) error {
	if network.Bridge == "" {
		return nil
	}
	anchor := m.existingNamespace()
	if anchor == 0 {
		return nil
	}
	if err := m.inNamespace(ctx, anchor, "ip", "link", "delete", network.Bridge); err != nil {
		if isPermissionError(err) {
			return &HostPrivilegeError{Network: network.Name, Operation: "delete managed bridge", Capability: "CAP_SYS_ADMIN", Err: syscall.EPERM}
		}
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "network runtime cleanup failed", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "stage", Value: "delete bridge"}}, Hint: "inspect the network namespace before retrying", Cause: err}
	}
	return nil
}

func (m *LinuxManager) namespace(ctx context.Context) (anchor, holder int, err error) {
	if anchor = m.existingNamespace(); anchor != 0 {
		return anchor, 0, nil
	}
	anchor, err = m.restoreNamespace(ctx)
	if err != nil {
		return 0, 0, err
	}
	if anchor != 0 {
		return anchor, anchor, nil
	}
	holder, err = m.Processes.Start(ctx)
	if err != nil {
		return 0, 0, err
	}
	return holder, holder, nil
}

func (m *LinuxManager) restoreNamespace(ctx context.Context) (int, error) {
	machines, err := m.Store.List()
	if err != nil {
		return 0, err
	}
	var restoreErr error
	for _, machine := range machines {
		if machine.State == domain.MachineStopped || machine.Runtime == nil || machine.Runtime.PIDFile == "" {
			continue
		}
		qemuPID, readErr := readPID(machine.Runtime.PIDFile)
		if readErr != nil || !processAlive(qemuPID) {
			continue
		}
		anchor, currentErr := m.Processes.Restore(ctx, qemuPID)
		if currentErr == nil {
			return anchor, nil
		}
		restoreErr = currentErr
	}
	if restoreErr != nil {
		return 0, fmt.Errorf("restore shared network namespace: %w", restoreErr)
	}
	return 0, nil
}

func (m *LinuxManager) existingNamespace() int {
	machines, err := m.Store.List()
	if err != nil {
		return 0
	}
	for _, machine := range machines {
		if machine.State == domain.MachineStopped || machine.Runtime == nil {
			continue
		}
		if machine.Runtime.NamespacePID > 0 && m.Processes.Alive(machine.Runtime.NamespacePID) {
			return machine.Runtime.NamespacePID
		}
	}
	pairs, err := m.Store.ListNetworkPairs()
	if err != nil {
		return 0
	}
	for _, pair := range pairs {
		if pair.NamespacePID > 0 && m.Processes.Alive(pair.NamespacePID) && ownedPairAnchor(pair.NamespacePID, pair.ID) {
			return pair.NamespacePID
		}
	}
	return 0
}

func (m *LinuxManager) reconcileBridges(ctx context.Context, anchor int) error {
	networks, err := m.Store.ListNetworks()
	if err != nil {
		return err
	}
	for _, network := range networks {
		if err := m.ensureBridge(ctx, anchor, network); err != nil {
			return fmt.Errorf("reconcile network %q: %w", network.Name, err)
		}
	}
	return nil
}

func (m *LinuxManager) ensureBridge(ctx context.Context, anchor int, network domain.Network) error {
	script := `
if ! ip link show dev "$1" >/dev/null 2>&1; then
    ip link add "$1" type bridge
fi
ip link set dev "$1" mtu "$2" up
`
	return m.inNamespace(ctx, anchor, "sh", "-eu", "-c", script, "sh", network.Bridge, strconv.Itoa(network.MTU))
}

func (m *LinuxManager) prepareTap(ctx context.Context, anchor int, network domain.Network, tap string) error {
	script := `
if ! ip link show dev "$2" >/dev/null 2>&1; then
    ip tuntap add dev "$2" mode tap
fi
ip link set dev "$2" mtu "$3" master "$1" up
`
	return m.inNamespace(ctx, anchor, "sh", "-eu", "-c", script, "sh", network.Bridge, tap, strconv.Itoa(network.MTU))
}

func (m *LinuxManager) releaseTap(ctx context.Context, anchor int, tap string) error {
	script := `
if ip link show dev "$1" >/dev/null 2>&1; then
    ip link delete "$1"
fi
`
	return m.inNamespace(ctx, anchor, "sh", "-eu", "-c", script, "sh", tap)
}

func (m *LinuxManager) inNamespace(ctx context.Context, anchor int, command string, args ...string) error {
	nsenterArgs := []string{"--target", strconv.Itoa(anchor)}
	if os.Geteuid() != 0 {
		nsenterArgs = append(nsenterArgs, "--user", "--preserve-credentials")
	}
	nsenterArgs = append(nsenterArgs, "--net", "--", command)
	return m.Runner.Run(ctx, "nsenter", append(nsenterArgs, args...)...)
}

func readPID(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid < 1 {
		return 0, fmt.Errorf("invalid PID file %q", path)
	}
	return pid, nil
}

func processAlive(pid int) bool {
	if pid < 1 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

func (m *LinuxManager) resolve(name string) (domain.Network, error) {
	return Resolve(m.Store, name)
}

func Resolve(store *state.Store, name string) (domain.Network, error) {
	if name == "" {
		name = "default"
	}
	if name != "default" {
		return store.ResolveNetwork(name)
	}
	id, err := identifier.New()
	if err != nil {
		return domain.Network{}, err
	}
	network := domain.Network{ID: id, Name: "default", Bridge: interfaceName("vmb", id), MTU: 1500, CreatedAt: time.Now().UTC()}
	return store.EnsureDefaultNetwork(network)
}

func interfaceName(prefix, id string) string {
	compact := strings.ReplaceAll(id, "-", "")
	length := 15 - len(prefix)
	if len(compact) > length {
		compact = compact[:length]
	}
	return prefix + compact
}

func tapName(machineID, networkID string, index int) string {
	compact := strings.ReplaceAll(macaddr.ForID(machineID+"\x00"+networkID+"\x00"+strconv.Itoa(index)), ":", "")
	return "vmt" + compact
}

func MACForID(id string) string {
	return macaddr.ForID(id)
}

func MACForAttachment(machineID, networkID string) string {
	return macaddr.ForAttachment(machineID, networkID)
}
