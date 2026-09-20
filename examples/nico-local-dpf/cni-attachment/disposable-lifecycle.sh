#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Sourced separately so launch/cleanup failures can be regression-tested.

cleanup_disposable() {
  local result=$?
  trap - EXIT INT TERM
  if [[ $created == true ]]; then
    if vm stack -f "$stack" down --force; then
      printf 'Removed disposable VM and network: %s\n' "$name"
    else
      echo "cleanup failed; retry: vm stack -f $stack down --force" >&2
      result=1
    fi
  fi
  printf 'Artifacts retained: %s\n' "$work"
  exit "$result"
}

run_disposable() {
  work=$(mktemp -d "${TMPDIR:-/tmp}/nico-cni-disposable.XXXXXXXX")
  name=nico-cni-disposable-${work##*.}
  stack=$work/vm.yaml
  created=false
  trap cleanup_disposable EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
  sed "s/CNI_DISPOSABLE_NAME/$name/g" "$slice_dir/disposable.yaml" > "$stack"
  vm stack -f "$stack" validate
  machines=$(vm ps --format json)
  jq -e --arg name "$name" '.machines | type == "array" and all(.[]; .name != $name)' <<< "$machines" >/dev/null
  networks=$(vm network list)
  awk -v name="$name" '
    NR == 1 { if ($2 != "NAME") invalid = 1; next }
    $2 == name { collision = 1 }
    END { exit (invalid || collision || NR == 0) }
  ' <<< "$networks"
  created=true # Also clean partial stack creation if up fails.
  vm stack -f "$stack" up
  vm shell "$name" -- sudo install -d -m 0755 /opt/nico-cni-disposable
  local extras=()
  if [[ -f $payload/cni-image.tar.gz ]]; then
    extras=(cni-image.tar.gz cni-image.ref cni-image.id image-files.sha256 ovs-stock-rebuilt)
  fi
  tar -C "$slice_dir" -cf - guest.sh ownership.sh disposable-guest.sh image-install.sh \
    -C "$payload" ovs ovs-upstream static hardware-init mlnx-sf install-doca-openvswitch.sh "${extras[@]}" |
    vm shell "$name" -- sudo tar -xf - -C /opt/nico-cni-disposable
  local result=0
  vm shell "$name" -- sudo timeout --signal=TERM --kill-after=30s 15m \
    env CNI_DISPOSABLE=1 bash /opt/nico-cni-disposable/disposable-guest.sh 2>&1 |
    tee "$work/guest.log" || result=$?
  # Save guest evidence before down, including after a failed acceptance run.
  if ! vm shell "$name" -- sudo tar -cf - -C /opt/nico-cni-disposable results > "$work/results.tar"; then
    echo 'failed to retrieve disposable guest artifacts' >&2
    result=1
  fi
  return "$result"
}
