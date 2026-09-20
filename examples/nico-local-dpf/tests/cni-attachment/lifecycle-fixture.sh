#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
vm() {
  printf '%s\n' "$*" >> "$CNI_TEST_CALLS"
  [[ $1 == shell ]]
  shift 2
  [[ $1 == -- && $2 == sudo ]]
  shift 2
  if [[ $1 == /usr/local/libexec/nico-local-dpu-kubectl ]]; then
    shift
    case $1 in
      get)
        if [[ $2 == pods ]]; then
          if [[ $CNI_TEST_MODE == existing ]]; then echo pod/existing-reservation; fi
        else
          echo 11111111-1111-1111-1111-111111111111
        fi
        ;;
      create)
        cat > "$CNI_TEST_RESERVATION"
        [[ $CNI_TEST_MODE != create-failure ]]
        ;;
      wait) [[ $CNI_TEST_MODE != wait-failure ]] ;;
      delete)
        if [[ $CNI_TEST_MODE == delete-failure ]]; then return 23; fi
        return 0
        ;;
      *) echo "unexpected fake kubectl command: $*" >&2; return 1 ;;
    esac
    return
  fi
  case $1 in
    jq) echo mlx5_core.sf.26 ;;
    mktemp) echo /tmp/nico-cni-attachment.fixture ;;
    tar) cat >/dev/null; [[ $CNI_TEST_MODE != transfer-failure ]] ;;
    mv) return 0 ;;
    timeout) [[ $CNI_TEST_MODE != guest-failure && $CNI_TEST_MODE != incomplete-cleanup ]] ;;
    test) [[ $CNI_TEST_MODE != incomplete-cleanup ]] ;;
    *) echo "unexpected fake guest command: $*" >&2; return 1 ;;
  esac
}
export -f vm
bash "$CNI_TEST_RUNNER" /usr/bin/true
