#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

nico_machine_interface_id_from_user_data() {
  nico_machine_interface_ids=$(
    sed -n \
      's/.*--machine-interface-id=\([0-9A-Fa-f]\{8\}-[0-9A-Fa-f]\{4\}-[0-9A-Fa-f]\{4\}-[0-9A-Fa-f]\{4\}-[0-9A-Fa-f]\{12\}\).*/\1/p' |
      sort -u
  )
  case "$nico_machine_interface_ids" in
    '')
      echo "NICo cloud-init data did not contain a machine interface ID" >&2
      return 1
      ;;
    *'
'*)
      echo "NICo cloud-init data contained conflicting machine interface IDs" >&2
      return 1
      ;;
  esac
  printf '%s\n' "$nico_machine_interface_ids"
}
