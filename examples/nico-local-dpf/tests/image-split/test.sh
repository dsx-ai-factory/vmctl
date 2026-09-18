#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
pxe_example=$repo_root/examples/nico-local
configure_example=$repo_root/library/nico/lab/configure-example.sh
dpf_recipe=$repo_root/library/nico/control-plane/build/Image.pkr.hcl
dpf_arm64_recipe=$repo_root/library/nico/control-plane-dpf-arm64/build/Image.pkr.hcl
pxe_recipe=$repo_root/library/nico/pxe/build/Image.pkr.hcl
pxe_arm64_recipe=$repo_root/library/nico/control-plane-arm64/build/Image.pkr.hcl
images_arm64_recipe=$repo_root/library/nico/images-arm64/build/Image.pkr.hcl
lab_recipe=$repo_root/library/nico/lab/Image.pkr.hcl

fixture=$(mktemp -d "${TMPDIR:-/tmp}/nico-local-image-split.XXXXXX")
case "$fixture" in
  "${TMPDIR:-/tmp}"/nico-local-image-split.*) ;;
  *) echo "refusing unsafe image-split test fixture: $fixture" >&2; exit 1 ;;
esac
trap 'rm -rf -- "$fixture"' EXIT
mkdir -p "$fixture/bin"

cat >"$fixture/bin/curl" <<'SCRIPT'
#!/bin/sh
set -eu

method=GET
output=
body=
url=
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o)
      output=$2
      shift 2
      ;;
    -w|-X|-H|--data|--connect-timeout|--max-time)
      option=$1
      value=$2
      shift 2
      case "$option" in
        -X) method=$value ;;
        --data) body=$value ;;
      esac
      ;;
    -sS)
      shift
      ;;
    http://*|https://*)
      url=$1
      shift
      ;;
    *)
      echo "unexpected curl argument: $1" >&2
      exit 2
      ;;
  esac
done
[ -n "$output" ] && [ -n "$url" ]
case "$method $url" in
  "GET "*"/site?"*) printf '[{"name":"nico-local-dns-lab","id":"site-1"}]\n' >"$output"; status=200 ;;
  "GET "*"/expected-machine?"*) printf '[]\n' >"$output"; status=200 ;;
  "POST "*"/expected-machine")
    if [ -n "${EXPECTED_MACHINE_RETRY_FILE:-}" ] &&
       [ ! -f "$EXPECTED_MACHINE_RETRY_FILE" ]; then
      printf 'retried\n' >"$EXPECTED_MACHINE_RETRY_FILE"
      printf '{"message":"temporarily unavailable"}\n' >"$output"
      status=503
    else
      printf '%s\n' "$body" >>"$EXPECTED_MACHINE_REQUESTS"
      printf '{}\n' >"$output"
      status=201
    fi
    ;;
  *)
    echo "unexpected request: $method $url" >&2
    exit 2
    ;;
esac
printf '%s' "$status"
SCRIPT
chmod 0755 "$fixture/bin/curl"

export EXPECTED_MACHINE_REQUESTS="$fixture/requests"
printf '%s' token |
  PATH="$fixture/bin:$PATH" \
  EXPECTED_MACHINE_RETRY_FILE="$fixture/retried" \
  NICO_REST_TOKEN_FILE=- \
  NICO_REST_URL=http://nico.test/v2/org/ncx/nico \
  NICO_LOCAL_REST_API_RETRY_SECONDS=0 \
  NICO_LOCAL_EXPECTED_MACHINE_DPF=false \
    "$configure_example" >/dev/null
test -f "$fixture/retried"
jq -se '
  length == 3 and
  all(.[];
    .isDpfEnabled == false and
    .description == "vm NICo local Multus lab" and
    (.name | test("^nico-local-host-[123]$")))
' "$EXPECTED_MACHINE_REQUESTS" >/dev/null

: >"$EXPECTED_MACHINE_REQUESTS"
printf '%s' token |
  PATH="$fixture/bin:$PATH" \
  NICO_REST_TOKEN_FILE=- \
  NICO_REST_URL=http://nico.test/v2/org/ncx/nico \
  NICO_LOCAL_EXPECTED_MACHINE_DPF=true \
  NICO_LOCAL_EXPECTED_MACHINE_COUNT=2 \
  NICO_LOCAL_EXPECTED_MACHINE_PREFIX=nico-local-dpf \
    "$configure_example" >/dev/null
jq -se '
  length == 2 and
  all(.[];
    .isDpfEnabled == true and
    .description == "vm NICo local DPF lab" and
    (.name | test("^nico-local-dpf-host-[12]$")))
' "$EXPECTED_MACHINE_REQUESTS" >/dev/null

if invalid_output=$(
  printf '%s' token |
    NICO_REST_TOKEN_FILE=- NICO_LOCAL_EXPECTED_MACHINE_COUNT=9 \
      "$configure_example" 2>&1
); then
  echo "configure-example accepted an invalid machine count" >&2
  exit 1
fi
test "$invalid_output" = \
  "NICO_LOCAL_EXPECTED_MACHINE_COUNT must be an integer from 2 through 8"

for count in 3 4 8; do
  : >"$EXPECTED_MACHINE_REQUESTS"
  printf '%s' token |
    PATH="$fixture/bin:$PATH" NICO_REST_TOKEN_FILE=- \
    NICO_REST_URL=http://nico.test/v2/org/ncx/nico \
    NICO_LOCAL_EXPECTED_MACHINE_DPF=true \
    NICO_LOCAL_EXPECTED_MACHINE_PREFIX=nico-local-dpf \
    NICO_LOCAL_EXPECTED_MACHINE_COUNT=$count "$configure_example" >/dev/null
  jq -se --argjson count "$count" '
    length == $count and all(.[]; .isDpfEnabled == true) and
    .[-1].name == ("nico-local-dpf-host-" + ($count | tostring)) and
    ([.[].bmcMacAddress] | unique | length) == $count
  ' "$EXPECTED_MACHINE_REQUESTS" >/dev/null
done

if invalid_output=$(
  printf '%s' token |
    NICO_REST_TOKEN_FILE=- NICO_LOCAL_EXPECTED_MACHINE_DPF=invalid \
      "$configure_example" 2>&1
); then
  echo "configure-example accepted an invalid DPF enrollment value" >&2
  exit 1
fi
test "$invalid_output" = \
  "NICO_LOCAL_EXPECTED_MACHINE_DPF must be true or false"

if invalid_output=$(
  printf '%s' token |
    NICO_REST_TOKEN_FILE=- NICO_LOCAL_EXPECTED_MACHINE_PREFIX='NICo DPF' \
      "$configure_example" 2>&1
); then
  echo "configure-example accepted an invalid Expected Machine prefix" >&2
  exit 1
fi
test "$invalid_output" = \
  "NICO_LOCAL_EXPECTED_MACHINE_PREFIX must be a lowercase name prefix"

grep -Eq 'vm_name[[:space:]]+=[[:space:]]+"library/nico-dpf-amd64"' "$dpf_recipe"
grep -Fq "NICO_PROVISIONING_MODE='dpf'" "$dpf_recipe"
grep -Eq 'vm_name[[:space:]]+=[[:space:]]+"library/nico-dpf-arm64"' "$dpf_arm64_recipe"
grep -Fq 'vm_from = "library/nico-images-arm64:latest"' "$dpf_arm64_recipe"
grep -Fq "NICO_PROVISIONING_MODE='dpf'" "$dpf_arm64_recipe"
grep -Eq '^[[:space:]]+cpus[[:space:]]+=[[:space:]]+16$' "$dpf_arm64_recipe"
grep -Eq 'vm_cpus[[:space:]]+=[[:space:]]+"16"' "$dpf_arm64_recipe"
grep -Eq 'vm_name[[:space:]]+=[[:space:]]+"library/nico-pxe-amd64"' "$pxe_recipe"
grep -Fq "NICO_PROVISIONING_MODE='pxe'" "$pxe_recipe"
grep -Eq 'vm_name[[:space:]]+=[[:space:]]+"library/nico-pxe-arm64"' "$pxe_arm64_recipe"
grep -Fq "NICO_PROVISIONING_MODE='pxe'" "$pxe_arm64_recipe"
grep -Fq 'source      = "../../images/build-dpf-services.sh"' "$images_arm64_recipe"
if rg -n 'defer-dpf-site-activation|activate-dpf-site|nico-dpu-agent-dpf-host-flint' \
    "$repo_root/library/nico" -g '!**/tests/**' ||
  rg -n 'defer-dpf-site-activation|activate-dpf-site|nico-dpu-agent-dpf-host-flint' \
    "$example_dir/prepare.sh" "$example_dir/dpu"; then
  echo "NICo-local DPF still contains a downstream activation or agent patch" >&2
  exit 1
fi
if rg -n 'variable "use_dpf"|PKR_VAR_use_dpf|NICO_BUILD_DPF|/usr/share/nico/use-dpf' \
    "$repo_root/library/nico" \
    "$example_dir/prepare.sh" \
    "$pxe_example/prepare.sh"; then
  echo "NICo image selection still depends on a USE_DPF build flag" >&2
  exit 1
fi
grep -Fq 'PKR_VAR_nico_control_plane_contract=dpf \' \
  "$example_dir/prepare.sh"
grep -Fq 'PKR_VAR_nico_control_plane_contract=pxe \' \
  "$pxe_example/prepare.sh"
grep -Fq '"library/nico-${var.nico_control_plane_contract}-arm64:latest"' \
  "$repo_root/library/nico/lab/Image.pkr.hcl"
grep -Fq '"library/nico-${var.nico_control_plane_contract}-amd64:latest"' \
  "$repo_root/library/nico/lab/Image.pkr.hcl"
if rg -n -- '--from "library/nico-(dpf|pxe)-' \
    "$example_dir/prepare.sh" "$pxe_example/prepare.sh"; then
  echo "NICo examples declare their lab image parent twice" >&2
  exit 1
fi
test ! -e "$example_dir/nico-bootstrap.vm.yaml"
grep -Fq '  nico-dpf-amd64:' "$repo_root/library/catalog.yaml"
grep -Fq '  nico-dpf-arm64:' "$repo_root/library/catalog.yaml"
grep -Fq '  nico-pxe-amd64:' "$repo_root/library/catalog.yaml"
grep -Fq '  nico-pxe-arm64:' "$repo_root/library/catalog.yaml"

printf 'NICo and NICo PXE are distinct immutable library image contracts.\n'
