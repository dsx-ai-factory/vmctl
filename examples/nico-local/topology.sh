#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Sourced by example workflows after setting example_dir. Remember the rendered
# topology so later enrollment, verification and cleanup use the same host count.
stack_file=$example_dir/output/stack.yaml
if [ -f "$stack_file" ]; then
  configured_count=$(awk '/^  nico-local-dpf-host-[0-9]+:$/ {count++} END {print count+0}' "$stack_file")
else
  stack_file=$example_dir/vm.yaml
  configured_count=2
fi
NICO_LOCAL_HOST_COUNT=${NICO_LOCAL_HOST_COUNT:-$configured_count}
case "$NICO_LOCAL_HOST_COUNT" in
  [2-7]) ;;
  8)
    # Preserve management of old stacks; fresh topologies need a CP NIC slot.
    [ -f "$example_dir/output/stack.yaml" ] || {
      echo 'NICO_LOCAL_HOST_COUNT must be an integer from 2 through 7 for a fresh deployment' >&2
      return 2
    }
    ;;
  *) echo 'NICO_LOCAL_HOST_COUNT must be an integer from 2 through 7 for a fresh deployment' >&2; return 2 ;;
esac
if [ -f "$example_dir/output/stack.yaml" ] && [ "$NICO_LOCAL_HOST_COUNT" != "$configured_count" ]; then
  echo "host count differs from the rendered stack ($configured_count); tear down that stack before changing NICO_LOCAL_HOST_COUNT" >&2
  return 2
fi
export NICO_LOCAL_HOST_COUNT
host_numbers=$(seq 1 "$NICO_LOCAL_HOST_COUNT")
