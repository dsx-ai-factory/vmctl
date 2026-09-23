#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Sourced by run.sh; separated so failure/cleanup paths can be tested with a
# fake vm function without requiring KVM or launching real guests.

cleanup_slice() {
  local result=$?
  trap - EXIT INT TERM
  if [[ $created == true ]]; then
    if vm stack -f "$stack" down --force; then
      printf 'Removed disposable stack resources: %s\n' "$name"
    else
      echo "cleanup failed; retry: vm stack -f $stack down --force" >&2
      result=1
    fi
  fi
  printf 'Local artifacts retained: %s\n' "$work"
  exit "$result"
}

run_slice() {
  work=$(mktemp -d "${TMPDIR:-/tmp}/nico-hbn-fidelity.XXXXXXXX")
  name="nico-hbn-fidelity-${work##*.}"
  stack=$work/vm.yaml
  local topology=${HBN_FIDELITY_TOPOLOGY:-direct} template=vm.yaml
  local machine_names network_names
  machine_names=$(jq -cn --arg name "$name" '[$name]')
  network_names=$machine_names
  case "$topology" in
    direct) ;;
    tor)
      template=tor.yaml
      machine_names=$(jq -cn --arg name "$name" '[$name, ($name + "-tor")]')
      network_names=$(jq -cn --arg name "$name" '[range(1;4) | $name + "-uplink-" + tostring]')
      ;;
    *) echo "unknown HBN fidelity topology: $topology" >&2; return 1 ;;
  esac
  sed "s/HBN_FIDELITY_NAME/$name/g" "$slice_dir/$template" > "$stack"
  created=false
  trap cleanup_slice EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM

  if [[ -n ${HBN_IP_BINARY:-} ]]; then
    install -m 0755 "$HBN_IP_BINARY" "$work/ip"
  else
    (cd "$repo_root" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
      go build -buildvcs=false -trimpath -o "$work/ip" ./examples/nico-local-dpf/src/hbn-ip)
  fi
  vm stack -f "$stack" validate
  # Check collision and JSON shape before acquiring cleanup ownership.
  machines=$(vm ps --format json)
  jq -e --argjson names "$machine_names" '.machines | type == "array" and
    all(.[]; .name as $name | $names | index($name) == null)' \
    <<< "$machines" >/dev/null || {
    echo "cannot establish an unused VM name: $name" >&2
    return 1
  }
  networks=$(vm network list)
  if ! awk -v names="$(jq -r 'join(" ")' <<< "$network_names")" '
    BEGIN { split(names, wanted, " ") }
    NR == 1 { if ($2 != "NAME") invalid = 1; next }
    { for (i in wanted) if ($2 == wanted[i]) collision = 1 }
    END { exit (invalid || collision || NR == 0) }
  ' <<< "$networks"; then
    echo "cannot establish an unused network name: $name" >&2
    return 1
  fi
  created=true # Also clean partial stack creation after an error.
  vm stack -f "$stack" up
  if [[ $topology == tor ]]; then
    vm shell "$name-tor" -- sudo install -d -m 0755 /opt/nico-hbn-fidelity
    tar -C "$slice_dir" -cf - fabric-verify.sh observations.sh topology.json |
      vm shell "$name-tor" -- sudo tar -xf - -C /opt/nico-hbn-fidelity
  fi
  vm shell "$name" -- sudo install -d -m 0755 /opt/nico-hbn-fidelity
  tar -C "$slice_dir" -cf - guest.sh verify.sh observations.sh topology.json config.jq \
    fabric-ports.sh fabric-link.network \
    -C "$work" ip | vm shell "$name" -- sudo tar -xf - -C /opt/nico-hbn-fidelity
  vm shell "$name" -- sudo env HBN_FIDELITY_DISPOSABLE=1 HBN_FIDELITY_TOPOLOGY="$topology" \
    bash /opt/nico-hbn-fidelity/guest.sh 2>&1 | tee "$work/guest.log"
  if [[ $topology == tor ]]; then
    vm shell "$name-tor" -- sudo bash /opt/nico-hbn-fidelity/fabric-verify.sh 2>&1 |
      tee "$work/fabric.log"
  fi
}
