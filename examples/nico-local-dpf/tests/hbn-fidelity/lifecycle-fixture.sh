#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
source "$slice_dir/lifecycle.sh"
vm() {
  case "$*" in
    'network list')
      printf 'networks\n' >> "$HBN_TEST_CALLS"
      echo 'ID NAME BRIDGE MTU'
      if [[ $HBN_TEST_MODE == network-collision ]]; then
        if [[ ${HBN_FIDELITY_TOPOLOGY:-direct} == tor ]]; then
          printf 'existing-id %s-uplink-2 br-test 9216\n' "$name"
        else
          printf 'existing-id %s br-test 9000\n' "$name"
        fi
      elif [[ $HBN_TEST_MODE == spare-network-collision ]]; then
        printf 'existing-id %s-uplink-3 br-test 9216\n' "$name"
      fi
      ;;
    'ps --format json')
      printf 'ps\n' >> "$HBN_TEST_CALLS"
      if [[ $HBN_TEST_MODE == collision ]]; then
        jq -cn --arg name "$name" '{machines:[{name:$name}]}'
      elif [[ $HBN_TEST_MODE == tor-collision ]]; then
        jq -cn --arg name "$name-tor" '{machines:[{name:$name}]}'
      elif [[ $HBN_TEST_MODE == invalid-list ]]; then
        echo '{}'
      else
        echo '{"machines":[]}'
      fi
      ;;
    'stack -f '*\ validate)
      printf 'validate %s\n' "$3" >> "$HBN_TEST_CALLS"
      ;;
    'stack -f '*\ up)
      printf 'up %s\n' "$3" >> "$HBN_TEST_CALLS"
      [[ $HBN_TEST_MODE != up-failure ]] || return 17
      ;;
    'stack -f '*\ down\ --force)
      printf 'down %s\n' "$3" >> "$HBN_TEST_CALLS"
      [[ $HBN_TEST_MODE != cleanup-failure ]] || return 29
      ;;
    shell*'sudo tar '*)
      # Consume the archive even on failure, keeping the assertion focused on
      # vm's failure status rather than the writer's possible SIGPIPE.
      tar -tf - >/dev/null
      [[ $HBN_TEST_MODE != transfer-failure ]] || return 31
      ;;
    shell*'sudo env '*)
      [[ $HBN_TEST_MODE != guest-failure ]] || return 23
      ;;
    shell*'sudo bash /opt/nico-hbn-fidelity/fabric-verify.sh')
      printf 'fabric-verify\n' >> "$HBN_TEST_CALLS"
      [[ $HBN_TEST_MODE != fabric-failure ]] || return 37
      ;;
    shell*'sudo install '*) ;;
    *) echo "unexpected fake vm call: $*" >&2; return 2 ;;
  esac
}
run_slice
