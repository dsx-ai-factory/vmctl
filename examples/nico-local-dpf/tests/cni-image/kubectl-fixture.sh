#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
: "${CNI_TEST_STATE:?}" "${CNI_TEST_CALLS:?}"
printf '%s\n' "$*" >> "$CNI_TEST_CALLS"
case "$1 $2" in
  'get dpfoperatorconfigs')
    jq --argjson count "${CNI_TEST_OWNERS:-1}" '{items:[range($count) | {metadata:{name:"dpfoperatorconfig"}}]}' "$CNI_TEST_STATE"
    ;;
  'patch dpfoperatorconfig/dpfoperatorconfig')
    [[ $# == 7 && $5 == --type=merge && $6 == -p ]]
    if [[ ${CNI_TEST_REJECT:-false} == true ]]; then echo 'fixture: patch rejected' >&2; exit 1; fi
    jq --argjson patch "$7" '. * $patch | del(.spec.ovsCNI.image)' "$CNI_TEST_STATE" > "$CNI_TEST_STATE.next"
    mv "$CNI_TEST_STATE.next" "$CNI_TEST_STATE"
    ;;
  'get dpfoperatorconfig/dpfoperatorconfig')
    if [[ ${CNI_TEST_STALE:-false} == true ]]; then printf '{"spec":{}}\n'; else cat "$CNI_TEST_STATE"; fi
    ;;
  *) echo "unexpected kubectl call: $*" >&2; exit 2 ;;
esac
