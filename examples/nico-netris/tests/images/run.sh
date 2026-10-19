#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
directory=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
stack_file=${1:-"$directory/vm.yaml"}
cleanup() { vm stack -f "$stack_file" down --force --volumes; }
client=$(readlink -f "$(command -v vm)")
pid=$(systemctl --user show vm-daemon.service -p MainPID --value)
[[ $pid != 0 && $(readlink -f "/proc/$pid/exe") == "$client" ]] || {
  echo 'The installed vm client must match the running user daemon.' >&2; exit 1;
}
cmp --silent "$client" "/proc/$pid/exe"
vm stack validate -f "$stack_file"
existing=$(vm stack -f "$stack_file" ps)
if [[ $(printf '%s\n' "$existing" | wc -l) -gt 1 ]]; then
  echo 'Refusing to adopt or remove existing NFS smoke-test VMs.' >&2
  exit 1
fi
trap cleanup EXIT
trap 'exit 143' TERM
trap 'exit 130' INT
vm stack up -f "$stack_file"
vm shell nico-netris-smoke-storage -- sudo bash -se <<'GUEST'
test "$(systemctl is-enabled nfs-server.service)" = masked
test "$(sysctl -n net.ipv4.ip_forward)" = 0
iface=$(for p in /sys/class/net/*; do if [ "$(cat "$p/address")" = 52:54:00:6e:fa:01 ]; then basename "$p"; fi; done)
test -n "$iface"
ip address add 172.30.219.1/24 dev "$iface"
ip link set "$iface" up
# This stack owns exactly one new, disposable block volume. Never format a
# device unless it has the expected stable virtio identity and no signature.
shopt -s nullglob
devices=(/dev/disk/by-id/virtio-*)
test "${#devices[@]}" = 1
device=${devices[0]}
test -b "$device"
test -z "$(wipefs -n --noheadings "$device")"
mkfs.ext4 -q "$device"
uuid=$(blkid -s UUID -o value "$device")
if vm-nfs-configure --uuid "$uuid" --address 172.30.219.1 --client 0.0.0.0/33; then
  echo 'invalid client CIDR unexpectedly accepted' >&2; exit 1
fi
vm-nfs-configure --uuid "$uuid" --address 172.30.219.1 --client 172.30.219.2/32
vm-nfs-configure --uuid "$uuid" --address 172.30.219.1 --client 172.30.219.2/32
chown vm:vm /srv/nfs/vpc
chmod 0755 /srv/nfs/vpc
test "$(findmnt -n -M /srv/nfs/vpc -o UUID)" = "$uuid"
cat /proc/fs/nfsd/versions
GUEST
vm shell nico-netris-smoke-client -- sudo bash -se <<'GUEST'
iface=$(for p in /sys/class/net/*; do if [ "$(cat "$p/address")" = 52:54:00:6e:fa:02 ]; then basename "$p"; fi; done)
test -n "$iface"
ip address add 172.30.219.2/24 dev "$iface"
ip link set "$iface" up
ping -c 3 -W 5 -M do -s 1472 172.30.219.1
mkdir -p /mnt/nfs-smoke
timeout 30 mount -t nfs -o vers=4,proto=tcp 172.30.219.1:/srv/nfs/vpc /mnt/nfs-smoke
if touch /mnt/nfs-smoke/root-must-not-write; then
  echo 'root squash was not enforced' >&2; exit 1
fi
runuser -u vm -- sh -c 'printf "nico-netris persistent NFS\n" > /mnt/nfs-smoke/probe'
sync
sha256sum /mnt/nfs-smoke/probe
umount /mnt/nfs-smoke
GUEST
vm stop nico-netris-smoke-storage
# stack up honors wait_ready for the restarted guest before returning.
vm stack up -f "$stack_file"
vm shell nico-netris-smoke-storage -- sudo bash -se <<'GUEST'
iface=$(for p in /sys/class/net/*; do if [ "$(cat "$p/address")" = 52:54:00:6e:fa:01 ]; then basename "$p"; fi; done)
ip address add 172.30.219.1/24 dev "$iface"
ip link set "$iface" up
systemctl restart nfs-server.service
test "$(cat /srv/nfs/vpc/probe)" = 'nico-netris persistent NFS'
systemctl stop srv-nfs-vpc.mount
if systemctl is-active --quiet nfs-server.service; then
  echo 'NFS remained active without the data mount' >&2; exit 1
fi
systemctl start srv-nfs-vpc.mount nfs-server.service
GUEST
vm shell nico-netris-smoke-client -- sudo bash -se <<'GUEST'
timeout 30 mount -t nfs -o vers=4,proto=tcp 172.30.219.1:/srv/nfs/vpc /mnt/nfs-smoke
test "$(cat /mnt/nfs-smoke/probe)" = 'nico-netris persistent NFS'
umount /mnt/nfs-smoke
GUEST
echo 'Image smoke checks passed: NFSv4, root squash, idempotent configuration, persistent data, and mount dependency.'
