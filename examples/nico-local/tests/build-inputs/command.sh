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
      printf 'arm64\n' >"$inputs/nico_local_firmware_installer_binary"
      for workspace in "${NICO_LOCAL_INPUT_DIR:-$TMPDIR}"/nico-dpf-inputs.*; do
        printf 'workspace:%s\n' "$workspace" >>"$TEST_LOG"
      done
    fi
    exit 0 ;;

  build-rom.sh)
    printf 'rom:built\n' >>"$TEST_LOG"
    if [[ $TEST_SCENARIO == rom-failure ]]; then
      printf 'workspace:%s\n' "${NICO_LOCAL_INPUT_DIR:-$TMPDIR}"/nico-dpf-inputs.* >>"$TEST_LOG"
      exit 45
    fi
    ;;
  build-scout.sh)
    printf 'workspace:%s\n' "$(dirname "$2")" >>"$TEST_LOG"
    printf 'arm64\n' >"$2"
    printf '%040d\n' 0 >"$3"
    ;;
  go)
    [[ $TEST_SCENARIO != go-failure ]] || exit 42
    if [[ $TEST_SCENARIO == signal ]]; then
      kill -TERM "$PPID"
      exit 0
    fi
    name=$(basename "${!#}")
    while [[ $1 != -o ]]; do shift; done
    printf '%s\n' "$GOARCH" >"$2"
    printf 'go:%s:%s\n' "$GOARCH" "$name" >>"$TEST_LOG"
    ;;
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
        nico-local-dpf/host-os) inputs=nico_local_tenant_bgp_binary ;;
        nico-local-dpf/dpu-os|nico-local-dpf/control-plane:latest)
          [[ $2 != nico-local-dpf/control-plane:latest ]] || {
            test -s "$PKR_VAR_nico_local_dpu_image"
            test -s "$PKR_VAR_nico_local_host_image"
            if [[ $TEST_SCENARIO == cache-hit ]]; then
              [[ $no_cache == false ]]
              test -s "$PKR_VAR_nico_local_installer_template_output"
            else
              printf template >"$PKR_VAR_nico_local_installer_template_output"
            fi
            [[ $PKR_VAR_nico_local_ovs_cni_artifacts == "$(realpath -- "$NICO_LOCAL_OVS_CNI_ARTIFACTS")" ]]
            cp -- "$recipe/inputs/nico_local_dpu_image" "$TEST_PACKAGED_DPU_IMAGE"
          }
          inputs=$(sed -n 's/^variable "\(nico_.*_binary\)".*/\1/p' "$recipe/Image.pkr.hcl")
          ;;
        nico-local-dpf/bmc)
          [[ $no_cache == false ]]
          test -s "$PKR_VAR_nico_local_installer_template"
          inputs=nico_local_bmc_proxy_binary ;;
        *) inputs="" ;;
      esac
      for input in $inputs; do
        variable=PKR_VAR_$input
        expected=arm64
        case "$input" in
          *_bmc_proxy_binary|*_dhcp_relay_binary|*_registry_proxy_binary|*_tenant_bgp_binary|*_installer_media_binary)
            expected=$NICO_LOCAL_IMAGE_ARCH ;;
        esac
        grep -Fqx "$expected" "${!variable}"
      done
    else
      [[ $1 == stack && $2 == build ]]
    fi
    ;;
  *) exit 2 ;;
esac
