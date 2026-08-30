#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$example_dir/select-instances.sh"
nico_local_select_instances

selection=" $NICO_LOCAL_DPU_NUMBERS "
awk -v selection="$selection" '
  BEGIN {
    section = "header"
    emit = 1
  }

  function selected(number) {
    return index(selection, " " number " ") != 0
  }

  /^images:/ {
    section = "images"
    emit = 0
    next
  }
  /^networks:/ {
    section = "networks"
    emit = 1
    print
    next
  }
  /^vms:/ {
    section = "vms"
    emit = 1
    print
    next
  }

  section == "networks" && /^  [^ ]+:/ {
    name = $1
    sub(/:$/, "", name)
    emit = name == "bmc-admin" || name == "fabric"
    if (name ~ /^host-link-[123]$/) {
      number = name
      sub(/^host-link-/, "", number)
      emit = selected(number)
    }
  }

  section == "vms" && /^  [^ ]+:/ {
    name = $1
    sub(/:$/, "", name)
    number = name
    sub(/^nico-local-(host|dpu|host-bmc|dpu-bmc)-/, "", number)
    emit = number ~ /^[123]$/ && selected(number)
  }

  section != "images" && emit { print }
' "$example_dir/vm.yaml"
