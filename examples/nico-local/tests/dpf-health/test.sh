#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
source "$example_dir/dpu/build/wait-dpf-health.sh"
NICO_LOCAL_HOST_COUNT=2
host_numbers="1 2"
expected='["MT020000010003","MT020000020003"]'
namespace=dpf-operator-system
NICO_LOCAL_OVS_CNI_IMAGE=registry/ovs@sha256:validated
NICO_LOCAL_DPF_STABLE_SECONDS=3
wait_seconds=8

dpus=$(jq -n '{items:[range(1;3) | {
  metadata:{name:("dpu-"+tostring),generation:2},
  spec:{dpuDeviceName:("device-"+tostring)},
  status:{phase:"Ready",observedGeneration:2,operationalConditions:[
    {type:"OperationalReady",status:"True"},
    {type:"NodeProblemsReady",status:"True"}]}
}]}')
nodes=$(jq -n '{items:[range(1;3) | {
  metadata:{name:("dpu-"+tostring)},
  status:{nodeInfo:{bootID:("boot-"+tostring)},conditions:[{type:"Ready",status:"True"}]}
}]}')
daemonsets=$(jq -n --arg image "$NICO_LOCAL_OVS_CNI_IMAGE" '{items:[{
  metadata:{name:"ovs-cni",generation:1},
  spec:{template:{spec:{containers:[{name:"marker",image:$image}]}}},
  status:{observedGeneration:1,desiredNumberScheduled:2,updatedNumberScheduled:2,
    numberReady:2,numberAvailable:2,numberUnavailable:0,numberMisscheduled:0}
}]}')
devices=$(jq -n '{items:[range(1;3) | {
  metadata:{name:("device-"+tostring)},spec:{serialNumber:("MT0200000"+tostring+"0003")}
}]}')
check() {
  printf '%s\n' "$1" "$2" "$3" "${4:-$devices}" |
    jq -se --arg image "$NICO_LOCAL_OVS_CNI_IMAGE" --argjson expected "$expected" -f "$example_dir/dpu/build/health-ready.jq" >/dev/null
}
check "$dpus" "$nodes" "$daemonsets"
# Readiness follows each workload's desired state, not a lab pod count.
check "$dpus" "$nodes" "$(jq '.items += [.items[0] | .metadata.name = "ovs-extra"]' <<<"$daemonsets")"
# A missing expected member cannot pass just because the remaining members are healthy.
if check "$(jq '.items |= .[:1]' <<<"$dpus")" "$(jq '.items |= .[:1]' <<<"$nodes")" "$daemonsets"; then
  echo 'accepted incomplete topology membership' >&2; exit 1
fi
# The same gate follows a different declared topology without changing pod counts.
expected='["MT020000010003"]' check "$(jq '.items |= .[:1]' <<<"$dpus")" \
  "$(jq '.items |= .[:1]' <<<"$nodes")" "$daemonsets"
for mutation in '.items |= .[:1]' '.items[0].metadata.deletionTimestamp = "now"' '.items[0].spec.serialNumber = "wrong"' '.items += [.items[0]]'; do
  if check "$dpus" "$nodes" "$daemonsets" "$(jq "$mutation" <<<"$devices")"; then
    echo "accepted invalid DPUDevice membership: $mutation" >&2; exit 1
  fi
done
for mutation in \
  '.items = []' \
  '.items[0].metadata.deletionTimestamp = "now"' \
  '.items[0].spec.dpuDeviceName = "wrong"' \
  '.items[0].status.phase = "Rebooting"' \
  '.items[0].status.observedGeneration = 1' \
  '.items[0].status.operationalConditions = []' \
  '.items[0].status.operationalConditions[0].status = "False"' \
  '.items[0].status.operationalConditions[1].status = "False"'; do
  if check "$(jq "$mutation" <<<"$dpus")" "$nodes" "$daemonsets"; then
    echo "accepted unhealthy DPF state: $mutation" >&2; exit 1
  fi
done
for mutation in \
  '.items[0].metadata.name = "wrong"' \
  '.items[0].status.conditions[0].status = "Unknown"' \
  '.items[0].status.conditions = []' \
  '.items[0].status.nodeInfo.bootID = ""' \
  '.items[0].metadata.deletionTimestamp = "now"'; do
  if check "$dpus" "$(jq "$mutation" <<<"$nodes")" "$daemonsets"; then
    echo "accepted unhealthy node: $mutation" >&2; exit 1
  fi
done
for mutation in \
  '.items = []' \
  '.items[0].metadata.deletionTimestamp = "now"' \
  '.items[0].status.observedGeneration = 0' \
  '.items[0].status.desiredNumberScheduled = 0' \
  '.items[0].status.updatedNumberScheduled = 1' \
  '.items[0].status.numberReady = 1' \
  '.items[0].status.numberAvailable = 1' \
  '.items[0].status.numberMisscheduled = 1' \
  '.items[0].spec.template.spec.containers[0].image = "registry/ovs:wrong"'; do
  if check "$dpus" "$nodes" "$(jq "$mutation" <<<"$daemonsets")"; then
    echo "accepted unhealthy OVS rollout: $mutation" >&2; exit 1
  fi
done

fixture=$(mktemp -d /tmp/nico-dpf-health.XXXXXXXX)
trap 'rm -rf "$fixture"' EXIT
date() { printf '%s\n' "$tick"; }
sleep() { tick=$((tick + 1)); }
host_kube() {
  if [[ $1 == get && $2 == dpudevices ]]; then printf '%s\n' "$devices"; return; fi
  [[ $1 == get && $2 == dpus ]] || return 2
  if [[ $scenario == missing && $tick == 2 ]]; then
    jq '.items |= .[:1]' <<<"$dpus"
  elif [[ $scenario == unhealthy ]]; then
    jq '.items[0].status.operationalConditions[1].status = "False"' <<<"$dpus"
  else printf '%s\n' "$dpus"; fi
}
dpu_kube() {
  printf '%s\n' "$*" >>"$fixture/calls"
  case "$1 $2" in
    'get nodes')
      if [[ $scenario == recover && $tick == 2 ]]; then
        jq '.items[0].status.conditions[0].status = "False"' <<<"$nodes"
      elif [[ $scenario == reboot && $tick -ge 1 ]]; then
        jq '.items[0].status.nodeInfo.bootID = "new-boot"' <<<"$nodes"
      else printf '%s\n' "$nodes"; fi;;
    'get daemonsets')
      if [[ $scenario == timeout || ( $scenario == recover && $tick == 0 ) ]]; then
        jq '.items[0].status.numberReady = 0' <<<"$daemonsets"
      elif [[ $scenario == transport && $tick -lt 2 ]]; then
        echo 'fixture: API unavailable' >&2; return 1
      elif [[ $scenario == wrong-image ]]; then
        jq '.items[0].spec.template.spec.containers[0].image = "wrong"' <<<"$daemonsets"
      else printf '%s\n' "$daemonsets"; fi;;
    'get pods')
      jq -n --arg image "$NICO_LOCAL_OVS_CNI_IMAGE" '{items:[{
        metadata:{name:"ovs-pod",ownerReferences:[{kind:"DaemonSet",name:"ovs-cni"}]},
        spec:{initContainers:[{name:"install",image:$image}],containers:[{name:"marker",image:$image}]}}]}';;
    'get events'|'describe pod/ovs-pod') echo 'fixture diagnostics';;
    'logs ovs-pod')
      [[ " $* " == *' -c marker '* ]] || {
        echo 'fixture: missing init logs must not suppress marker diagnostics' >&2; return 2;
      }
      echo 'fixture marker diagnostics';;
    *) echo "unexpected diagnostic request: $*" >&2; return 2;;
  esac
}
for scenario in recover reboot transport missing; do
  tick=0
  wait_for_dpf_health
  case $scenario in recover|missing) expected_tick=6;; reboot) expected_tick=4;; transport) expected_tick=5;; esac
  [[ $tick == "$expected_tick" ]] || {
    echo "incorrect stabilization window for $scenario: $tick != $expected_tick" >&2; exit 1;
  }
done
for scenario in timeout unhealthy wrong-image; do
  tick=0
  if wait_for_dpf_health >"$fixture/$scenario.log" 2>&1; then
    echo "accepted persistent failure: $scenario" >&2; exit 1
  fi
  [[ $tick == "$wait_seconds" ]]
  grep -Fq 'DPF health did not stabilize before the deadline' "$fixture/$scenario.log"
  grep -Fq 'fixture diagnostics' "$fixture/$scenario.log"
  grep -Fq 'fixture marker diagnostics' "$fixture/$scenario.log"
done
grep -Fq 'describe pod/ovs-pod' "$fixture/calls"
grep -Fq 'logs ovs-pod' "$fixture/calls"
grep -Fq -- '--previous' "$fixture/calls"
for invalid in 0 -1 invalid; do
  if NICO_LOCAL_DPF_STABLE_SECONDS=$invalid wait_for_dpf_health >"$fixture/invalid.log" 2>&1; then
    echo "accepted invalid stability duration: $invalid" >&2; exit 1
  fi
  grep -Fq 'durations must be positive decimal seconds' "$fixture/invalid.log"
done
# The production verifier must call the tested gate, not keep its one-shot check.
grep -Fxq 'wait_for_dpf_health' "$example_dir/verify-dpf.sh"
echo 'DPF health waits for stable operational readiness and OVS rollout; failures retain diagnostics'
