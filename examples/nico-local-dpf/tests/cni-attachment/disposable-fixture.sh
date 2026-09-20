#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
slice_dir=$CNI_TEST_SLICE
payload=$CNI_TEST_PAYLOAD
vm() {
  printf '%s\n' "$*" >> "$CNI_TEST_CALLS"
  case $1 in
    ps)
      if [[ $CNI_TEST_MODE == invalid-machines ]]; then echo '{}'; return; fi
      if [[ $CNI_TEST_MODE == machine-collision ]]; then
        jq -n --arg name "$name" '{machines:[{name:$name}]}'
      else
        echo '{"machines":[]}'
      fi
      ;;
    network)
      echo 'ID NAME'
      if [[ $CNI_TEST_MODE == network-collision ]]; then echo "1 $name"; fi
      ;;
    stack)
      case $4 in
        validate) [[ $CNI_TEST_MODE != validate-failure ]] || return 21 ;;
        up) [[ $CNI_TEST_MODE != up-failure ]] || return 22 ;;
        down) [[ $CNI_TEST_MODE != cleanup-failure ]] || return 23 ;;
        *) return 90 ;;
      esac
      ;;
    shell)
      shift 4
      case $1 in
        install) return 0 ;;
        tar)
          if [[ $2 == -xf ]]; then
            cat >/dev/null
            [[ $CNI_TEST_MODE != transfer-failure ]] || return 24
          else
            [[ $CNI_TEST_MODE != artifact-failure ]] || return 25
            echo guest-evidence
          fi
          ;;
        timeout) [[ $CNI_TEST_MODE != guest-failure ]] || return 26 ;;
        *) return 91 ;;
      esac
      ;;
    *) return 92 ;;
  esac
  return 0
}
source "$slice_dir/disposable-lifecycle.sh"
run_disposable
