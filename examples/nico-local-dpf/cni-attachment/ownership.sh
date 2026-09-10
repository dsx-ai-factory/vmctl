#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

assert_unconfigured_endpoint() {
  # A fresh UP SF can already have kernel IPv6 link-local addressing. That
  # does not constitute a tenant configuration. Refuse every other address.
  jq -e 'length == 1 and all(.[0].addr_info[];
    .family == "inet6" and .scope == "link")' "$1" >/dev/null
}

assert_disposable_owner() {
  local work=$1 marker=$2 machine_id=$3
  [[ -f $marker && -s $machine_id && -f $work/disposable-machine-id ]] || return 1
  [[ $(< "$marker") == "$work" ]] || return 1
  cmp --silent "$machine_id" "$work/disposable-machine-id"
}

assert_cni_owner() {
  local owner=$1 device=$2 work=$3
  if [[ $owner == disposable ]]; then
    # This path owns a whole throwaway VM, not a Kubernetes allocation. Never
    # invent a kubelet checkpoint to make the retained-node guard pass.
    [[ ! -d /var/lib/kubelet/device-plugins ]] || return 1
    assert_disposable_owner "$work" /run/nico-cni-disposable-work /etc/machine-id
  else
    [[ $owner =~ ^[0-9a-f-]{36}$ ]] || return 1
    jq -e --arg uid "$owner" --arg device "$device" '
      [.Data.PodDeviceEntries[] | select(.ResourceName == "nvidia.com/bf_sf") |
        select(any(.DeviceIDs[][]; . == $device)) | .PodUID] == [$uid]
    ' /var/lib/kubelet/device-plugins/kubelet_internal_checkpoint >/dev/null
  fi
}
