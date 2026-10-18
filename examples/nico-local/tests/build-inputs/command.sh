#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Local-only substitutes: no compiler, Git operation, VM, or image builder runs.
set -euo pipefail
case "$(basename "$0")" in
  require-library-kvm.sh) exit 0 ;;
  build-inputs.sh)
    if [[ $0 == */library/dpu/build-inputs.sh ]]; then
      inputs=$(dirname "$0")/build/inputs
      mkdir -p "$inputs"
      printf '%040d\n' 0 >"$inputs/nico-revision"
      for workspace in "${NICO_LOCAL_INPUT_DIR:-$TMPDIR}"/nico-dpf-inputs.*; do
        printf 'workspace:%s\n' "$workspace" >>"$TEST_LOG"
      done
      [[ $TEST_SCENARIO != source-failure ]] || exit 42
      if [[ $TEST_SCENARIO == signal ]]; then kill -TERM "$PPID"; exit 0; fi
    fi
    exit 0 ;;

  build-rom.sh)
    printf 'rom:built\n' >>"$TEST_LOG"
    if [[ $TEST_SCENARIO == rom-failure ]]; then
      printf 'workspace:%s\n' "${NICO_LOCAL_INPUT_DIR:-$TMPDIR}"/nico-dpf-inputs.* >>"$TEST_LOG"
      exit 45
    fi
    ;;
  go)
    echo 'unexpected host Go compilation' >&2
    exit 99 ;;
  vm)
    if [[ $1 == image && $2 == export ]]; then
      [[ ${@: -2:1} == --output && ! -e ${!#} ]]
      [[ $TEST_SCENARIO != export-failure ]] || exit 43
      printf 'archive\n' >"${!#}"
    elif [[ $1 == image && $2 == build ]]; then
      recipe=${!#}
      no_cache=false
      for argument in "$@"; do
        [[ $argument != --no-cache ]] || no_cache=true
      done
      while [[ $1 != -t ]]; do shift; done
      printf 'image:%s\n' "$2" >>"$TEST_LOG"
      case "$2" in
        library/dpu:latest)
          [[ $no_cache == false ]] || {
            printf 'DPU image unexpectedly bypasses its tracked build context: %s\n' "$2" >&2
            exit 44
          }
          ;;
      esac
      case "$2" in
        nico-local-dpf/host-os|nico-local-dpf/bmc|nico-local-dpf/control-plane:latest)
          test -s "$recipe/inputs/go-source/go.mod"
          test -s "$recipe/inputs/go-source/go-toolchain"
          [[ $no_cache == false ]]
          if [[ $2 == nico-local-dpf/control-plane:latest ]]; then
            test -s "$PKR_VAR_nico_local_dpu_image"
            test -s "$PKR_VAR_nico_local_host_image"
            cp -- "$recipe/inputs/nico_local_dpu_image" "$TEST_PACKAGED_DPU_IMAGE"
          fi
          ;;
      esac
    else
      [[ $1 == stack && $2 == build ]]
      [[ $PKR_VAR_nico_version == 0000000000000000000000000000000000000000 ]]
    fi
    ;;
  *) exit 2 ;;
esac
