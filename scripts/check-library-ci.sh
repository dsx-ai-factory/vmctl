#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly REPOSITORY_DIR="$(cd -- "$SCRIPT_DIR/.." && pwd)"
fixture=$(mktemp -d)
readonly fixture
cleanup() {
  rm -rf -- "$fixture"
}
trap cleanup EXIT

fail() {
  printf 'Reusable-library fingerprint regression failed\n' >&2
  printf '  reason: %s\n' "$1" >&2
  return 1
}

write_fixture_file() {
  local relative=$1 content=${2:-fixture}
  install -d -m 0755 "$(dirname -- "$fixture/$relative")"
  printf '%s\n' "$content" > "$fixture/$relative"
}

for relative in \
    integration/scripts/build-library.sh \
    integration/scripts/lib.sh \
    integration/Dockerfile \
    integration/Justfile \
    .github/actions/prep-environment/action.yml \
    .github/workflows/library-acceptance.yml \
    .github/workflows/library-image.yml \
    Justfile \
    install_just.sh \
    go.mod \
    go.sum \
    tools/builder/go.mod \
    tools/builder/go.sum \
    tools/builder/main.go \
    tools/builder/plan.go \
    tools/builder/plan_test.go \
    library/.Just \
    library/process-cleanup.sh \
    library/run-test.sh \
    library/runtime/first-boot.sh \
    library/runtime/install-component.sh \
    library/runtime/vm-guest-environment.service \
    library/roots/ubuntu-26.04-amd64/build/Image.pkr.hcl \
    library/roots/ubuntu-26.04-arm64/build/Image.pkr.hcl \
    library/network/dhcp/install.sh \
    library/network/dhcp/first-boot.sh \
    library/network/dhcp/build/Image.pkr.hcl \
    library/dpu/build/Image.pkr.hcl \
    library/nico/control-plane/build/Image.pkr.hcl \
    library/nico/lab/build/Image.pkr.hcl \
    library/nico/lab/provision-lab.sh \
    library/bmc/bmc-mock/build.sh \
    library/bmc/bmc-mock/source.env \
    library/bmc/bmc-mock/configurable-dpu-firmware.patch \
    library/nico/control-plane/tests/microk8s/vm.yaml \
    library/nico/control-plane/tests/microk8s/test.sh \
    library/nico/lab/tests/artifacts/vm.yaml \
    library/nico/lab/tests/artifacts/test.sh \
    library/network/dhcp/tests/leases/vm.yaml \
    library/network/dhcp/tests/leases/test.sh \
    library/dpu/tests/services/vm.yaml \
    library/dpu/tests/services/test.sh \
    library/roots/ubuntu-26.04-amd64/tests/boots/vm.yaml \
    library/roots/ubuntu-26.04-amd64/tests/boots/test.sh \
    library/roots/ubuntu-26.04-arm64/tests/boots/vm.yaml \
    library/roots/ubuntu-26.04-arm64/tests/boots/test.sh \
    docs/unrelated.md; do
  write_fixture_file "$relative"
done
write_fixture_file library/catalog.yaml 'version: "0.2"
images:
  ubuntu-26.04-amd64:
    source: roots/ubuntu-26.04-amd64/build
    test: roots/ubuntu-26.04-amd64/boots
  ubuntu-26.04-arm64:
    source: roots/ubuntu-26.04-arm64/build
    test: roots/ubuntu-26.04-arm64/boots
  dhcp:
    source: network/dhcp/build
    parent: ubuntu-26.04-amd64
    test: network/dhcp/leases
  dpu:
    source: dpu/build
    parent: ubuntu-26.04-arm64
    test: dpu/services
  nico:
    source: nico/control-plane/build
    parent: ubuntu-26.04-amd64
    test: nico/control-plane/microk8s
  nico-lab:
    source: nico/lab/build
    parent: nico
    test: nico/lab/artifacts
tests:
  roots/ubuntu-26.04-amd64/boots:
    source: roots/ubuntu-26.04-amd64/tests/boots
    images: [ubuntu-26.04-amd64]
  roots/ubuntu-26.04-arm64/boots:
    source: roots/ubuntu-26.04-arm64/tests/boots
    images: [ubuntu-26.04-arm64]
  network/dhcp/leases:
    source: network/dhcp/tests/leases
    images: [ubuntu-26.04-amd64, dhcp]
  dpu/services:
    source: dpu/tests/services
    images: [dpu]
  nico/control-plane/microk8s:
    source: nico/control-plane/tests/microk8s
    images: [nico]
  nico/lab/artifacts:
    source: nico/lab/tests/artifacts
    images: [nico-lab]'
install -d -m 0755 "$fixture/scripts" "$fixture/integration/scripts"
cp "$REPOSITORY_DIR/scripts/library-ci.sh" "$fixture/scripts/library-ci.sh"
cp "$REPOSITORY_DIR/integration/scripts/library-reference.sh" \
  "$fixture/integration/scripts/library-reference.sh"

fingerprint() {
  VM_LIBRARY_CI_REPOSITORY_DIR="$fixture" \
    VM_LIBRARY_CATALOG_TOOL="$REPOSITORY_DIR/build/bin/vm-library" \
    "$REPOSITORY_DIR/scripts/library-ci.sh" "$@"
}

amd64_root_before=$(fingerprint image-fingerprint ubuntu-26.04-amd64)
dhcp_before=$(fingerprint image-fingerprint dhcp)
dpu_before=$(fingerprint image-fingerprint dpu)
dhcp_test_before=$(fingerprint test-fingerprint network/dhcp/leases)
dpu_test_before=$(fingerprint test-fingerprint dpu/services)

printf 'changed documentation\n' >> "$fixture/docs/unrelated.md"
[[ "$(fingerprint image-fingerprint dhcp)" == "$dhcp_before" ]] \
  || fail 'an unrelated documentation change altered an image fingerprint'
[[ "$(fingerprint test-fingerprint network/dhcp/leases)" == "$dhcp_test_before" ]] \
  || fail 'an unrelated documentation change altered a test fingerprint'

printf 'changed test\n' >> "$fixture/library/network/dhcp/tests/leases/test.sh"
dhcp_after_test=$(fingerprint image-fingerprint dhcp)
dhcp_test_after=$(fingerprint test-fingerprint network/dhcp/leases)
dpu_test_after=$(fingerprint test-fingerprint dpu/services)
[[ "$dhcp_after_test" == "$dhcp_before" ]] \
  || fail 'a test-only change altered its image fingerprint'
[[ "$dhcp_test_after" != "$dhcp_test_before" ]] \
  || fail 'a test-only change did not alter its test fingerprint'
[[ "$dpu_test_after" == "$dpu_test_before" ]] \
  || fail 'a test-only change altered an unrelated test fingerprint'

root_before_child=$(fingerprint image-fingerprint ubuntu-26.04-amd64)
dhcp_before_child=$(fingerprint image-fingerprint dhcp)
dpu_before_child=$(fingerprint image-fingerprint dpu)
printf 'changed child\n' >> "$fixture/library/network/dhcp/install.sh"
[[ "$(fingerprint image-fingerprint ubuntu-26.04-amd64)" == "$root_before_child" ]] \
  || fail 'a child-image change altered its parent fingerprint'
[[ "$(fingerprint image-fingerprint dhcp)" != "$dhcp_before_child" ]] \
  || fail 'a child-image change did not alter its image fingerprint'
[[ "$(fingerprint image-fingerprint dpu)" == "$dpu_before_child" ]] \
  || fail 'a child-image change altered an unrelated image fingerprint'

dhcp_before_root=$(fingerprint image-fingerprint dhcp)
printf 'changed root\n' >> "$fixture/library/roots/ubuntu-26.04-amd64/build/Image.pkr.hcl"
amd64_root_after=$(fingerprint image-fingerprint ubuntu-26.04-amd64)
dhcp_after_root=$(fingerprint image-fingerprint dhcp)
dpu_after_root=$(fingerprint image-fingerprint dpu)
[[ "$amd64_root_after" != "$amd64_root_before" ]] \
  || fail 'a root change did not alter the root fingerprint'
[[ "$dhcp_after_root" != "$dhcp_before_root" ]] \
  || fail 'a root change did not alter a dependent child fingerprint'
[[ "$dpu_after_root" == "$dpu_before" ]] \
  || fail 'an AMD64 root change altered the ARM child fingerprint'

dhcp_before_harness=$(fingerprint image-fingerprint dhcp)
dpu_before_harness=$(fingerprint image-fingerprint dpu)
dhcp_test_before_harness=$(fingerprint test-fingerprint network/dhcp/leases)
dpu_test_before_harness=$(fingerprint test-fingerprint dpu/services)
printf 'changed harness\n' >> "$fixture/library/run-test.sh"
[[ "$(fingerprint image-fingerprint dhcp)" == "$dhcp_before_harness" ]] \
  || fail 'a shared test-harness change altered an image fingerprint'
[[ "$(fingerprint image-fingerprint dpu)" == "$dpu_before_harness" ]] \
  || fail 'a shared test-harness change altered an unrelated image fingerprint'
[[ "$(fingerprint test-fingerprint network/dhcp/leases)" != "$dhcp_test_before_harness" ]] \
  || fail 'a shared test-harness change did not alter an affected test fingerprint'
[[ "$(fingerprint test-fingerprint dpu/services)" != "$dpu_test_before_harness" ]] \
  || fail 'a shared test-harness change did not alter every test fingerprint'

dhcp_before_cleanup=$(fingerprint image-fingerprint dhcp)
dpu_before_cleanup=$(fingerprint image-fingerprint dpu)
dhcp_test_before_cleanup=$(fingerprint test-fingerprint network/dhcp/leases)
dpu_test_before_cleanup=$(fingerprint test-fingerprint dpu/services)
printf 'changed process cleanup\n' >> "$fixture/library/process-cleanup.sh"
[[ "$(fingerprint image-fingerprint dhcp)" == "$dhcp_before_cleanup" ]] \
  || fail 'a process-cleanup change altered an image fingerprint'
[[ "$(fingerprint image-fingerprint dpu)" == "$dpu_before_cleanup" ]] \
  || fail 'a process-cleanup change altered an unrelated image fingerprint'
[[ "$(fingerprint test-fingerprint network/dhcp/leases)" != "$dhcp_test_before_cleanup" ]] \
  || fail 'a process-cleanup change did not alter an affected test fingerprint'
[[ "$(fingerprint test-fingerprint dpu/services)" != "$dpu_test_before_cleanup" ]] \
  || fail 'a process-cleanup change did not alter every test fingerprint'

dhcp_before_builder=$(fingerprint image-fingerprint dhcp)
dpu_before_builder=$(fingerprint image-fingerprint dpu)
printf 'changed builder\n' >> "$fixture/integration/scripts/build-library.sh"
[[ "$(fingerprint image-fingerprint dhcp)" != "$dhcp_before_builder" ]] \
  || fail 'a shared-builder change did not alter an AMD64 image fingerprint'
[[ "$(fingerprint image-fingerprint dpu)" != "$dpu_before_builder" ]] \
  || fail 'a shared-builder change did not alter an ARM image fingerprint'

nico_before_supplemental=$(fingerprint image-fingerprint nico)
nico_lab_before_repair=$(fingerprint image-fingerprint nico-lab)
printf 'changed portable-boot repair\n' >> "$fixture/library/nico/lab/provision-lab.sh"
[[ "$(fingerprint image-fingerprint nico-lab)" != "$nico_lab_before_repair" ]] \
  || fail 'a NICo lab boot-repair change did not alter the NICo lab fingerprint'

nico_lab_before_dpu=$(fingerprint image-fingerprint nico-lab)
printf 'changed DPU artifact\n' >> "$fixture/library/dpu/build/Image.pkr.hcl"
[[ "$(fingerprint image-fingerprint nico)" == "$nico_before_supplemental" ]] \
  || fail 'a DPU artifact change altered the NICo parent fingerprint'
[[ "$(fingerprint image-fingerprint nico-lab)" != "$nico_lab_before_dpu" ]] \
  || fail 'a DPU artifact change did not alter the NICo lab fingerprint'

nico_lab_before_bmc=$(fingerprint image-fingerprint nico-lab)
printf 'changed BMC build input\n' >> "$fixture/library/bmc/bmc-mock/configurable-dpu-firmware.patch"
[[ "$(fingerprint image-fingerprint nico)" == "$nico_before_supplemental" ]] \
  || fail 'a BMC build-input change altered the NICo parent fingerprint'
[[ "$(fingerprint image-fingerprint nico-lab)" != "$nico_lab_before_bmc" ]] \
  || fail 'a BMC build-input change did not alter the NICo lab fingerprint'

write_fixture_file fake-bin/docker $'#!/usr/bin/env bash\ncase "${FAKE_DOCKER_MODE:?}" in\n  found) printf "Name: fixture\\nDigest: sha256:%064d\\n" 0 ;;\n  missing) printf "manifest unknown: not found\\n" >&2; exit 1 ;;\n  failed) printf "registry authorization failed\\n" >&2; exit 17 ;;\nesac'
chmod +x "$fixture/fake-bin/docker"
registry_fingerprint=$(fingerprint image-fingerprint dhcp)
registry_digest=$(PATH="$fixture/fake-bin:$PATH" \
  FAKE_DOCKER_MODE=found \
  NVCR_REPOSITORY=nvcr.io/example-org/example-team \
  fingerprint registry-digest dhcp "$registry_fingerprint")
[[ "$registry_digest" == "sha256:$(printf '0%.0s' {1..64})" ]] \
  || fail 'registry inspection did not return the immutable manifest digest'
registry_result=0
PATH="$fixture/fake-bin:$PATH" \
  FAKE_DOCKER_MODE=missing \
  NVCR_REPOSITORY=nvcr.io/example-org/example-team \
  fingerprint registry-digest dhcp "$registry_fingerprint" || registry_result=$?
[[ "$registry_result" == 3 ]] \
  || fail 'a missing immutable artifact was not classified as rebuildable'
registry_result=0
PATH="$fixture/fake-bin:$PATH" \
  FAKE_DOCKER_MODE=failed \
  NVCR_REPOSITORY=nvcr.io/example-org/example-team \
  fingerprint registry-digest dhcp "$registry_fingerprint" >/dev/null 2>&1 || registry_result=$?
[[ "$registry_result" == 17 ]] \
  || fail 'a registry failure was incorrectly classified as a missing artifact'

printf 'Reusable-library fingerprints and registry resolution preserve selective dependency closure.\n'
