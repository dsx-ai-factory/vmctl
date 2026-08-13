package network

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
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

func (m *LinuxManager) Prepare(ctx context.Context, machine domain.Machine) (domain.NetworkAttachment, error) {
	network, err := m.resolve(machine.Network)
	if err != nil {
		return domain.NetworkAttachment{}, err
	}
	tap := interfaceName("vmt", machine.ID)
	anchor, holder, err := m.namespace(ctx)
	if err != nil {
		return domain.NetworkAttachment{}, err
	}
	attachment := domain.NetworkAttachment{
		NetworkID: network.ID, Bridge: network.Bridge, Tap: tap, MTU: network.MTU,
		NamespacePID: anchor, NamespaceHolderPID: holder,
	}
	if err := m.reconcileBridges(ctx, anchor); err != nil {
		_ = m.Processes.Stop(holder)
		return domain.NetworkAttachment{}, err
	}
	if err := m.prepareTap(ctx, anchor, network, tap); err != nil {
		_ = m.Processes.Stop(holder)
		return domain.NetworkAttachment{}, fmt.Errorf("prepare network %q: %w", network.Name, err)
	}
	openTap := m.OpenTap
	if openTap == nil {
		openTap = openTapFile
	}
	attachment.TapFile, err = openTap(ctx, anchor, tap)
	if err != nil {
		_ = m.releaseTap(ctx, anchor, tap)
		_ = m.Processes.Stop(holder)
		return domain.NetworkAttachment{}, fmt.Errorf("open network %q TAP: %w", network.Name, err)
	}
	openNetNS := m.OpenNetNS
	if openNetNS == nil {
		openNetNS = func(pid int) (*os.File, error) { return os.Open(fmt.Sprintf("/proc/%d/ns/net", pid)) }
	}
	attachment.NamespaceFile, err = openNetNS(anchor)
	if err != nil {
		_ = attachment.TapFile.Close()
		_ = m.releaseTap(ctx, anchor, tap)
		_ = m.Processes.Stop(holder)
		return domain.NetworkAttachment{}, fmt.Errorf("retain network %q namespace: %w", network.Name, err)
	}
	if machine.AllowEgress {
		attachment.AllowEgress = true
	}
	return attachment, nil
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

func (m *LinuxManager) Release(ctx context.Context, attachment domain.NetworkAttachment) error {
	if attachment.EgressPIDFile != "" {
		data, err := os.ReadFile(attachment.EgressPIDFile)
		if err == nil {
			if pid, parseErr := strconv.Atoi(strings.TrimSpace(string(data))); parseErr == nil && pid > 0 {
				commandLine, readErr := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
				if readErr == nil && passtCommandMatches(commandLine, attachment.EgressSocket) {
					if signalErr := syscall.Kill(pid, syscall.SIGTERM); signalErr != nil && signalErr != syscall.ESRCH {
						return fmt.Errorf("stop host egress: %w", signalErr)
					}
				} else if readErr != nil && !os.IsNotExist(readErr) {
					return fmt.Errorf("inspect host egress process %d: %w", pid, readErr)
				}
			}
		}
		_ = os.Remove(attachment.EgressSocket)
		_ = os.Remove(attachment.EgressPIDFile)
	}
	if attachment.Tap == "" {
		return nil
	}
	anchor := m.existingNamespace()
	if anchor == 0 {
		return nil
	}
	if err := m.releaseTap(ctx, anchor, attachment.Tap); err != nil {
		return fmt.Errorf("release network: %w", err)
	}
	return nil
}

func passtCommandMatches(commandLine []byte, socket string) bool {
	arguments := strings.Split(strings.TrimRight(string(commandLine), "\x00"), "\x00")
	if len(arguments) == 0 || (filepath.Base(arguments[0]) != "passt" && filepath.Base(arguments[0]) != "passt.avx2") {
		return false
	}
	for index, argument := range arguments[:len(arguments)-1] {
		if (argument == "--socket" || argument == "--socket-path" || argument == "-s") && arguments[index+1] == socket {
			return true
		}
	}
	return false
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
		pid, err := readPID(machine.Runtime.PIDFile)
		if err == nil && m.Processes.Alive(pid) {
			return pid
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

func MACForID(id string) string {
	digest := sha256.Sum256([]byte(id))
	// Set the locally administered bit and clear the multicast bit.
	digest[0] = (digest[0] | 0x02) & 0xfe
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", digest[0], digest[1], digest[2], digest[3], digest[4], digest[5])
}
