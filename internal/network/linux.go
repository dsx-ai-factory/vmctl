package network

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/state"
)

type CommandRunner interface {
	Run(context.Context, string, ...string) error
}

type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, name string, args ...string) error {
	command := exec.CommandContext(ctx, name, args...)
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, output)
	}
	return nil
}

type NamespaceProcesses interface {
	Start(context.Context) (int, error)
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
	if err := command.Start(); err != nil {
		return 0, fmt.Errorf("start rootless network namespace: %w", err)
	}
	pid := command.Process.Pid
	go func() { _ = command.Wait() }()

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if !processAlive(pid) {
			return 0, fmt.Errorf("rootless network namespace process exited; install the vm AppArmor profile on Ubuntu")
		}
		targetNamespace, readErr := os.Readlink(fmt.Sprintf("/proc/%d/ns/net", pid))
		if readErr == nil && targetNamespace != hostNamespace {
			return pid, nil
		}
		select {
		case <-ctx.Done():
			_ = syscall.Kill(pid, syscall.SIGTERM)
			return 0, fmt.Errorf("wait for rootless network namespace: %w", ctx.Err())
		case <-ticker.C:
		}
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
	Store      *state.Store
	Runner     CommandRunner
	Processes  NamespaceProcesses
	RuntimeDir string
	OpenTap    func(context.Context, int, string) (*os.File, error)
	OpenNetNS  func(int) (*os.File, error)
}

func NewLinuxManager(store *state.Store, runtimeDir string) *LinuxManager {
	return &LinuxManager{
		Store: store, Runner: ExecRunner{}, Processes: ExecNamespaceProcesses{}, RuntimeDir: runtimeDir,
	}
}

func (m *LinuxManager) Prepare(ctx context.Context, machine domain.Machine) ([]domain.NetworkAttachment, error) {
	nics := machine.NICs
	if len(nics) == 0 && machine.Network != "" {
		nics = []domain.MachineNIC{{NetworkName: machine.Network, MAC: machine.MAC, IP: machine.IP}}
	}
	if len(nics) == 0 {
		return nil, nil
	}
	anchor, holder, err := m.namespace(ctx)
	if err != nil {
		return nil, err
	}
	if err := m.reconcileBridges(ctx, anchor); err != nil {
		_ = m.Processes.Stop(holder)
		return nil, err
	}
	openTap := m.OpenTap
	if openTap == nil {
		openTap = openTapFile
	}
	openNetNS := m.OpenNetNS
	if openNetNS == nil {
		openNetNS = func(pid int) (*os.File, error) { return os.Open(fmt.Sprintf("/proc/%d/ns/net", pid)) }
	}
	attachments := make([]domain.NetworkAttachment, 0, len(nics))
	rollback := func() {
		for _, attachment := range attachments {
			if attachment.TapFile != nil {
				_ = attachment.TapFile.Close()
			}
			if attachment.NamespaceFile != nil {
				_ = attachment.NamespaceFile.Close()
			}
			_ = m.releaseTap(ctx, anchor, attachment.Tap)
		}
		_ = m.Processes.Stop(holder)
	}
	for _, nic := range nics {
		network, resolveErr := m.resolve(nic.NetworkName)
		if resolveErr != nil {
			rollback()
			return nil, resolveErr
		}
		if nic.NetworkID != "" && nic.NetworkID != network.ID {
			rollback()
			return nil, fmt.Errorf("network %q identity changed", nic.NetworkName)
		}
		tap := attachmentInterfaceName(machine.ID, network.ID)
		attachment := domain.NetworkAttachment{
			NetworkID: network.ID, Bridge: network.Bridge, Tap: tap, MTU: network.MTU,
			NamespacePID: anchor, NamespaceHolderPID: holder,
		}
		if err := m.prepareTap(ctx, anchor, network, tap); err != nil {
			_ = m.releaseTap(ctx, anchor, tap)
			rollback()
			return nil, fmt.Errorf("prepare network %q: %w", network.Name, err)
		}
		attachment.TapFile, err = openTap(ctx, anchor, tap)
		if err != nil {
			_ = m.releaseTap(ctx, anchor, tap)
			rollback()
			return nil, fmt.Errorf("open network %q TAP: %w", network.Name, err)
		}
		attachments = append(attachments, attachment)
	}
	attachments[0].NamespaceFile, err = openNetNS(anchor)
	if err != nil {
		rollback()
		return nil, fmt.Errorf("retain network namespace: %w", err)
	}
	attachments[0].AllowEgress = machine.AllowEgress
	return attachments, nil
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
	command := exec.CommandContext(ctx, "nsenter", "--target", strconv.Itoa(namespacePID), "--user", "--preserve-credentials", "--net", "--", executable, "_tap-open", tap, "3")
	command.ExtraFiles = []*os.File{child}
	if output, err := command.Output(); err != nil {
		return nil, fmt.Errorf("open TAP helper: %w: %s", err, output)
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

func (m *LinuxManager) Release(ctx context.Context, attachments []domain.NetworkAttachment) error {
	if len(attachments) == 0 {
		return nil
	}
	anchor := attachments[0].NamespacePID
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
	for _, attachment := range attachments {
		if attachment.Tap != "" {
			_ = m.releaseTap(ctx, anchor, attachment.Tap)
		}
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
		return fmt.Errorf("destroy network %q: %w", network.Name, err)
	}
	return nil
}

func (m *LinuxManager) namespace(ctx context.Context) (anchor, holder int, err error) {
	if anchor = m.existingNamespace(); anchor != 0 {
		return anchor, 0, nil
	}
	holder, err = m.Processes.Start(ctx)
	if err != nil {
		return 0, 0, err
	}
	return holder, holder, nil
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
	nsenterArgs := []string{"--target", strconv.Itoa(anchor), "--user", "--preserve-credentials", "--net", "--", command}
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
	if name == "" {
		name = "default"
	}
	if name != "default" {
		return m.Store.ResolveNetwork(name)
	}
	id, err := identifier.New()
	if err != nil {
		return domain.Network{}, err
	}
	network := domain.Network{ID: id, Name: "default", Bridge: interfaceName("vmb", id), MTU: 1500, CreatedAt: time.Now().UTC()}
	return m.Store.EnsureDefaultNetwork(network)
}

func interfaceName(prefix, id string) string {
	compact := strings.ReplaceAll(id, "-", "")
	length := 15 - len(prefix)
	if len(compact) > length {
		compact = compact[:length]
	}
	return prefix + compact
}

func attachmentInterfaceName(machineID, networkID string) string {
	digest := sha256.Sum256([]byte(machineID + "\x00" + networkID))
	return fmt.Sprintf("vmt%x", digest[:6])
}

func MACForID(id string) string {
	digest := sha256.Sum256([]byte(id))
	// Set the locally administered bit and clear the multicast bit.
	digest[0] = (digest[0] | 0x02) & 0xfe
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", digest[0], digest[1], digest[2], digest[3], digest[4], digest[5])
}

func MACForAttachment(machineID, networkID string) string {
	return MACForID(machineID + "\x00" + networkID)
}
