#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
slice_dir=$(cd -- "$test_dir/../../hbn-fidelity" && pwd)
repo_root=$(cd -- "$slice_dir/../../.." && pwd)
fixture=$(mktemp -d /tmp/nico-hbn-workflow-test.XXXXXXXX)
trap 'rm -r -- "$fixture"' EXIT

bash -n "$slice_dir/run.sh" "$slice_dir/lifecycle.sh" "$slice_dir/guest.sh" "$slice_dir/verify.sh" "$slice_dir/observations.sh" \
  "$slice_dir/fabric-ports.sh" "$slice_dir/fabric-verify.sh"
source "$slice_dir/observations.sh"
nvue_link_is up <<< '{"link":{"state":{"up":{}}}}'
nvue_link_is down <<< '{"link":{"state":{"down":{}}}}'
if nvue_link_is up <<< '{"link":{"state":{"down":{}}}}'; then
  echo 'native down state was treated as up' >&2
  exit 1
fi
if nvue_link_is up <<< '{"link":{"mtu":9000}}'; then
  echo 'missing operational state was treated as up' >&2
  exit 1
fi
summary='{"ipv4Unicast":{"peers":{"dpu1":{"state":"Established"},"dpu2":{"state":"Established"},"dpu3":{"state":"Idle"}}},"l2VpnEvpn":{"peers":{"dpu1":{"state":"Established"},"dpu2":{"state":"Established"},"dpu3":{"state":"Idle"}}}}'
fabric_two_peers_established <<< "$summary"
if jq '.l2VpnEvpn.peers.dpu2.state="Idle"' <<< "$summary" | fabric_two_peers_established; then
  echo 'ToR accepted missing EVPN peering' >&2; exit 1
fi
if fabric_two_peers_established <<< '{}'; then
  echo 'ToR accepted absent BGP state' >&2; exit 1
fi
fabric_vtep_route_present 192.0.2.101 <<< '[{"dst":"192.0.2.101","protocol":"bgp"}]'
fabric_vtep_route_present 192.0.2.101 <<< '[{"dst":"192.0.2.101/32","protocol":"bgp"}]'
if fabric_vtep_route_present 192.0.2.101 <<< '[{"dst":"192.0.2.101/32","protocol":"static"}]'; then
  echo 'ToR accepted a static VTEP route' >&2; exit 1
fi
fabric_transit_only <<< '[{"ifname":"dpu1","linkinfo":{"info_kind":"virtio"}}]'
if fabric_transit_only <<< '[{"linkinfo":{"info_kind":"vxlan"}}]'; then
  echo 'ToR accepted tenant VXLAN termination' >&2; exit 1
fi
http_endpoint_is remote-a <<< 'remote-a'
if http_endpoint_is remote-a <<< 'remote-b'; then
  echo 'HTTP response from the other VPC was accepted' >&2; exit 1
fi
if http_endpoint_is remote-a <<< ''; then
  echo 'empty HTTP response was accepted' >&2; exit 1
fi
for side in left right; do
  jq --arg side "$side" -f "$slice_dir/config.jq" "$slice_dir/topology.json" > "$fixture/$side.json"
  jq -e '.[0].set | .vrf.vpc_100.evpn.vni["100001"] == {} and
    .vrf.vpc_200.evpn.vni["100002"] == {} and
    .vrf.default.router.bgp.neighbor.p0_if.type == "unnumbered" and
    .interface.pf0hpf_if.ip.address == .interface.pf1hpf_if.ip.address and
    .interface.pf0hpf_if.ip.vrf != .interface.pf1hpf_if.ip.vrf' "$fixture/$side.json" >/dev/null
done
# Regression for the first cold-boot failure: do not start guest work before
# the installed vm readiness probe completes; never select TCG implicitly.
grep -Fqx '    wait_ready: true' "$slice_dir/vm.yaml"
grep -Fqx '    ready_timeout: 5m' "$slice_dir/vm.yaml"
grep -Fqx '    accelerator: kvm' "$slice_dir/vm.yaml"

export slice_dir repo_root
export HBN_IP_BINARY=/usr/bin/true
export TMPDIR=$fixture
for topology in direct tor; do
  export HBN_FIDELITY_TOPOLOGY=$topology
  modes=(success up-failure transfer-failure guest-failure cleanup-failure collision network-collision invalid-list)
  if [[ $topology == tor ]]; then
    modes+=(tor-collision spare-network-collision fabric-failure)
  fi
  for mode in "${modes[@]}"; do
    export HBN_TEST_MODE=$mode HBN_TEST_CALLS=$fixture/$topology-$mode.calls
    result=0
    bash "$test_dir/lifecycle-fixture.sh" > "$fixture/$topology-$mode.log" 2>&1 || result=$?
    case $mode in
      success) [[ $result == 0 ]] ;;
      up-failure) [[ $result == 17 ]] ;;
      transfer-failure) [[ $result == 31 ]] ;;
      guest-failure) [[ $result == 23 ]] ;;
      fabric-failure) [[ $result == 37 ]] ;;
      *) [[ $result != 0 ]] ;;
    esac
    if [[ $mode == *collision || $mode == invalid-list ]]; then
      if grep -q '^down ' "$HBN_TEST_CALLS"; then
        echo "cleanup acquired ownership of an existing/unknown VM" >&2
        exit 1
      fi
    else
      [[ $(grep -c '^down ' "$HBN_TEST_CALLS") == 1 ]]
    fi
    if [[ $mode == cleanup-failure ]]; then
      grep -Fq 'cleanup failed; retry: vm stack -f ' "$fixture/$topology-$mode.log"
    fi
    if [[ $mode == success ]]; then
      grep -Fq 'Removed disposable stack resources:' "$fixture/$topology-$mode.log"
    fi
    if [[ $topology == tor && $mode == success ]]; then
      grep -Fqx 'fabric-verify' "$HBN_TEST_CALLS"
    elif [[ $topology == direct ]] && grep -q '^fabric-verify' "$HBN_TEST_CALLS"; then
      echo 'direct topology invoked the ToR verifier' >&2; exit 1
    fi
  done
done
(cd "$repo_root" && go test -buildvcs=false \
  ./examples/nico-local-dpf/src/hbn-ip \
  ./examples/nico-local-dpf/src/mlnx-sf \
  ./examples/nico-local-dpf/src/internal/hardwarestate)
echo 'HBN fidelity configuration, discovery, and lifecycle regressions passed.'
