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
	"github.com/awrenn/vm/internal/subprocess"
)

func (m *LinuxManager) Reconcile(ctx context.Context, pair domain.NetworkPair) error {
	if pair.ExchangeState != domain.PairConfigured || pair.RemotePublicKey == "" {
		return errors.New("pair has no completed peer identity")
	}
	if m.effectiveUID() != 0 {
		return m.pairPrivilegeError(pair, "reconcile")
	}
	if pair.ProtocolVersion != 2 || len(pair.Segments) != 1 || pair.LocalNetworkID == "" {
		return errors.New("network pair must contain exactly one local network")
	}
	keyInfo, err := os.Lstat(pair.PrivateKeyPath)
	if err != nil {
		return fmt.Errorf("inspect pair private key: %w", err)
	}
	if !keyInfo.Mode().IsRegular() || keyInfo.Mode().Perm() != 0o600 {
		return errors.New("pair private key must be a regular file with mode 0600")
	}
	pair.ApplyState = domain.PairApplying
	// A responder that does not advertise an endpoint has no stable inbound
	// port contract. Let WireGuard select a free port, including for pairs
	// created before automatic responder ports were introduced.
	if pair.Role == domain.PairResponder && pair.AdvertisedEndpoint == "" {
		pair.ListenPort = 0
	}
	pair.UpdatedAt = time.Now().UTC()
	if err := m.Store.UpdateNetworkPair(pair); err != nil {
		return err
	}

	anchor, err := m.pairNamespace(ctx, pair)
	if err != nil {
		return err
	}
	pair.NamespacePID = anchor
	pair.UpdatedAt = time.Now().UTC()
	if err := m.Store.UpdateNetworkPair(pair); err != nil {
		return err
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
	pair.ApplyState = domain.PairApplied
	pair.UpdatedAt = time.Now().UTC()
	return m.Store.UpdateNetworkPair(pair)
}

// Observe reports kernel state independently from the saved exchange and apply
// state. A configured pair can therefore be absent after reboot without being
// presented as connected.
func (m *LinuxManager) ObservePair(ctx context.Context, pair domain.NetworkPair) domain.PairObservation {
	observation := domain.PairObservation{Runtime: domain.PairRuntimeAbsent, ObservedAt: time.Now().UTC()}
	if pair.ExchangeState != domain.PairConfigured {
		observation.Detail = "identity exchange is incomplete"
		return observation
	}
	if pair.ProtocolVersion != 2 || len(pair.Segments) != 1 || pair.LocalNetworkID == "" {
		observation.Runtime = domain.PairRuntimePartial
		observation.Detail = "legacy pair does not identify exactly one local network"
		return observation
	}
	alive := m.PairProcessAlive
	if alive == nil {
		alive = processAlive
	}
	owned := m.PairAnchorOwned
	if owned == nil {
		owned = ownedPairAnchor
	}
	if pair.NamespacePID < 1 || !alive(pair.NamespacePID) || !owned(pair.NamespacePID, pair.ID) {
		observation.Detail = "pair namespace is absent"
		return observation
	}
	network, err := m.Store.ResolveNetwork(pair.LocalNetworkID)
	if err != nil {
		observation.Runtime = domain.PairRuntimePartial
		observation.Detail = "local network record is unavailable"
		return observation
	}
	localPrefix, localErr := netip.ParsePrefix(pair.LocalAddress)
	remotePrefix, remoteErr := netip.ParsePrefix(pair.RemoteAddress)
	if localErr != nil || remoteErr != nil {
		observation.Runtime = domain.PairRuntimePartial
		observation.Detail = "pair-private address configuration is invalid"
		return observation
	}
	allowed := netip.PrefixFrom(remotePrefix.Addr(), remotePrefix.Addr().BitLen()).String()
	segment := pair.Segments[0]
	script := `
set -eu
iface="$1" pair_owner="$2" bridge="$3" vxlan="$4" segment_owner="$5" peer_key="$6"
local_address="$7" wg_mtu="$8" allowed="$9" vni="${10}" local_ip="${11}" remote_ip="${12}"
vxlan_port="${13}" segment_mtu="${14}"
runtime=ready
detail=
if ! ip link show dev "$iface" >/dev/null 2>&1; then
    runtime=partial
    detail=wireguard-absent
elif ! ip -details link show dev "$iface" | grep -F "alias $pair_owner" >/dev/null; then
    runtime=partial
    detail=wireguard-owner-conflict
elif ! ip -6 -o address show dev "$iface" | grep -F " $local_address " >/dev/null; then
    runtime=partial
    detail=wireguard-address-mismatch
elif ! ip -o link show dev "$iface" | grep -F "mtu $wg_mtu" >/dev/null; then
    runtime=partial
    detail=wireguard-mtu-mismatch
elif ! ip link show dev "$bridge" >/dev/null 2>&1; then
    runtime=partial
    detail=bridge-absent
elif ! ip -o link show dev "$bridge" | grep -F "mtu $segment_mtu" >/dev/null; then
    runtime=partial
    detail=bridge-mtu-mismatch
elif ! ip link show dev "$vxlan" >/dev/null 2>&1; then
    runtime=partial
    detail=vxlan-absent
elif ! ip -details link show dev "$vxlan" | grep -F "alias $segment_owner" >/dev/null; then
    runtime=partial
    detail=vxlan-owner-conflict
elif ! ip -details -o link show dev "$vxlan" | grep -F "vxlan id $vni" >/dev/null ||
     ! ip -details -o link show dev "$vxlan" | grep -F "local $local_ip" >/dev/null ||
     ! ip -details -o link show dev "$vxlan" | grep -F "remote $remote_ip" >/dev/null ||
     ! ip -details -o link show dev "$vxlan" | grep -F "dstport $vxlan_port" >/dev/null; then
    runtime=partial
    detail=vxlan-config-mismatch
elif ! ip -o link show dev "$vxlan" | grep -F "mtu $segment_mtu" >/dev/null; then
    runtime=partial
    detail=vxlan-mtu-mismatch
elif ! ip -o link show dev "$vxlan" | grep -F "master $bridge" >/dev/null; then
    runtime=partial
    detail=vxlan-detached
fi
peer="$(wg show "$iface" dump 2>/dev/null | awk -v key="$peer_key" -v allowed="$allowed" '$1 == key && $4 == allowed {print $3 "\t" $5 "\t" $6 "\t" $7; exit}')"
if [ -n "$peer" ]; then
	printf '%s\t%s\t%s\n' "$runtime" "$detail" "$peer"
elif [ "$runtime" = ready ]; then
    runtime=partial
    detail=wireguard-peer-absent
	printf '%s\t%s\t\t0\t0\t0\n' "$runtime" "$detail"
else
	printf '%s\t%s\t\t0\t0\t0\n' "$runtime" "$detail"
fi
`
	arguments := []string{"--target", strconv.Itoa(pair.NamespacePID)}
	if os.Geteuid() != 0 {
		arguments = append(arguments, "--user", "--preserve-credentials")
	}
	arguments = append(arguments, "--net", "--", "sh", "-c", script, "sh",
		pair.InterfaceName, "vm:pair:"+pair.ID, network.Bridge, pairSegmentInterface(segment.SegmentID),
		pairSegmentAlias(pair.ID, segment.SegmentID), pair.RemotePublicKey, pair.LocalAddress,
		strconv.Itoa(pair.WireGuardMTU), allowed, strconv.Itoa(segment.VNI), localPrefix.Addr().String(),
		remotePrefix.Addr().String(), strconv.Itoa(segment.Port), strconv.Itoa(segment.MTU))
	output := m.PairOutput
	if output == nil {
		output = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return subprocess.Output(ctx, subprocess.Spec{Operation: "inspect network pair runtime", Executable: name, Arguments: args})
		}
	}
	data, err := output(ctx, "nsenter", arguments...)
	if err != nil {
		observation.Runtime = domain.PairRuntimeUnknown
		observation.Detail = "pair runtime could not be inspected"
		return observation
	}
	fields := strings.Split(strings.TrimSpace(string(data)), "\t")
	if len(fields) != 6 {
		observation.Runtime = domain.PairRuntimeUnknown
		observation.Detail = "pair runtime returned an invalid observation"
		return observation
	}
	observation.Runtime = domain.PairRuntimeState(fields[0])
	switch observation.Runtime {
	case domain.PairRuntimeAbsent, domain.PairRuntimePartial, domain.PairRuntimeReady:
	default:
		observation.Runtime = domain.PairRuntimeUnknown
		observation.Detail = "pair runtime returned an invalid observation"
		return observation
	}
	observation.Detail = strings.ReplaceAll(fields[1], "-", " ")
	if fields[2] != "(none)" {
		observation.ObservedEndpoint = fields[2]
	}
	unixSeconds, handshakeErr := strconv.ParseInt(fields[3], 10, 64)
	received, receivedErr := strconv.ParseUint(fields[4], 10, 64)
	transmitted, transmittedErr := strconv.ParseUint(fields[5], 10, 64)
	if handshakeErr != nil || unixSeconds < 0 || receivedErr != nil || transmittedErr != nil {
		observation.Runtime = domain.PairRuntimeUnknown
		observation.Detail = "pair runtime returned an invalid observation"
		observation.ObservedEndpoint = ""
		return observation
	}
	if unixSeconds > 0 {
		observation.LatestHandshake = time.Unix(unixSeconds, 0).UTC()
	}
	observation.ReceivedBytes = received
	observation.TransmittedBytes = transmitted
	return observation
}

func (m *LinuxManager) pairReconcileError(pair domain.NetworkPair, cause error) error {
	hint := fmt.Sprintf("retry with `sudo vm --state-dir %q network pair reconcile %s`", m.Store.Dir(), pair.ID)
	output := cause.Error()
	var captured interface{ DebugOutput() string }
	if errors.As(cause, &captured) {
		output += "\n" + captured.DebugOutput()
	}
	listenPort := strconv.Itoa(pair.ListenPort)
	if pair.ListenPort == 0 {
		listenPort = "automatic"
	}
	fields := []diagnostic.Field{
		{Label: "pair", Value: pair.ID},
		{Label: "interface", Value: pair.InterfaceName},
		{Label: "listen port", Value: listenPort},
	}
	if strings.Contains(strings.ToLower(output), "address already in use") {
		fields = append(fields, diagnostic.Field{Label: "reason", Value: "UDP listen port is already in use"})
		hint = "remove the pair on both hosts, then create a new offer with an unused '--listen-port' and an '--advertise' endpoint routed to it"
	}
	return &diagnostic.Error{
		Code:    diagnostic.CodeUnavailable,
		Summary: "could not reconcile WireGuard pair",
		Fields:  fields,
		Hint:    hint,
		Cause:   cause,
	}
}

func (m *LinuxManager) Remove(ctx context.Context, pair domain.NetworkPair) error {
	if m.effectiveUID() != 0 {
		return m.pairPrivilegeError(pair, "remove")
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

func (m *LinuxManager) reconcilePairSegments(ctx context.Context, pair domain.NetworkPair, anchor int) error {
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

func (m *LinuxManager) removePairSegment(ctx context.Context, anchor int, pair domain.NetworkPair, segment domain.PairSegment) error {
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

func (m *LinuxManager) pairRemovalError(pair domain.NetworkPair, cause error) error {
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

func (m *LinuxManager) pairPrivilegeError(pair domain.NetworkPair, operation string) error {
	command := fmt.Sprintf("sudo vm network pair %s %s", operation, pair.ID)
	if m.Store != nil && m.Store.Dir() != "" {
		command = fmt.Sprintf("sudo vm --state-dir %q network pair %s %s", m.Store.Dir(), operation, pair.ID)
	}
	return &diagnostic.Error{
		Code: diagnostic.CodePermission, Summary: "host privileges are required to " + operation + " the network pair",
		Fields: []diagnostic.Field{{Label: "pair", Value: pair.ID}, {Label: "required capability", Value: "CAP_NET_ADMIN"}},
		Hint:   "retry with `" + command + "`",
	}
}

func (m *LinuxManager) effectiveUID() int {
	if m.EffectiveUID != nil {
		return m.EffectiveUID()
	}
	return os.Geteuid()
}

func (m *LinuxManager) pairNamespace(ctx context.Context, pair domain.NetworkPair) (int, error) {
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

func (m *LinuxManager) removePairInterface(ctx context.Context, anchor int, pair domain.NetworkPair) error {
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
