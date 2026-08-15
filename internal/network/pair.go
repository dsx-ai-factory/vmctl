package network

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
)

func (m *LinuxManager) Reconcile(ctx context.Context, pair domain.StackPair) error {
	if pair.State != domain.PairPaired || pair.RemotePublicKey == "" {
		return errors.New("pair has no completed peer identity")
	}
	if m.effectiveUID() != 0 && (m.Store == nil || pair.PrivateKeyPath == "") {
		return errors.New("network pair reconciliation requires CAP_NET_ADMIN in the host network namespace; retry with sudo")
	}
	keyInfo, err := os.Lstat(pair.PrivateKeyPath)
	if err != nil {
		return fmt.Errorf("inspect pair private key: %w", err)
	}
	if !keyInfo.Mode().IsRegular() || keyInfo.Mode().Perm() != 0o600 {
		return errors.New("pair private key must be a regular file with mode 0600")
	}
	pair.OperationState = domain.PairApplying
	// A responder that does not advertise an endpoint has no stable inbound
	// port contract. Let WireGuard select a free port, including for pairs
	// created before automatic responder ports were introduced.
	if pair.Role == domain.PairResponder && pair.AdvertisedEndpoint == "" {
		pair.ListenPort = 0
	}
	pair.UpdatedAt = time.Now().UTC()
	if err := m.Store.UpdateStackPair(pair); err != nil {
		return err
	}

	anchor, err := m.pairNamespace(ctx, pair)
	if err != nil {
		return err
	}
	pair.NamespacePID = anchor
	pair.UpdatedAt = time.Now().UTC()
	if err := m.Store.UpdateStackPair(pair); err != nil {
		return err
	}
	if m.effectiveUID() != 0 {
		return errors.New("network pair reconciliation requires CAP_NET_ADMIN in the host network namespace; retry with sudo")
	}

	remotePrefix, err := netip.ParsePrefix(pair.RemoteAddress)
	if err != nil {
		return fmt.Errorf("parse remote pair address: %w", err)
	}
	allowed := netip.PrefixFrom(remotePrefix.Addr(), remotePrefix.Addr().BitLen()).String()
	alias := "vm:pair:" + pair.ID
	script := `
set -eu
pid="$1" iface="$2" owner="$3"
if nsenter --target "$pid" --net -- ip link show dev "$iface" >/dev/null 2>&1; then
    details="$(nsenter --target "$pid" --net -- ip -details link show dev "$iface")"
    case "$details" in *"alias $owner"*) ;; *) echo "interface $iface in vm namespace is not owned by $owner" >&2; exit 1;; esac
else
    if ip link show dev "$iface" >/dev/null 2>&1; then
        details="$(ip -details link show dev "$iface")"
        case "$details" in *"alias $owner"*) ;; *) echo "host interface $iface is not owned by $owner" >&2; exit 1;; esac
    else
        ip link add dev "$iface" type wireguard
        ip link set dev "$iface" alias "$owner"
    fi
    ip link set dev "$iface" netns "$pid"
fi
nsenter --target "$pid" --net -- ip -6 address flush dev "$iface" scope global
nsenter --target "$pid" --net -- ip address add "$4" dev "$iface"
nsenter --target "$pid" --net -- ip link set dev "$iface" mtu "$5" up
if [ -n "${10}" ]; then
    nsenter --target "$pid" --net -- wg set "$iface" listen-port "$6" private-key "$7" peer "$8" allowed-ips "$9" endpoint "${10}" persistent-keepalive "${11}"
else
    nsenter --target "$pid" --net -- wg set "$iface" listen-port "$6" private-key "$7" peer "$8" allowed-ips "$9" persistent-keepalive "${11}"
fi
`
	args := []string{"-eu", "-c", script, "sh", strconv.Itoa(anchor), pair.InterfaceName, alias,
		pair.LocalAddress, strconv.Itoa(pair.WireGuardMTU), strconv.Itoa(pair.ListenPort), pair.PrivateKeyPath,
		pair.RemotePublicKey, allowed, pair.RemoteEndpoint, strconv.Itoa(pair.PersistentKeepalive)}
	if err := m.Runner.Run(ctx, "sh", args...); err != nil {
		return m.pairReconcileError(pair, err)
	}
	if err := m.reconcilePairSegments(ctx, pair, anchor); err != nil {
		return err
	}
	pair.OperationState = domain.PairReady
	pair.UpdatedAt = time.Now().UTC()
	return m.Store.UpdateStackPair(pair)
}

func (m *LinuxManager) pairReconcileError(pair domain.StackPair, cause error) error {
	hint := fmt.Sprintf("retry with `vm --state-dir %q network pair reconcile %s`", m.Store.Dir(), pair.ID)
	if strings.Contains(cause.Error(), "Address already in use") {
		hint = "recreate the pair with an unused port in the advertised endpoint"
	}
	listenPort := strconv.Itoa(pair.ListenPort)
	if pair.ListenPort == 0 {
		listenPort = "automatic"
	}
	return &diagnostic.Error{
		Code:    diagnostic.CodeUnavailable,
		Summary: "could not reconcile WireGuard pair",
		Fields: []diagnostic.Field{
			{Label: "pair", Value: pair.ID},
			{Label: "interface", Value: pair.InterfaceName},
			{Label: "listen port", Value: listenPort},
		},
		Hint:  hint,
		Cause: cause,
	}
}

func (m *LinuxManager) Remove(ctx context.Context, pair domain.StackPair) error {
	if m.effectiveUID() != 0 {
		return errors.New("network pair removal requires CAP_NET_ADMIN in the host network namespace; retry with sudo")
	}
	alias := "vm:pair:" + pair.ID
	anchor := pair.NamespacePID
	for _, segment := range pair.Segments {
		if err := m.removePairSegment(ctx, anchor, pair, segment); err != nil {
			return m.pairRemovalError(pair, err)
		}
	}
	script := `
set -eu
pid="$1" iface="$2" owner="$3"
if [ "$pid" -gt 0 ] && [ -e "/proc/$pid/ns/net" ] && nsenter --target "$pid" --net -- ip link show dev "$iface" >/dev/null 2>&1; then
    details="$(nsenter --target "$pid" --net -- ip -details link show dev "$iface")"
    case "$details" in *"alias $owner"*) ;; *) echo "refuse to remove foreign interface $iface" >&2; exit 1;; esac
    nsenter --target "$pid" --net -- ip link delete "$iface"
elif ip link show dev "$iface" >/dev/null 2>&1; then
    details="$(ip -details link show dev "$iface")"
    case "$details" in *"alias $owner"*) ;; *) echo "refuse to remove foreign host interface $iface" >&2; exit 1;; esac
    ip link delete "$iface"
fi
`
	if err := m.Runner.Run(ctx, "sh", "-eu", "-c", script, "sh", strconv.Itoa(anchor), pair.InterfaceName, alias); err != nil {
		return m.pairRemovalError(pair, fmt.Errorf("remove WireGuard interface: %w", err))
	}
	if ownedPairAnchor(anchor, pair.ID) {
		_ = syscall.Kill(anchor, syscall.SIGTERM)
	}
	return nil
}

func (m *LinuxManager) reconcilePairSegments(ctx context.Context, pair domain.StackPair, anchor int) error {
	localPrefix, err := netip.ParsePrefix(pair.LocalAddress)
	if err != nil {
		return fmt.Errorf("parse local pair address: %w", err)
	}
	remotePrefix, err := netip.ParsePrefix(pair.RemoteAddress)
	if err != nil {
		return fmt.Errorf("parse remote pair address: %w", err)
	}
	const vxlanIPv6Overhead = 70
	for _, segment := range pair.Segments {
		if segment.MTU+vxlanIPv6Overhead > pair.WireGuardMTU {
			return fmt.Errorf("network %q MTU %d exceeds WireGuard VXLAN payload limit %d", segment.NetworkName, segment.MTU, pair.WireGuardMTU-vxlanIPv6Overhead)
		}
		network, err := m.Store.ResolveNetwork(segment.NetworkName)
		if err != nil {
			return fmt.Errorf("resolve cross-node network %q: %w", segment.NetworkName, err)
		}
		if network.MTU != segment.MTU {
			return fmt.Errorf("cross-node network %q has MTU %d, pair manifest requires %d", network.Name, network.MTU, segment.MTU)
		}
		vxlan := pairSegmentInterface(segment.SegmentID)
		owner := pairSegmentAlias(pair.ID, segment.SegmentID)
		script := `
set -eu
pid="$1" bridge="$2" vxlan="$3" owner="$4" wg="$5"
if nsenter --target "$pid" --net -- ip link show dev "$vxlan" >/dev/null 2>&1; then
    details="$(nsenter --target "$pid" --net -- ip -details link show dev "$vxlan")"
    case "$details" in *"alias $owner"*) ;; *) echo "interface $vxlan in vm namespace is not owned by $owner" >&2; exit 1;; esac
else
    nsenter --target "$pid" --net -- ip link add dev "$vxlan" type vxlan id "$6" local "$7" remote "$8" dstport "$9" dev "$wg" nolearning
    nsenter --target "$pid" --net -- ip link set dev "$vxlan" alias "$owner"
fi
if ! nsenter --target "$pid" --net -- ip link show dev "$bridge" >/dev/null 2>&1; then
    nsenter --target "$pid" --net -- ip link add dev "$bridge" type bridge
fi
nsenter --target "$pid" --net -- ip link set dev "$bridge" mtu "${10}" up
nsenter --target "$pid" --net -- ip link set dev "$vxlan" mtu "${10}" master "$bridge" up
`
		args := []string{"-eu", "-c", script, "sh", strconv.Itoa(anchor), network.Bridge, vxlan, owner,
			pair.InterfaceName, strconv.Itoa(segment.VNI), localPrefix.Addr().String(), remotePrefix.Addr().String(),
			strconv.Itoa(segment.Port), strconv.Itoa(segment.MTU)}
		if err := m.Runner.Run(ctx, "sh", args...); err != nil {
			return fmt.Errorf("reconcile VXLAN segment %s: %w", segment.SegmentID, err)
		}
	}
	return nil
}

func (m *LinuxManager) removePairSegment(ctx context.Context, anchor int, pair domain.StackPair, segment domain.PairSegment) error {
	if anchor < 1 || !processAlive(anchor) {
		return nil
	}
	vxlan := pairSegmentInterface(segment.SegmentID)
	owner := pairSegmentAlias(pair.ID, segment.SegmentID)
	script := `
set -eu
pid="$1" vxlan="$2" owner="$3"
if nsenter --target "$pid" --net -- ip link show dev "$vxlan" >/dev/null 2>&1; then
    details="$(nsenter --target "$pid" --net -- ip -details link show dev "$vxlan")"
    case "$details" in *"alias $owner"*) ;; *) echo "refuse to remove foreign interface $vxlan" >&2; exit 1;; esac
    nsenter --target "$pid" --net -- ip link delete "$vxlan"
fi
`
	if err := m.Runner.Run(ctx, "sh", "-eu", "-c", script, "sh", strconv.Itoa(anchor), vxlan, owner); err != nil {
		return fmt.Errorf("remove VXLAN segment %s: %w", segment.SegmentID, err)
	}
	return nil
}

func pairSegmentInterface(segmentID string) string {
	return "vmx" + strings.ReplaceAll(segmentID, "-", "")[:11]
}

func pairSegmentAlias(pairID, segmentID string) string {
	return "vm:segment:" + pairID + ":" + segmentID
}

func (m *LinuxManager) pairRemovalError(pair domain.StackPair, cause error) error {
	return &diagnostic.Error{
		Code:    diagnostic.CodeUnavailable,
		Summary: "could not remove network pair runtime",
		Fields: []diagnostic.Field{
			{Label: "pair", Value: pair.ID},
			{Label: "interface", Value: pair.InterfaceName},
		},
		Hint:  fmt.Sprintf("run `vm --state-dir %q network pair inspect %s` and retry removal", m.Store.Dir(), pair.ID),
		Cause: cause,
	}
}

func (m *LinuxManager) effectiveUID() int {
	if m.EffectiveUID != nil {
		return m.EffectiveUID()
	}
	return os.Geteuid()
}

func (m *LinuxManager) pairNamespace(ctx context.Context, pair domain.StackPair) (int, error) {
	namespace, ok := m.exportNamespace()
	if pair.NamespacePID > 0 && processAlive(pair.NamespacePID) && ownedPairAnchor(pair.NamespacePID, pair.ID) {
		if !ok {
			return pair.NamespacePID, nil
		}
		current, currentErr := os.Readlink(fmt.Sprintf("/proc/%d/ns/net", pair.NamespacePID))
		desired, desiredErr := os.Readlink(namespace.Network)
		if currentErr == nil && desiredErr == nil && current == desired {
			return pair.NamespacePID, nil
		}
		if err := m.removePairInterface(ctx, pair.NamespacePID, pair); err != nil {
			return 0, err
		}
		_ = syscall.Kill(pair.NamespacePID, syscall.SIGTERM)
	}
	if !ok {
		start := m.StartPairNamespace
		if start == nil {
			start = startPairNamespace
		}
		anchor, err := start(ctx, pair.ID)
		if err != nil {
			return 0, fmt.Errorf("start pair-owned vm network namespace: %w", err)
		}
		return anchor, nil
	}
	enter := m.EnterPairNamespace
	if enter == nil {
		enter = enterPairNamespace
	}
	anchor, err := enter(ctx, namespace, pair.ID)
	if err != nil {
		if isPermissionError(err) {
			return 0, errors.New("entering the vm network namespace requires CAP_SYS_ADMIN; retry with sudo")
		}
		return 0, fmt.Errorf("retain vm network namespace for pair: %w", err)
	}
	select {
	case <-ctx.Done():
		_ = syscall.Kill(anchor, syscall.SIGTERM)
		return 0, ctx.Err()
	default:
	}
	return anchor, nil
}

func startPairNamespace(ctx context.Context, pairID string) (int, error) {
	hostNamespace, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		return 0, fmt.Errorf("inspect host network namespace: %w", err)
	}
	marker := "vm-pair-" + pairID
	command := exec.Command("unshare", "--user", "--map-root-user", "--net", "--",
		"sh", "-c", `while :; do sleep 3600; done`, marker)
	if os.Geteuid() == 0 {
		uid, uidErr := strconv.Atoi(os.Getenv("SUDO_UID"))
		gid, gidErr := strconv.Atoi(os.Getenv("SUDO_GID"))
		if uidErr == nil && gidErr == nil && uid > 0 && gid >= 0 {
			command.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}}
		}
	}
	return startNamespaceProcess(ctx, command, func(targetNamespace string) bool {
		return targetNamespace != hostNamespace
	})
}

func (m *LinuxManager) removePairInterface(ctx context.Context, anchor int, pair domain.StackPair) error {
	script := `
set -eu
pid="$1" iface="$2" owner="$3"
if nsenter --target "$pid" --net -- ip link show dev "$iface" >/dev/null 2>&1; then
    details="$(nsenter --target "$pid" --net -- ip -details link show dev "$iface")"
    case "$details" in *"alias $owner"*) ;; *) echo "refuse to remove foreign interface $iface" >&2; exit 1;; esac
    nsenter --target "$pid" --net -- ip link delete "$iface"
fi
`
	if err := m.Runner.Run(ctx, "sh", "-eu", "-c", script, "sh", strconv.Itoa(anchor), pair.InterfaceName, "vm:pair:"+pair.ID); err != nil {
		return fmt.Errorf("remove stale WireGuard pair %s: %w", pair.ID, err)
	}
	return nil
}

func enterPairNamespace(ctx context.Context, namespace ExportNamespace, pairID string) (int, error) {
	target, err := os.Readlink(namespace.Network)
	if err != nil {
		return 0, fmt.Errorf("inspect retained network namespace: %w", err)
	}
	marker := "vm-pair-" + pairID
	args := make([]string, 0, 7)
	if os.Geteuid() != 0 && namespace.User != "" {
		args = append(args, "--user="+namespace.User, "--preserve-credentials")
	}
	args = append(args, "--net="+namespace.Network, "--", "sh", "-c", `while :; do sleep 3600; done`, marker)
	command := exec.Command("nsenter", args...)
	if err := command.Start(); err != nil {
		return 0, err
	}
	go func() { _ = command.Wait() }()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		current, readErr := os.Readlink(fmt.Sprintf("/proc/%d/ns/net", command.Process.Pid))
		if readErr == nil && current == target {
			return command.Process.Pid, nil
		}
		if !processAlive(command.Process.Pid) {
			return 0, errors.New("pair namespace anchor exited")
		}
		select {
		case <-ctx.Done():
			_ = command.Process.Kill()
			return 0, ctx.Err()
		case <-ticker.C:
		}
	}
}

func ownedPairAnchor(pid int, pairID string) bool {
	if pid < 1 {
		return false
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return false
	}
	command := strings.ReplaceAll(string(data), "\x00", " ")
	return strings.Contains(command, "vm-pair-"+pairID) && strings.Contains(command, "sleep")
}
