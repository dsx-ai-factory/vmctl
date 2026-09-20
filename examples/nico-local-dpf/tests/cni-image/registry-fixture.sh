#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
case ${0##*/} in
  docker)
    [[ $1 == --config && -d $2 ]]
    shift 2
    printf '%s\n' "$*" >> "$CNI_TEST_PUBLISH_CALLS"
    case $1 in
      load) [[ $2 == --input && -f $3 ]] ;;
      tag) [[ $2 == localhost/nico-local-ovs-cni:* && $3 == localhost:32000/nico/nico-local-ovs-cni:* ]] ;;
      push) [[ $2 == localhost:32000/nico/nico-local-ovs-cni:* ]] ;;
      *) echo "unexpected Docker command: $*" >&2; exit 1 ;;
    esac
    ;;
  curl)
    [[ ${CNI_TEST_REGISTRY_FAIL:-false} != true ]] || { echo 'fixture: registry unavailable' >&2; exit 7; }
    output= url=
    while [[ $# -gt 0 ]]; do
      case $1 in
        -o) output=$2; shift 2 ;;
        -H|--max-time) shift 2 ;;
        --fail|--silent|--show-error) shift ;;
        http://localhost:32000/v2/nico/nico-local-ovs-cni/manifests/*) url=$1; shift ;;
        *) echo "unexpected curl argument: $1" >&2; exit 1 ;;
      esac
    done
    [[ -n $output && -n $url ]]
    if [[ -n ${CNI_TEST_REGISTRY_INDEX:-} && $url != *'/sha256:'* ]]; then
      cp "$CNI_TEST_REGISTRY_INDEX" "$output"
    else
      cp "$CNI_TEST_REGISTRY_MANIFEST" "$output"
    fi
    ;;
  *) echo 'unexpected registry fixture name' >&2; exit 1 ;;
esac
