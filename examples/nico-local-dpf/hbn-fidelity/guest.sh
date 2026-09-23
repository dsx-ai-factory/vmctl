#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ ${HBN_FIDELITY_DISPOSABLE:-} == 1 && $EUID == 0 ]] || {
  echo 'Only run this payload through hbn-fidelity/run.sh in its disposable VM.' >&2
  exit 1
}
payload=/opt/nico-hbn-fidelity
[[ -x $payload/ip && -f $payload/topology.json ]]
cd "$payload"
diagnostic_command() {
  if ! "$@"; then
    echo 'warning: an HBN failure-diagnostic command also failed' >&2
  fi
}
guest_exit() {
  local result=$?
  trap - EXIT
  if [[ $result != 0 ]]; then
    for side in left right; do
      if podman container exists "hbn-$side"; then
        printf 'Failure diagnostics: hbn-%s\n' "$side" >&2
        diagnostic_command podman exec "hbn-$side" /usr/sbin/ip -d -j address show dev p0_if
        diagnostic_command podman exec "hbn-$side" ip -d -j address show dev p0_if
        diagnostic_command podman exec "hbn-$side" sh -c \
          'tail -n 40 /var/log/hbn/supervisor/nvued_stderr.log; tail -n 40 /var/log/hbn/nvued.log'
      fi
    done
  fi
  exit "$result"
}
trap guest_exit EXIT
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y --no-install-recommends podman jq iproute2 curl iputils-ping apparmor kmod python3
for module in vrf vxlan ip_tables iptable_filter iptable_mangle ip6_tables \
  ip6table_filter ip6table_mangle ebtables ebtable_filter ebtable_nat; do
  modprobe "$module"
done
# Ubuntu's guest profiles deny crun's signals to FRR. This is a disposable-VM
# accommodation, NOT a host prerequisite or a production security policy.
if [[ -r /sys/kernel/security/apparmor/profiles ]]; then
  for daemon in bgpd staticd bfdd; do
    if grep -q "^$daemon " /sys/kernel/security/apparmor/profiles; then
      apparmor_parser -R "/etc/apparmor.d/$daemon"
      printf 'Guest-only AppArmor accommodation: unloaded %s\n' "$daemon"
    fi
  done
fi

# 3.4.0-doca3.4.0, pinned to the image used in the investigation.
image=nvcr.io/nvidia/doca/doca_hbn@sha256:9c2008c9ad1ad776fd1263072a78bd3dedaee2b9f315b99071d3e1495f7b1b4f
podman pull "$image"
declare -A pid
for side in left right; do
  directory=$payload/$side
  install -d -m 0755 "$directory"
  jq --arg side "$side" '[.[$side].ports[] | {
    key:("pci/0000:03:00.0/" + ((229376 + .sfnum)|tostring)),
    netdev:("sf" + (.sfnum|tostring)),
    aux_dev:("mlx5_core.sf." + (.sfnum|tostring)),
    device:"0000:03:00.0", sfnum:.sfnum, trusted:true
  }]' topology.json > "$directory/sfs.json"
  jq --arg side "$side" -f config.jq topology.json > "$directory/config.json"
  podman run -d --name "hbn-$side" --privileged --network none \
    --volume "$payload/ip:/usr/local/sbin/ip:ro" \
    --volume "$directory:/var/lib/nico-local/hardware:ro" "$image"
  pid[$side]=$(podman inspect --format '{{.State.Pid}}' "hbn-$side")
done

# Give each endpoint its inventory identity before CNI-style moves/renames.
# The fabric pair spans both modeled DPUs; tag its ends inside their separate
# namespaces to avoid duplicate alternative names in the temporary namespace.
sf_identity() {
  local digest
  digest=$(printf '%s' "pci/0000:03:00.0/$((229376 + $1))" | sha256sum)
  printf 'nico-sf-%s' "${digest%% *}"
}
if [[ ${HBN_FIDELITY_TOPOLOGY:-direct} == tor ]]; then
  source "$payload/fabric-ports.sh"
  fabric_ports
else
  ip link add sf-left type veth peer name sf-right
fi
for side in left right; do
  # Install after moving: both routers independently use SF 100, so their
  # alternative names must not collide in the temporary parent namespace.
  ip link set "sf-$side" netns "${pid[$side]}"
  nsenter -t "${pid[$side]}" -n ip link property add dev "sf-$side" altname "$(sf_identity 100)"
  nsenter -t "${pid[$side]}" -n ip link set "sf-$side" name p0_if
  nsenter -t "${pid[$side]}" -n ip link set p0_if up
  bindings=$(jq -r --arg side "$side" '.[$side].ports[] | select(.endpoint) |
    [.name,.sfnum,.endpoint,.peer,(.address|split("/")[0])] | @tsv' topology.json)
  while IFS=$'\t' read -r port number endpoint address gateway; do
    ip netns add "$endpoint"
    ip link add "sf$number" type veth peer name tenant-peer
    ip link property add dev "sf$number" altname "$(sf_identity "$number")"
    ip link set "sf$number" netns "${pid[$side]}"
    nsenter -t "${pid[$side]}" -n ip link set "sf$number" name "$port"
    ip link set tenant-peer netns "$endpoint"
    ip -n "$endpoint" link set tenant-peer name eth0
    ip -n "$endpoint" link set lo up
    ip -n "$endpoint" link set eth0 up
    ip -n "$endpoint" address add "$address" dev eth0
    ip -n "$endpoint" route add default via "$gateway"
  done <<< "$bindings"
done

# The real supervisor, nvued, ifupdown2 and FRR remain in charge. Explicitly
# stop the offload wrapper: a waiting nl2doca wrapper is not healthy hardware.
for side in left right; do
  ready=false
  for attempt in {1..90}; do
    if podman exec "hbn-$side" curl -fsS --max-time 3 --unix-socket /run/nvue/nvue.sock \
      http://localhost/nvue_v1/system > "$payload/$side/system.json" 2> "$payload/$side/ready.log"; then
      ready=true
      break
    fi
    sleep 1
  done
  if [[ $ready != true ]]; then
    cat "$payload/$side/ready.log" >&2
    podman logs --tail 80 "hbn-$side" >&2
    echo "NVUE did not start in hbn-$side" >&2
    exit 1
  fi
  podman exec "hbn-$side" supervisorctl stop nl2doca
  podman exec "hbn-$side" ip -d -j address show dev p0_if
  podman cp "$payload/$side/config.json" "hbn-$side:/tmp/config.json"
  podman exec "hbn-$side" nv config patch /tmp/config.json
  podman exec "hbn-$side" nv config apply --assume-yes 2>&1 | tee "$payload/$side/apply.log"
done
bash "$payload/verify.sh"
