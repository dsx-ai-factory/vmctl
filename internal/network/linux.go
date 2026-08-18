package network

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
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
	Start(context.Context, string) (int, error)
	Stop(int) error
	Alive(int) bool
}

type ExecNamespaceProcesses struct{}

func (ExecNamespaceProcesses) Start(ctx context.Context, owner string) (int, error) {
	hostNamespace, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		return 0, fmt.Errorf("inspect host network namespace: %w", err)
	}
	executable, err := os.Executable()
	if err != nil {
		return 0, fmt.Errorf("resolve vm executable for network namespace: %w", err)
	}
	command := exec.Command("unshare", "--user", "--map-root-user", "--net", "--", executable, "_network-anchor", owner)
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if credential, ok := invokingUserCredential(); ok {
		command.SysProcAttr.Credential = credential
	}
	return startNamespaceProcess(ctx, command, func(targetNamespace string) bool {
		return targetNamespace != hostNamespace
	})
}

func invokingUserCredential() (*syscall.Credential, bool) {
	if os.Geteuid() != 0 {
		return nil, false
	}
	uid, uidErr := strconv.Atoi(os.Getenv("SUDO_UID"))
	gid, gidErr := strconv.Atoi(os.Getenv("SUDO_GID"))
	if uidErr != nil || gidErr != nil || uid <= 0 || gid < 0 {
		return nil, false
	}
	return &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}, true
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
	LookupHostLink        func(string) (HostLink, bool, error)
	LookupExportNamespace func(domain.Network) (ExportNamespace, bool)
	EnterExportNamespace  func(context.Context, ExportNamespace) (int, func(), error)
	PairOutput            func(context.Context, string, ...string) ([]byte, error)
	PairProcessAlive      func(int) bool
	NetworkAnchorOwned    func(int, string) bool
	EffectiveUID          func() int
}

func NewLinuxManager(store *state.Store, runtimeDir string) *LinuxManager {
	return &LinuxManager{
		Store: store, Runner: ExecRunner{}, Processes: ExecNamespaceProcesses{}, RuntimeDir: runtimeDir,
	}
}

func (m *LinuxManager) Prepare(ctx context.Context, machine domain.Machine) (domain.NetworkAttachment, error) {
	attachment := domain.NetworkAttachment{AllowEgress: machine.AllowEgress}
	openTap := m.OpenTap
	if openTap == nil {
		openTap = openTapFile
	}
	for index, nic := range machine.NICs {
		network, err := m.resolve(ctx, nic.NetworkName)
		if err != nil {
			m.cleanupPrepared(ctx, attachment.NICs)
			return domain.NetworkAttachment{}, err
		}
		anchor, holder, err := m.networkNamespace(ctx, network)
		if err != nil {
			m.cleanupPrepared(ctx, attachment.NICs)
			return domain.NetworkAttachment{}, networkPreparationError(machine, "create or recover isolated network namespace", network.Name, "", err)
		}
		if err := m.ensureBridge(ctx, anchor, network); err != nil {
			m.cleanupPrepared(ctx, append(attachment.NICs, domain.NICAttachment{NetworkID: network.ID, NamespacePID: anchor, NamespaceHolderPID: holder}))
			return domain.NetworkAttachment{}, networkPreparationError(machine, "prepare network bridge", network.Name, "", err)
		}
		tap := tapName(machine.ID, network.ID, index)
		if err := m.prepareTap(ctx, anchor, network, tap); err != nil {
			m.cleanupPrepared(ctx, append(attachment.NICs, domain.NICAttachment{NetworkID: network.ID, NamespacePID: anchor, NamespaceHolderPID: holder}))
			return domain.NetworkAttachment{}, networkPreparationError(machine, "attach TAP interface to bridge", network.Name, tap, err)
		}
		tapFile, openErr := openTap(ctx, anchor, tap)
		if openErr != nil {
			_ = m.releaseTap(ctx, anchor, tap)
			m.cleanupPrepared(ctx, append(attachment.NICs, domain.NICAttachment{NetworkID: network.ID, NamespacePID: anchor, NamespaceHolderPID: holder}))
			return domain.NetworkAttachment{}, networkPreparationError(machine, "open TAP interface", network.Name, tap, openErr)
		}
		attachment.NICs = append(attachment.NICs, domain.NICAttachment{
			NetworkID: network.ID, Bridge: network.Bridge, Tap: tap, MTU: network.MTU,
			NamespacePID: anchor, NamespaceHolderPID: holder, TapFile: tapFile,
		})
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

func (m *LinuxManager) cleanupPrepared(ctx context.Context, nics []domain.NICAttachment) {
	stopped := make(map[int]string)
	for _, nic := range nics {
		if nic.TapFile != nil {
			_ = nic.TapFile.Close()
		}
		if nic.NamespacePID > 0 && nic.Tap != "" {
			_ = m.releaseTap(ctx, nic.NamespacePID, nic.Tap)
		}
		if nic.NamespaceHolderPID > 0 {
			stopped[nic.NamespaceHolderPID] = nic.NetworkID
		}
	}
	for pid, networkID := range stopped {
		_ = m.Processes.Stop(pid)
		_ = m.Store.ClearNetworkNamespacePID(context.WithoutCancel(ctx), networkID, pid)
	}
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
	legacyTaps := make(map[string]struct{})
	for _, nic := range attachment.NICs {
		anchor := nic.NamespacePID
		if anchor == 0 {
			anchor = attachment.NamespacePID
			legacyTaps[nic.Tap] = struct{}{}
		}
		if nic.NamespacePID > 0 && anchor > 0 && (!m.Processes.Alive(anchor) || !m.networkAnchorOwned(anchor, nic.NetworkID)) {
			if err := m.Store.ClearNetworkNamespacePID(ctx, nic.NetworkID, anchor); err != nil && !errors.Is(err, identifier.ErrNotFound) {
				return err
			}
			continue
		}
		if anchor > 0 && m.Processes.Alive(anchor) && nic.Tap != "" {
			_ = m.releaseTap(ctx, anchor, nic.Tap)
		}
		if nic.NamespacePID == 0 {
			continue
		}
		retain, err := m.networkRuntimeInUse(ctx, nic.NetworkID, nic.Tap, "", "")
		if err != nil {
			return err
		}
		if !retain && anchor > 0 {
			_ = m.Processes.Stop(anchor)
			if err := m.Store.ClearNetworkNamespacePID(ctx, nic.NetworkID, anchor); err != nil && !errors.Is(err, identifier.ErrNotFound) {
				return err
			}
		}
	}
	if attachment.NamespacePID > 0 && len(legacyTaps) != 0 {
		retain, err := m.legacyNamespaceInUse(ctx, attachment.NamespacePID, legacyTaps)
		if err != nil {
			return err
		}
		if !retain {
			_ = m.Processes.Stop(attachment.NamespacePID)
		}
	}
	return nil
}

func (m *LinuxManager) legacyNamespaceInUse(ctx context.Context, namespacePID int, excludedTaps map[string]struct{}) (bool, error) {
	machines, err := m.Store.List(ctx)
	if err != nil {
		return false, err
	}
	for _, machine := range machines {
		if machine.State == domain.MachineStopped || machine.Runtime == nil || machine.Runtime.NamespacePID != namespacePID {
			continue
		}
		for _, nic := range machine.Runtime.NICs {
			if _, excluded := excludedTaps[nic.Tap]; !excluded {
				return true, nil
			}
		}
	}
	return false, nil
}

func (m *LinuxManager) Destroy(ctx context.Context, network domain.Network) error {
	if network.Bridge == "" || network.NamespacePID == 0 {
		return nil
	}
	anchor := network.NamespacePID
	if !m.Processes.Alive(anchor) || !m.networkAnchorOwned(anchor, network.ID) {
		return nil
	}
	script := `
if ip link show dev "$1" >/dev/null 2>&1; then
    ip link delete "$1"
fi
`
	if err := m.inNamespace(ctx, anchor, "sh", "-eu", "-c", script, "sh", network.Bridge); err != nil {
		if isPermissionError(err) {
			return &HostPrivilegeError{Network: network.Name, Operation: "delete managed bridge", Capability: "CAP_SYS_ADMIN", Err: syscall.EPERM}
		}
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "network runtime cleanup failed", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "stage", Value: "delete bridge"}}, Hint: "inspect the network namespace before retrying", Cause: err}
	}
	_ = m.Processes.Stop(anchor)
	return nil
}

func (m *LinuxManager) networkNamespace(ctx context.Context, network domain.Network) (anchor, holder int, err error) {
	current, err := m.Store.ResolveNetwork(ctx, network.ID)
	if err != nil {
		return 0, 0, err
	}
	if current.NamespacePID > 0 && m.Processes.Alive(current.NamespacePID) && m.networkAnchorOwned(current.NamespacePID, current.ID) {
		return current.NamespacePID, 0, nil
	}
	if current.NamespacePID > 0 {
		if err := m.Store.ClearNetworkNamespacePID(ctx, current.ID, current.NamespacePID); err != nil {
			return 0, 0, err
		}
	}
	legacy, err := m.legacyNetworkConsumers(ctx, current.ID)
	if err != nil {
		return 0, 0, err
	}
	if len(legacy) != 0 {
		return 0, 0, &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "network runtime requires namespace migration",
			Fields: []diagnostic.Field{{Label: "network", Value: current.Name}, {Label: "running machines", Lines: legacy}},
			Hint:   "stop the listed machines, then retry so the network can start in its isolated namespace",
		}
	}
	holder, err = m.Processes.Start(ctx, current.ID)
	if err != nil {
		return 0, 0, err
	}
	if err := m.Store.UpdateNetworkNamespacePID(ctx, current.ID, holder); err != nil {
		_ = m.Processes.Stop(holder)
		return 0, 0, err
	}
	return holder, holder, nil
}

func (m *LinuxManager) legacyNetworkConsumers(ctx context.Context, networkID string) ([]string, error) {
	machines, err := m.Store.List(ctx)
	if err != nil {
		return nil, err
	}
	var consumers []string
	for _, machine := range machines {
		if machine.State == domain.MachineStopped || machine.Runtime == nil || machine.Runtime.NamespacePID < 1 || !m.Processes.Alive(machine.Runtime.NamespacePID) {
			continue
		}
		for _, nic := range machine.Runtime.NICs {
			if nic.NetworkID == networkID && nic.NamespacePID == 0 {
				consumers = append(consumers, machine.Name)
				break
			}
		}
	}
	sort.Strings(consumers)
	return consumers, nil
}

func (m *LinuxManager) networkRuntimeInUse(ctx context.Context, networkID, excludedTap, excludedPair, excludedExport string) (bool, error) {
	machines, err := m.Store.List(ctx)
	if err != nil {
		return false, err
	}
	for _, machine := range machines {
		if machine.State == domain.MachineStopped || machine.Runtime == nil {
			continue
		}
		for _, nic := range machine.Runtime.NICs {
			if nic.NetworkID == networkID && nic.Tap != excludedTap {
				return true, nil
			}
		}
	}
	pairs, err := m.Store.ListNetworkPairs(ctx)
	if err != nil {
		return false, err
	}
	for _, pair := range pairs {
		if pair.ID != excludedPair && pair.LocalNetworkID == networkID && pair.NamespacePID > 0 && m.Processes.Alive(pair.NamespacePID) {
			return true, nil
		}
	}
	exports, err := m.Store.ListNetworkExports(ctx)
	if err != nil {
		return false, err
	}
	for _, export := range exports {
		if export.ID != excludedExport && export.NetworkID == networkID && (export.DesiredState == domain.ExportVisible || export.OperationState == domain.ExportApplying) {
			return true, nil
		}
	}
	return false, nil
}

func (m *LinuxManager) networkAnchorOwned(pid int, networkID string) bool {
	if m.NetworkAnchorOwned != nil {
		return m.NetworkAnchorOwned(pid, networkID)
	}
	return ownedNetworkAnchor(pid, networkID)
}

func ownedNetworkAnchor(pid int, networkID string) bool {
	if pid < 1 {
		return false
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return false
	}
	command := strings.ReplaceAll(string(data), "\x00", " ")
	return strings.Contains(command, "_network-anchor "+networkID)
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

func processAlive(pid int) bool {
	if pid < 1 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

func (m *LinuxManager) resolve(ctx context.Context, name string) (domain.Network, error) {
	return Resolve(ctx, m.Store, name)
}

func Resolve(ctx context.Context, store *state.Store, name string) (domain.Network, error) {
	if name == "" {
		name = "default"
	}
	if name != "default" {
		return store.ResolveNetwork(ctx, name)
	}
	id, err := identifier.New()
	if err != nil {
		return domain.Network{}, err
	}
	network := domain.Network{ID: id, Name: "default", Bridge: interfaceName("vmb", id), MTU: 1500, CreatedAt: time.Now().UTC()}
	return store.EnsureDefaultNetwork(ctx, network)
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
