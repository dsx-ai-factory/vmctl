#!/usr/bin/env bash
set -euo pipefail

for command in aa-exec unshare nsenter ip ping qemu-system-x86_64; do
    if ! command -v "$command" >/dev/null; then
        echo "missing prototype dependency: $command" >&2
        exit 1
    fi
done

# Ubuntu 24.04+ mediates unprivileged user namespaces by executable. The
# packaged Podman profile is used only to exercise the kernel design without
# installing a vm-specific profile. Production code must use its own profile.
apparmor_profile="${VM_USERNS_PROFILE:-podman}"
prototype_dir="$(mktemp -d /tmp/vm-rootless-network.XXXXXX)"
chmod 700 "$prototype_dir"

cleanup() {
    find "$prototype_dir" -mindepth 1 -maxdepth 1 -delete 2>/dev/null || true
    rmdir "$prototype_dir" 2>/dev/null || true
}
trap cleanup EXIT INT TERM

aa-exec -p "$apparmor_profile" -- \
    unshare --user --map-root-user --net \
    bash -euo pipefail -c '
        prototype_dir=$1
        qemu_pid=""
        node_a_pid=""
        node_b_pid=""

        cleanup_namespace() {
            if [[ "$qemu_pid" =~ ^[0-9]+$ ]]; then
                kill "$qemu_pid" 2>/dev/null || true
            fi
            if [[ "$node_a_pid" =~ ^[0-9]+$ ]]; then
                kill "$node_a_pid" 2>/dev/null || true
            fi
            if [[ "$node_b_pid" =~ ^[0-9]+$ ]]; then
                kill "$node_b_pid" 2>/dev/null || true
            fi
        }
        trap cleanup_namespace EXIT INT TERM

        ip link add vmbr0 type bridge
        ip link set vmbr0 mtu 1500 up

        # Give each test endpoint its own child network namespace. The veth
        # host ends and QEMU TAP are all ordinary ports on the same bridge.
        unshare --net sleep 300 &
        node_a_pid=$!
        unshare --net sleep 300 &
        node_b_pid=$!

        ip link add vmva0 type veth peer name vmva1
        ip link add vmvb0 type veth peer name vmvb1
        ip link set vmva0 master vmbr0 up
        ip link set vmvb0 master vmbr0 up
        ip link set vmva1 netns "$node_a_pid"
        ip link set vmvb1 netns "$node_b_pid"

        nsenter -t "$node_a_pid" -n ip link set lo up
        nsenter -t "$node_a_pid" -n ip link set vmva1 up
        nsenter -t "$node_a_pid" -n ip address add 10.77.0.101/24 dev vmva1
        nsenter -t "$node_b_pid" -n ip link set lo up
        nsenter -t "$node_b_pid" -n ip link set vmvb1 up
        nsenter -t "$node_b_pid" -n ip address add 10.77.0.102/24 dev vmvb1

        nsenter -t "$node_a_pid" -n ping -c 3 -W 2 10.77.0.102

        ip tuntap add dev vmtap0 mode tap
        ip link set vmtap0 mtu 1500 master vmbr0 up
        qemu-system-x86_64 \
            -name vm-rootless-network-prototype \
            -machine q35,accel=kvm \
            -cpu host \
            -m 128 \
            -display none \
            -nodefaults \
            -S \
            -daemonize \
            -pidfile "$prototype_dir/qemu.pid" \
            -qmp "unix:$prototype_dir/qmp.sock,server=on,wait=off" \
            -netdev tap,id=l2,ifname=vmtap0,script=no,downscript=no \
            -device virtio-net-pci,netdev=l2
        qemu_pid="$(cat "$prototype_dir/qemu.pid")"
        kill -0 "$qemu_pid"

        printf "qemu_pid=%s\n" "$qemu_pid"
        printf "user_namespace=%s\n" "$(readlink "/proc/$qemu_pid/ns/user")"
        printf "network_namespace=%s\n" "$(readlink "/proc/$qemu_pid/ns/net")"
        ip -brief link show vmbr0
        ip -brief link show vmtap0
    ' bash "$prototype_dir"

echo "ROOTLESS_NETWORK_PROTOTYPE=PASS"
