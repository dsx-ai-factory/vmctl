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

type LinuxManager struct {
	Store      *state.Store
	Runner     CommandRunner
	UID        int
	RuntimeDir string
	NetdPath   string
	UseSudo    bool
}

func NewLinuxManager(store *state.Store, uid int, runtimeDir string) *LinuxManager {
	return &LinuxManager{
		Store: store, Runner: ExecRunner{}, UID: uid, RuntimeDir: runtimeDir,
		NetdPath: findNetd(), UseSudo: os.Geteuid() != 0,
	}
}

func (m *LinuxManager) Prepare(ctx context.Context, machine domain.Machine) (domain.NetworkAttachment, error) {
	network, err := m.resolve(machine.Network)
	if err != nil {
		return domain.NetworkAttachment{}, err
	}
	tap := interfaceName("vmt", machine.ID)
	if err := m.runNetd(ctx, "prepare", "--bridge", network.Bridge, "--tap", tap, "--uid", strconv.Itoa(m.UID), "--mtu", strconv.Itoa(network.MTU)); err != nil {
		return domain.NetworkAttachment{}, fmt.Errorf("prepare network %q: %w", network.Name, err)
	}
	attachment := domain.NetworkAttachment{NetworkID: network.ID, Bridge: network.Bridge, Tap: tap, MTU: network.MTU}
	if machine.AllowEgress {
		dir := filepath.Join(m.RuntimeDir, machine.ID)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			_ = m.runNetd(ctx, "release", "--tap", tap)
			return domain.NetworkAttachment{}, fmt.Errorf("create egress runtime directory: %w", err)
		}
		attachment.EgressSocket = filepath.Join(dir, "passt.sock")
		attachment.EgressPIDFile = filepath.Join(dir, "passt.pid")
		if err := m.Runner.Run(ctx, "passt", "--socket", attachment.EgressSocket, "--pid", attachment.EgressPIDFile); err != nil {
			_ = m.runNetd(ctx, "release", "--tap", tap)
			return domain.NetworkAttachment{}, fmt.Errorf("start host egress: %w", err)
		}
	}
	return attachment, nil
}

func (m *LinuxManager) Release(ctx context.Context, attachment domain.NetworkAttachment) error {
	if attachment.EgressPIDFile != "" {
		data, err := os.ReadFile(attachment.EgressPIDFile)
		if err == nil {
			if pid, parseErr := strconv.Atoi(strings.TrimSpace(string(data))); parseErr == nil && pid > 0 {
				if signalErr := syscall.Kill(pid, syscall.SIGTERM); signalErr != nil && signalErr != syscall.ESRCH {
					return fmt.Errorf("stop host egress: %w", signalErr)
				}
			}
		}
	}
	if attachment.Tap == "" {
		return nil
	}
	if err := m.runNetd(ctx, "release", "--tap", attachment.Tap); err != nil {
		return fmt.Errorf("release network: %w", err)
	}
	return nil
}

func (m *LinuxManager) Destroy(ctx context.Context, network domain.Network) error {
	if network.Bridge == "" {
		return nil
	}
	if err := m.runNetd(ctx, "delete-bridge", "--bridge", network.Bridge); err != nil {
		return fmt.Errorf("destroy network %q: %w", network.Name, err)
	}
	return nil
}

func (m *LinuxManager) runNetd(ctx context.Context, args ...string) error {
	path := m.NetdPath
	if path == "" {
		path = "vm-netd"
	}
	if m.UseSudo {
		return m.Runner.Run(ctx, "sudo", append([]string{"--", path}, args...)...)
	}
	return m.Runner.Run(ctx, path, args...)
}

func findNetd() string {
	executable, err := os.Executable()
	if err == nil {
		candidate := filepath.Join(filepath.Dir(executable), "vm-netd")
		if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
			return candidate
		}
	}
	if path, err := exec.LookPath("vm-netd"); err == nil {
		return path
	}
	return "vm-netd"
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
