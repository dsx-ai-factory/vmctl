#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Local-only substitutes: no compiler, Git operation, VM, or image builder runs.
set -euo pipefail
case "$(basename "$0")" in
  require-library-kvm.sh|build-inputs.sh) exit 0 ;;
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
        library/dpu:latest|nico-local-dpf/dpu-os)
          [[ $no_cache == true ]] || {
            printf 'DPU image can reuse stale external binaries: %s\n' "$2" >&2
            exit 44
          }
          ;;
      esac
      case "$2" in
        nico-local-dpf/host-os) inputs=nico_local_tenant_bgp_binary ;;
        nico-local-dpf/dpu-os|nico-local-dpf/control-plane:latest)
          [[ $2 != nico-local-dpf/control-plane:latest ]] || {
            recipe=$TEST_EXAMPLE_DIR/../../library/nico/lab
            test -s "$PKR_VAR_nico_local_dpu_image"
            test -s "$PKR_VAR_nico_local_host_image"
            [[ $PKR_VAR_nico_local_ovs_cni_artifacts == "$(realpath -- "$NICO_LOCAL_OVS_CNI_ARTIFACTS")" ]]
            # External payloads do not change the recipe-directory cache key.
            # A cache hit leaves the previously packaged DPU image in place.
            if [[ $no_cache == true ]]; then
              cp -- "$PKR_VAR_nico_local_dpu_image" "$TEST_PACKAGED_DPU_IMAGE"
            fi
          }
          inputs=$(sed -n 's/^variable "\(nico_.*_binary\)".*/\1/p' "$recipe/Image.pkr.hcl")
          ;;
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
