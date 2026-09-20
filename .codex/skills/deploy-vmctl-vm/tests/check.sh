#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly TEST_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly DEPLOY="$TEST_DIR/../scripts/deploy.sh"

help_output=$($DEPLOY --help)
grep -Fq -- 'usage: deploy.sh <up|down>' <<<"$help_output"
grep -Fq -- 'at least 200 GiB of root space' <<<"$help_output"
grep -Fq -- '--cpus COUNT' <<<"$help_output"
grep -Fq -- '--memory-mib MIB' <<<"$help_output"
grep -Fq -- '--allow-resource-pressure' <<<"$help_output"
grep -Fq -- "DEFAULT_IMAGE_TAG='library/vmctl-dev:latest'" "$DEPLOY"
grep -Fq -- 'required image is unavailable:' "$DEPLOY"
grep -Fq -- 'ps --columns name,status,cpus,memory' "$DEPLOY"
grep -Fq -- "machine_list=\$(\"\$client\" --state-dir \"\$state_dir\" ps)" "$DEPLOY"
if grep -Fq -- 'image build' "$DEPLOY"; then
  printf '%s\n' 'deploy.sh builds a repository image on the development host' >&2
  exit 1
fi

if "$DEPLOY" up >/dev/null 2>&1; then
  printf '%s\n' 'deploy.sh accepted an incomplete up request' >&2
  exit 1
fi

invalid_output=''
if invalid_output=$("$DEPLOY" up --client /bin/true --state-dir "$TEST_DIR" --cpus 0 2>&1); then
  printf '%s\n' 'deploy.sh accepted a zero CPU request' >&2
  exit 1
fi
grep -Fq -- '--cpus must be a positive integer' <<<"$invalid_output"

if invalid_output=$("$DEPLOY" up --client /bin/true --state-dir "$TEST_DIR" --memory-mib invalid 2>&1); then
  printf '%s\n' 'deploy.sh accepted an invalid memory size' >&2
  exit 1
fi
grep -Fq -- '--memory-mib must be a positive integer' <<<"$invalid_output"

temporary_directory=$(mktemp -d)
cleanup() {
  find "$temporary_directory" -depth -delete
}
trap cleanup EXIT

(
  source "$DEPLOY"
  name='sized-test-host'
  image_tag='library/vmctl-dev:latest'
  cpus=12
  memory_mib=24576
  stack_file="$temporary_directory/vm.yaml"
  write_stack
)
grep -Fq -- '    cpus: 12' "$temporary_directory/vm.yaml"
grep -Fq -- '    memory_mib: 24576' "$temporary_directory/vm.yaml"

machine_list=$(printf '%s\n' \
  'NAME STATUS CPUS MEMORY' \
  'sized-test-host Up 1h 12 24576MiB')
capacity_output=$(
  source "$DEPLOY"
  name='sized-test-host'
  cpus=12
  memory_mib=24576
  state_dir="$temporary_directory"
  allow_resource_pressure=false
  host_capacity "$machine_list"
)
grep -Fq -- 'sized-test-host is already running with 12 CPUs and 24576 MiB memory' <<<"$capacity_output"

legacy_capacity_output=$(
  source "$DEPLOY"
  name='sized-test-host'
  cpus=12
  memory_mib=24576
  state_dir="$temporary_directory"
  allow_resource_pressure=false
  host_capacity "$(printf '%s\n' \
    'ID NAME IMAGE CREATED STATUS HEALTH CPUS MEMORY NETWORKS IPS' \
    'abc123 sized-test-host library/vmctl-dev:latest 2026-09-03T00:00:00Z Up 1h unknown 12 24576MiB default -')"
)
grep -Fq -- 'sized-test-host is already running with 12 CPUs and 24576 MiB memory' <<<"$legacy_capacity_output"

pressure_output=''
if pressure_output=$(
  {
    source "$DEPLOY"
    name='new-test-host'
    cpus=8
    memory_mib=999999999
    state_dir="$temporary_directory"
    allow_resource_pressure=false
    host_capacity 'NAME STATUS CPUS MEMORY'
  } 2>&1
); then
  printf '%s\n' 'resource guard accepted an unsafe memory request' >&2
  exit 1
fi
grep -Fq -- 'host resource headroom is insufficient' <<<"$pressure_output"

override_output=$(
  {
    source "$DEPLOY"
    name='new-test-host'
    cpus=8
    memory_mib=999999999
    state_dir="$temporary_directory"
    allow_resource_pressure=true
    host_capacity 'NAME STATUS CPUS MEMORY'
  } 2>&1
)
grep -Fq -- 'warning: active VM memory would exceed 70% of host memory' <<<"$override_output"
grep -Fq -- 'resource plan: request=8 CPUs/999999999 MiB' <<<"$override_output"
