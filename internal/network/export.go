package network

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/macaddr"
)

type HostLink struct {
	MAC   string
	MTU   int
	Alias string
}

type ExportNamespace struct {
	Network string
	User    string
}

func NewExport(network domain.Network, id string, now time.Time) domain.NetworkExport {
	return domain.NetworkExport{
		ID: id, NetworkID: network.ID,
		HostInterface: interfaceName("vmx", id), NetworkInterface: interfaceName("vme", id),
		HostMAC: macaddr.ForID("network-export\x00" + id), MTU: network.MTU,
		DesiredState: domain.ExportHidden, OperationState: domain.ExportApplying,
		CreatedAt: now.UTC(), UpdatedAt: now.UTC(),
	}
}

func (m *LinuxManager) Observe(ctx context.Context, network domain.Network, export domain.NetworkExport) (domain.ExportRuntimeState, error) {
	host, hostExists, err := m.hostLink(export.HostInterface)
	if err != nil {
		return "", fmt.Errorf("inspect host veth %q: %w", export.HostInterface, err)
	}
	alias := exportAlias(export.ID)
	if hostExists && (!strings.EqualFold(host.MAC, export.HostMAC) || host.MTU != export.MTU || host.Alias != alias) {
		return domain.ExportRuntimeConflict, nil
	}
	namespace, namespaceExists := m.exportNamespace(ctx, network)
	networkExists := false
	if namespaceExists {
		var identityMatches bool
		networkExists, identityMatches, err = m.namespaceLinkState(ctx, namespace, export.NetworkInterface, alias)
		if err != nil {
			if os.Geteuid() != 0 && isPermissionError(err) {
				if hostExists {
					return domain.ExportRuntimePresent, nil
				}
				return domain.ExportRuntimeAbsent, nil
			}
			return "", fmt.Errorf("inspect VM-side veth %q: %w", export.NetworkInterface, err)
		}
		if networkExists && !identityMatches {
			return domain.ExportRuntimeConflict, nil
		}
	}
	switch {
	case hostExists && networkExists:
		return domain.ExportRuntimePresent, nil
	case !hostExists && networkExists:
		return domain.ExportRuntimeAttached, nil
	case !hostExists && !networkExists:
		return domain.ExportRuntimeAbsent, nil
	default:
		return domain.ExportRuntimePartial, nil
	}
}

func (m *LinuxManager) Publish(ctx context.Context, network domain.Network, export domain.NetworkExport) error {
	published := false
	observed, err := m.Observe(ctx, network, export)
	if err != nil {
		return err
	}
	switch observed {
	case domain.ExportRuntimePresent, domain.ExportRuntimeAttached:
		return nil
	case domain.ExportRuntimeConflict:
		return exportConflict(network, export)
	case domain.ExportRuntimePartial:
		return partialExport(network, export)
	}
	namespace, ok := m.exportNamespace(ctx, network)
	if !ok {
		anchor, holder, namespaceErr := m.networkNamespace(ctx, network)
		if namespaceErr != nil {
			return publishError(network.Name, "start isolated network namespace", namespaceErr)
		}
		if holder > 0 {
			defer func() {
				if published {
					return
				}
				_ = m.releaseUnusedNetworkNamespace(context.WithoutCancel(ctx), network.ID, export.ID)
			}()
		}
		if err := m.ensureBridge(ctx, anchor, network); err != nil {
			return publishError(network.Name, "prepare network bridge", err)
		}
		namespace, ok = m.exportNamespace(ctx, network)
		if !ok {
			return publishError(network.Name, "locate isolated network namespace", errors.New("network namespace is unavailable"))
		}
	}
	if err := m.Runner.Run(ctx, "ip", "link", "add", "name", export.HostInterface,
		"address", export.HostMAC, "mtu", strconv.Itoa(export.MTU), "type", "veth",
		"peer", "name", export.NetworkInterface); err != nil {
		return publishError(network.Name, "publish host veth", err)
	}
	rollback := true
	defer func() {
		if rollback {
			_ = m.Runner.Run(context.WithoutCancel(ctx), "ip", "link", "delete", export.HostInterface)
		}
	}()
	anchor, cleanup, err := m.enterExportNamespace(ctx, namespace)
	if err != nil {
		if isPermissionError(err) {
			return &HostPrivilegeError{Network: network.Name, Operation: "enter VM network namespace", Capability: "CAP_SYS_ADMIN", Err: syscall.EPERM}
		}
		return publishError(network.Name, "enter VM network namespace", err)
	}
	defer cleanup()
	if err := m.Runner.Run(ctx, "ip", "link", "set", "dev", export.HostInterface, "alias", exportAlias(export.ID)); err != nil {
		return publishError(network.Name, "identify host veth", err)
	}
	if err := m.Runner.Run(ctx, "ip", "link", "set", "dev", export.NetworkInterface,
		"netns", strconv.Itoa(anchor)); err != nil {
		return publishError(network.Name, "move VM-side veth", err)
	}
	if err := m.inNamespace(ctx, anchor, "ip", "link", "set", "dev", export.NetworkInterface,
		"alias", exportAlias(export.ID)); err != nil {
		return publishError(network.Name, "identify VM-side veth", err)
	}
	if err := m.inNamespace(ctx, anchor, "ip", "link", "set", "dev", export.NetworkInterface,
		"mtu", strconv.Itoa(export.MTU), "master", network.Bridge, "up"); err != nil {
		return publishError(network.Name, "attach VM-side veth", err)
	}
	if err := m.Runner.Run(ctx, "ip", "link", "set", "dev", export.HostInterface, "up"); err != nil {
		return publishError(network.Name, "enable host veth", err)
	}
	rollback = false
	published = true
	return nil
}

func (m *LinuxManager) Hide(ctx context.Context, network domain.Network, export domain.NetworkExport) error {
	observed, err := m.Observe(ctx, network, export)
	if err != nil {
		return err
	}
	if observed == domain.ExportRuntimeAbsent && os.Geteuid() != 0 {
		if _, namespaceExists := m.exportNamespace(ctx, network); namespaceExists {
			return &HostPrivilegeError{Network: network.Name, Operation: "inspect VM-side veth", Capability: "CAP_SYS_ADMIN", Err: syscall.EPERM}
		}
	}
	switch observed {
	case domain.ExportRuntimeAbsent:
		return m.releaseUnusedNetworkNamespace(ctx, network.ID, export.ID)
	case domain.ExportRuntimeAttached:
		return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network export is still in use", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "consumer interface", Value: export.NetworkInterface}}, Hint: "detach the live consumer before hiding the network"}
	case domain.ExportRuntimeConflict:
		return exportConflict(network, export)
	case domain.ExportRuntimePartial:
		return partialExport(network, export)
	}
	if err := m.Runner.Run(ctx, "ip", "link", "delete", export.HostInterface); err != nil {
		return publishError(network.Name, "withdraw host veth", err)
	}
	return m.releaseUnusedNetworkNamespace(ctx, network.ID, export.ID)
}

func (m *LinuxManager) hostLink(name string) (HostLink, bool, error) {
	if m.LookupHostLink != nil {
		return m.LookupHostLink(name)
	}
	link, err := net.InterfaceByName(name)
	if err != nil {
		var opErr *net.OpError
		if errors.As(err, &opErr) || strings.Contains(strings.ToLower(err.Error()), "no such") {
			return HostLink{}, false, nil
		}
		return HostLink{}, false, err
	}
	alias, err := os.ReadFile("/sys/class/net/" + name + "/ifalias")
	if err != nil {
		return HostLink{}, false, err
	}
	return HostLink{MAC: link.HardwareAddr.String(), MTU: link.MTU, Alias: strings.TrimSpace(string(alias))}, true, nil
}

func (m *LinuxManager) namespaceLinkState(ctx context.Context, namespace ExportNamespace, name, alias string) (bool, bool, error) {
	err := m.inExportNamespace(ctx, namespace, "ip", "link", "show", "dev", name)
	if err != nil {
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			return false, false, err
		}
		if strings.Contains(err.Error(), "does not exist") || strings.Contains(err.Error(), "Cannot find device") || strings.Contains(err.Error(), "exit status 1") {
			return false, false, nil
		}
		return false, false, err
	}
	script := `
details="$(ip -details link show dev "$1")"
case "$details" in
    *"alias $2"*) ;;
    *) exit 1 ;;
esac
`
	err = m.inExportNamespace(ctx, namespace, "sh", "-eu", "-c", script, "sh", name, alias)
	if err == nil {
		return true, true, nil
	}
	if strings.Contains(err.Error(), "exit status 1") {
		return true, false, nil
	}
	return true, false, err
}

func exportAlias(id string) string { return "vm-export:" + id }

func (m *LinuxManager) exportNamespace(ctx context.Context, network domain.Network) (ExportNamespace, bool) {
	if m.LookupExportNamespace != nil {
		return m.LookupExportNamespace(network)
	}
	current, err := m.Store.ResolveNetwork(ctx, network.ID)
	if err != nil || current.NamespacePID < 1 || !m.Processes.Alive(current.NamespacePID) || !m.networkAnchorOwned(current.NamespacePID, current.ID) {
		return ExportNamespace{}, false
	}
	hostNamespace, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		return ExportNamespace{}, false
	}
	hostUserNamespace, err := os.Readlink("/proc/self/ns/user")
	if err != nil {
		return ExportNamespace{}, false
	}
	networkPath := fmt.Sprintf("/proc/%d/ns/net", current.NamespacePID)
	networkTarget, networkErr := os.Readlink(networkPath)
	if networkErr != nil || networkTarget == hostNamespace {
		return ExportNamespace{}, false
	}
	userPath := fmt.Sprintf("/proc/%d/ns/user", current.NamespacePID)
	userTarget, userErr := os.Readlink(userPath)
	if userErr != nil || userTarget == hostUserNamespace {
		userPath = ""
	}
	return ExportNamespace{Network: networkPath, User: userPath}, true
}

func (m *LinuxManager) releaseUnusedNetworkNamespace(ctx context.Context, networkID, excludedExport string) error {
	retain, err := m.networkRuntimeInUse(ctx, networkID, "", "", excludedExport)
	if err != nil || retain {
		return err
	}
	network, err := m.Store.ResolveNetwork(ctx, networkID)
	if err != nil {
		return err
	}
	if network.NamespacePID < 1 || !m.Processes.Alive(network.NamespacePID) || !m.networkAnchorOwned(network.NamespacePID, network.ID) {
		return nil
	}
	if err := m.Processes.Stop(network.NamespacePID); err != nil {
		return err
	}
	return m.Store.ClearNetworkNamespacePID(ctx, network.ID, network.NamespacePID)
}

func (m *LinuxManager) inExportNamespace(ctx context.Context, namespace ExportNamespace, command string, args ...string) error {
	nsenterArgs := make([]string, 0, 5)
	if os.Geteuid() != 0 && namespace.User != "" {
		nsenterArgs = append(nsenterArgs, "--user="+namespace.User, "--preserve-credentials")
	}
	nsenterArgs = append(nsenterArgs, "--net="+namespace.Network, "--", command)
	return m.Runner.Run(ctx, "nsenter", append(nsenterArgs, args...)...)
}

func (m *LinuxManager) enterExportNamespace(ctx context.Context, namespace ExportNamespace) (int, func(), error) {
	if m.EnterExportNamespace != nil {
		return m.EnterExportNamespace(ctx, namespace)
	}
	target, err := os.Readlink(namespace.Network)
	if err != nil {
		return 0, nil, fmt.Errorf("inspect retained network namespace: %w", err)
	}
	command := exec.CommandContext(ctx, "nsenter", "--net="+namespace.Network, "--", "sleep", "infinity")
	if err := command.Start(); err != nil {
		return 0, nil, err
	}
	done := make(chan struct{})
	go func() {
		_ = command.Wait()
		close(done)
	}()
	cleanup := func() {
		_ = command.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(time.Second):
			_ = command.Process.Kill()
		}
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		current, readErr := os.Readlink(fmt.Sprintf("/proc/%d/ns/net", command.Process.Pid))
		if readErr == nil && current == target {
			return command.Process.Pid, cleanup, nil
		}
		select {
		case <-ctx.Done():
			cleanup()
			return 0, nil, ctx.Err()
		case <-done:
			return 0, nil, errors.New("namespace entry process exited")
		case <-ticker.C:
		}
	}
}

func publishError(network, operation string, err error) error {
	if isPermissionError(err) {
		return &HostPrivilegeError{Network: network, Operation: operation, Err: syscall.EPERM}
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "network export failed", Fields: []diagnostic.Field{{Label: "network", Value: network}, {Label: "stage", Value: operation}}, Cause: err}
}

func exportConflict(network domain.Network, export domain.NetworkExport) error {
	return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network export conflicts with an existing host interface", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "host interface", Value: export.HostInterface}}, Hint: "inspect the existing interface before retrying"}
}

func partialExport(network domain.Network, export domain.NetworkExport) error {
	return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network export is partially configured", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "host interface", Value: export.HostInterface}, {Label: "VM interface", Value: export.NetworkInterface}}, Hint: fmt.Sprintf("run 'vm network inspect %s' to inspect its runtime state", network.Name)}
}

func isPermissionError(err error) bool {
	detail := err.Error()
	var captured interface{ DebugOutput() string }
	if errors.As(err, &captured) {
		detail += "\n" + captured.DebugOutput()
	}
	lower := strings.ToLower(detail)
	return errors.Is(err, syscall.EPERM) || strings.Contains(lower, "operation not permitted") || strings.Contains(lower, "permission denied")
}
