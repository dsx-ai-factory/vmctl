#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ $# == 1 && -x $1 ]] || { echo 'usage: run.sh /absolute/path/to/arm64-ovs-adapter' >&2; exit 2; }
binary=$1
slice_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
machine=nico-local-dpf-dpu-1
control_plane=nico-local-dpf-nico
node=node-02-00-00-01-00-04-device-02-00-00-01-00-01
namespace=dpf-operator-system
work=$(mktemp -d "${TMPDIR:-/tmp}/nico-cni-attachment.XXXXXXXX")
pod=nico-cni-reserve-${work##*.}
pod=${pod,,}
created=false
guest_work=
guest_started=false

kube() { vm shell "$control_plane" -- sudo /usr/local/libexec/nico-local-dpu-kubectl "$@"; }
guest() { vm shell "$machine" -- sudo "$@"; }
cleanup() {
  local result=$?
  trap - EXIT INT TERM
  if [[ $created == true ]]; then
    if [[ $guest_started == true ]] && ! guest test -f "$guest_work/sf-returned"; then
      echo "Reservation retained for SF recovery: $namespace/$pod; guest artifacts: $guest_work" >&2
      exit 1
    fi
    if ! kube delete pod "$pod" -n "$namespace" --wait=true --timeout=60s; then
      echo "cleanup failed: delete only pod $namespace/$pod" >&2
      result=1
    fi
  fi
  printf 'Artifacts retained: Spark %s; DPU %s\n' "$work" "$guest_work"
  exit "$result"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# The caller must first verify vm matches its daemon and no previous test is
# running. Take a lock as an additional guard for this focused runner only.
exec 9>/tmp/nico-cni-attachment.lock
flock -n 9 || { echo 'another focused CNI run is active' >&2; exit 1; }
existing=$(kube get pods -n "$namespace" -l nico-local-test=cni-attachment -o name)
[[ -z $existing ]] || { echo "existing CNI reservation needs inspection: $existing" >&2; exit 1; }
jq -n --arg name "$pod" --arg ns "$namespace" --arg node "$node" '{
  apiVersion:"v1",kind:"Pod",metadata:{name:$name,namespace:$ns,labels:{"nico-local-test":"cni-attachment"}},
  spec:{nodeName:$node,hostNetwork:true,automountServiceAccountToken:false,restartPolicy:"Never",
    terminationGracePeriodSeconds:1,tolerations:[{operator:"Exists"}],
    containers:[{name:"reserve",image:"registry.k8s.io/pause:3.10.1",imagePullPolicy:"Never",
      resources:{limits:{"nvidia.com/bf_sf":"1"}}}]}
}' > "$work/reserve.json"
# create (not apply) refuses a name collision, which we must not clean up.
kube create -f - < "$work/reserve.json"
created=true
kube wait -n "$namespace" --for=condition=Ready "pod/$pod" --timeout=90s
uid=$(kube get pod "$pod" -n "$namespace" -o jsonpath='{.metadata.uid}')
device=$(guest jq -er --arg uid "$uid" '
  [.Data.PodDeviceEntries[] | select(.PodUID == $uid and .ResourceName == "nvidia.com/bf_sf") | .DeviceIDs[][]] |
  if length == 1 then .[0] else error("expected exactly one reserved SF") end
' /var/lib/kubelet/device-plugins/kubelet_internal_checkpoint)
printf 'Reserved %s through pod %s (%s)\n' "$device" "$pod" "$uid"
guest_work=$(guest mktemp -d /tmp/nico-cni-attachment.XXXXXXXX)
printf 'DPU test artifacts: %s\n' "$guest_work"
tar -C "$slice_dir" -cf - guest.sh ownership.sh -C "$(dirname "$binary")" "$(basename "$binary")" |
  guest tar -xf - -C "$guest_work"
guest mv "$guest_work/$(basename "$binary")" "$guest_work/ovs"
guest_started=true
guest timeout --signal=TERM --kill-after=20s 150s bash "$guest_work/guest.sh" "$guest_work" "$uid" "$device" 2>&1 | tee "$work/guest.log"
