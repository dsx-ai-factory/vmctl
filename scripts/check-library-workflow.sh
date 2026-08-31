#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly REPOSITORY_DIR="$(cd -- "$SCRIPT_DIR/.." && pwd)"
readonly PREP_ACTION="$REPOSITORY_DIR/.github/actions/prep-environment/action.yml"
readonly LIBRARY_WORKFLOW="$REPOSITORY_DIR/.github/workflows/library-acceptance.yml"
readonly LIBRARY_IMAGE_WORKFLOW="$REPOSITORY_DIR/.github/workflows/library-image.yml"
readonly L0_WORKFLOW="$REPOSITORY_DIR/.github/workflows/functional-acceptance.yml"
readonly L1_WORKFLOW="$REPOSITORY_DIR/.github/workflows/l1-acceptance.yml"
readonly LIBRARY_CI="$REPOSITORY_DIR/scripts/library-ci.sh"
readonly LIBRARY_TEST_HELPERS="$REPOSITORY_DIR/library/test-helpers.sh"
readonly LIBRARY_TEST_RUNNER="$REPOSITORY_DIR/library/run-test.sh"
readonly LIBRARY_REFERENCE="$REPOSITORY_DIR/integration/scripts/library-reference.sh"
readonly LIBRARY_BUILD_SCRIPT="$REPOSITORY_DIR/integration/scripts/build-library.sh"
readonly LIBRARY_BUILDER_MAIN="$REPOSITORY_DIR/tools/builder/main.go"
readonly LIBRARY_BUILDER_HASH="$REPOSITORY_DIR/tools/builder/hash.go"
readonly LIBRARY_BUILDER_PLAN="$REPOSITORY_DIR/tools/builder/plan.go"
readonly LIBRARY_BUILDER_CLIENT="$REPOSITORY_DIR/internal/clients/librarybuilder/live.go"
readonly LOCAL_LIBRARY_BUILD_SCRIPT="$REPOSITORY_DIR/scripts/build-local-library.sh"
readonly L0_RUNNER="$REPOSITORY_DIR/integration/scripts/run-l0-acceptance.sh"
readonly BMC_TEMPLATE="$REPOSITORY_DIR/library/bmc/build/Image.pkr.hcl"
readonly DPU_TEMPLATE="$REPOSITORY_DIR/library/dpu/build/Image.pkr.hcl"
readonly BMC_BUILD_INPUTS="$REPOSITORY_DIR/library/bmc/build-inputs.sh"
readonly DPU_BUILD_INPUTS="$REPOSITORY_DIR/library/dpu/build-inputs.sh"
readonly BMC_TEST="$REPOSITORY_DIR/library/bmc/tests/redfish-power/test.sh"
readonly NETWORK_STACK_TEST="$REPOSITORY_DIR/library/tests/network-stack/test.sh"

rg_matches() {
  local status=0
  rg "$@" || status=$?
  case "$status" in
    0) return 0 ;;
    1) return 1 ;;
    *) exit "$status" ;;
  esac
}

check_action_contract() {
  local expected
  local -a expectations=(
    'run: just build'
    'sudo build/bin/vm host deps \'
    '--install \'
    '--build-tools'
    'sudo build/bin/vm host setup \'
    '--apply \'
    '--development \'
    '--skip-deps \'
    '--user-id "$(id -u)"'
    'run: build/bin/vm doctor'
    'if [[ -c /dev/kvm && -r /dev/kvm && -w /dev/kvm ]]; then'
    'KVM is unavailable or inaccessible; VM workloads will use QEMU TCG.'
  )

  if [[ ! -f "$PREP_ACTION" ]]; then
    printf 'VM environment preparation action is missing\n' >&2
    printf '  expected path: %s\n' "$PREP_ACTION" >&2
    printf '  hint: restore the shared preparation action used by VM acceptance workflows\n' >&2
    return 1
  fi

  for expected in "${expectations[@]}"; do
    if grep -Fq -- "$expected" "$PREP_ACTION"; then
      continue
    fi

    printf 'VM environment preparation action is incomplete\n' >&2
    printf '  action: %s\n' "$PREP_ACTION" >&2
    printf '  missing requirement: %s\n' "$expected" >&2
    printf '  hint: keep dependency installation, host setup, device checks, and doctor verification centralized in the action\n' >&2
    return 1
  done

  if rg_matches -n -- 'install-host-dependencies' "$PREP_ACTION"; then
    printf 'VM environment preparation permits incomplete host setup\n' >&2
    printf '  action: %s\n' "$PREP_ACTION" >&2
    printf '  hint: install runtime and image-build dependencies through vm host deps before configuring host access\n' >&2
    return 1
  fi
}

check_job() {
  local workflow=$1
  local job=$2
  local terminal=$3
  local required_condition=${4:-}

  if awk \
    -v header="  $job:" \
    -v terminal="$terminal" \
    -v required_condition="$required_condition" '
    $0 == header {
      in_job = 1
      found_job = 1
      next
    }
    in_job && $0 ~ /^  [[:alnum:]_-]+:$/ {
      in_job = 0
    }
    in_job && $0 == "        uses: ./.github/actions/prep-environment" && action_line == 0 {
      action_line = NR
    }
    in_job && required_condition != "" && index($0, required_condition) && condition_line == 0 {
      condition_line = NR
    }
    in_job && index($0, terminal) && terminal_line == 0 {
      terminal_line = NR
    }
    END {
      if (!found_job || action_line == 0 || terminal_line <= action_line) {
        exit 1
      }
      if (required_condition != "" &&
          (condition_line == 0 || condition_line >= action_line)) {
        exit 1
      }
    }
  ' "$workflow"; then
    return
  fi

  printf 'VM acceptance environment preparation is incomplete\n' >&2
  printf '  workflow: %s\n' "$workflow" >&2
  printf '  job: %s\n' "$job" >&2
  printf '  expected action: ./.github/actions/prep-environment\n' >&2
  printf '  expected later step: %s\n' "$terminal" >&2
  printf '  hint: prepare the VM host through the shared action before running VM work\n' >&2
  return 1
}

check_job_contract() {
  local workflow=$1
  local job=$2
  local contract=$3
  local summary=$4
  local hint=$5

  if awk \
    -v header="  $job:" \
    -v contract="$contract" '
    $0 == header {
      in_job = 1
      found_job = 1
      next
    }
    in_job && $0 ~ /^  [[:alnum:]_-]+:$/ {
      in_job = 0
    }
    in_job && index($0, contract) {
      found_contract = 1
    }
    END {
      if (!found_job || !found_contract) {
        exit 1
      }
    }
  ' "$workflow"; then
    return
  fi

  printf '%s\n' "$summary" >&2
  printf '  workflow: %s\n' "$workflow" >&2
  printf '  job: %s\n' "$job" >&2
  printf '  missing requirement: %s\n' "$contract" >&2
  printf '  hint: %s\n' "$hint" >&2
  return 1
}

check_action_contract

check_job \
  "$LIBRARY_IMAGE_WORKFLOW" \
  image \
  'run: just test-library' \
  "if: steps.work.outputs.needed == 'true'"
check_job "$LIBRARY_WORKFLOW" composition 'run: just test-library'
check_job_contract \
  "$LIBRARY_WORKFLOW" \
  composition \
  'go -C tools/builder build -o ../../build/bin/library-builder .' \
  'Library composition cannot calculate dependency fingerprints' \
  'build both reusable-library planning tools before calculating the composition fingerprint'

if [[ ! -x "$LOCAL_LIBRARY_BUILD_SCRIPT" ]]; then
  printf 'Local reusable-library build helper is not executable\n' >&2
  printf '  expected executable: %s\n' "$LOCAL_LIBRARY_BUILD_SCRIPT" >&2
  printf '  hint: restore its executable file mode before running L0 acceptance\n' >&2
  exit 1
fi

check_job \
  "$L1_WORKFLOW" \
  l1-image-build \
  'run: just --justfile integration/Justfile build-push' \
  "if: steps.changes.outputs.rebuild == 'true'"
check_job "$L0_WORKFLOW" l0-acceptance 'run: just test-acceptance'
check_job "$L1_WORKFLOW" l1-compatibility 'run: just test-compat all'

for contract in \
    'workflow_call:' \
    'library_manifest_digest:' \
    'VM_INTEGRATION_LIBRARY_ROOT_DIGEST: ${{ inputs.library_manifest_digest }}' \
    'ref: ${{ inputs.source_revision }}' \
    'docker login nvcr.io'; do
  if grep -Fq -- "$contract" "$L0_WORKFLOW"; then
    continue
  fi
  printf 'L0 workflow does not consume a digest-pinned reusable root.\n' >&2
  printf '  missing requirement: %s\n' "$contract" >&2
  exit 1
done
if grep -Eq '^  (push|schedule):' "$L0_WORKFLOW"; then
  printf 'L0 workflow can race reusable-root publication.\n' >&2
  printf '  hint: invoke L0 after the library workflow publishes and records the root digest\n' >&2
  exit 1
fi

for contract in \
    'uses: ./.github/workflows/library-image.yml' \
    'name: library-manifest-ubuntu-26.04-amd64-${{ github.run_id }}-${{ github.run_attempt }}' \
    'root-digest:' \
    'uses: actions/download-artifact@v7' \
    'needs: root-digest' \
    'uses: ./.github/workflows/functional-acceptance.yml' \
    'library_manifest_digest: ${{ needs.root-digest.outputs.manifest_digest }}'; do
  if grep -Fq -- "$contract" "$LIBRARY_WORKFLOW"; then
    continue
  fi
  printf 'Library workflow does not hand its published root digest to L0.\n' >&2
  printf '  missing requirement: %s\n' "$contract" >&2
  exit 1
done

for contract in \
    'workflow_call:' \
    'scripts/library-ci.sh image-fingerprint' \
    'scripts/library-ci.sh test-fingerprint' \
    'build/bin/library-builder --library-dir library inputs' \
    'build/bin/library-builder --library-dir library resolve' \
    '| tee -a "$GITHUB_OUTPUT"' \
    'uses: actions/cache/restore@v4' \
    'uses: actions/cache/save@v4' \
    'key: library-test-v2-${{ steps.fingerprints.outputs.test }}' \
    'VM_INTEGRATION_LIBRARY_DIGESTS_FILE:' \
    'VM_LIBRARY_TEST_DIAGNOSTICS_DIR:' \
    "if: failure() && steps.test.outcome == 'failure'" \
    'name: library-test-diagnostics-${{ inputs.test_slug }}-${{ github.run_id }}-${{ github.run_attempt }}' \
    'if: steps.artifact.outputs.build == '\''true'\''' \
    'name: library-manifest-${{ inputs.image_slug }}-${{ github.run_id }}-${{ github.run_attempt }}'; do
  if grep -Fq -- "$contract" "$LIBRARY_IMAGE_WORKFLOW"; then
    continue
  fi
  printf 'Reusable library-image workflow is not dependency-aware.\n' >&2
  printf '  missing requirement: %s\n' "$contract" >&2
  exit 1
done
for contract in \
    'catalog:' \
    'go -C tools/builder build -o ../../build/bin/library-builder .' \
    'build/bin/library-builder --library-dir library --max-layer 6 plan' \
    'for layer in {0..6}; do' \
    'layer_6: ${{ steps.plan.outputs.layer_6 }}' \
    'build/bin/vm-library validate' \
    'build/bin/vm-library matrix roots' \
    'build/bin/vm-library matrix children' \
    'build/bin/vm-library matrix "$layer"' \
    'matrix: ${{ fromJSON(needs.catalog.outputs.roots) }}' \
    'matrix: ${{ fromJSON(needs.catalog.outputs.children) }}' \
    'matrix: ${{ fromJSON(needs.catalog.outputs.layer_2) }}' \
    'matrix: ${{ fromJSON(needs.catalog.outputs.layer_3) }}' \
    'matrix: ${{ fromJSON(needs.catalog.outputs.layer_4) }}' \
    'matrix: ${{ fromJSON(needs.catalog.outputs.layer_5) }}' \
    'matrix: ${{ fromJSON(needs.catalog.outputs.layer_6) }}'; do
  if grep -Fq -- "$contract" "$LIBRARY_WORKFLOW"; then
    continue
  fi
  printf 'Library workflow does not consume its validated catalog plan.\n' >&2
  printf '  missing requirement: %s\n' "$contract" >&2
  exit 1
done
for contract in \
    'force_full:' \
    "github.event_name == 'schedule'" \
    'pattern: library-manifest-*-${{ github.run_id }}-${{ github.run_attempt }}' \
    'steps.test-cache.outputs.cache-hit' \
    'key: library-test-v2-${{ steps.fingerprint.outputs.value }}' \
    'name: library-test-diagnostics-${{ steps.fingerprint.outputs.test_slug }}-${{ github.run_id }}-${{ github.run_attempt }}' \
    'if [[ "$built" == true ]]; then'; do
  if grep -Fq -- "$contract" "$LIBRARY_WORKFLOW"; then
    continue
  fi
  printf 'Library workflow does not preserve selective and forced acceptance.\n' >&2
  printf '  missing requirement: %s\n' "$contract" >&2
  exit 1
done
if grep -Fq 'VM_INTEGRATION_LIBRARY_TAG: ${{ github.sha }}' \
    "$LIBRARY_WORKFLOW" "$LIBRARY_IMAGE_WORKFLOW"; then
  printf 'Library workflow assumes every image has a source-revision tag.\n' >&2
  printf '  hint: resolve fingerprint artifacts and consume their immutable digests\n' >&2
  exit 1
fi

for contract in \
    'remote_library_tag_reference()' \
    'remote_library_digest_reference()' \
    'VM_INTEGRATION_LIBRARY_DIGESTS_FILE' \
    'match_count != 1'; do
  if grep -Fq -- "$contract" "$LIBRARY_REFERENCE"; then
    continue
  fi
  printf 'Reusable-library references do not enforce digest-pinned consumption.\n' >&2
  printf '  missing requirement: %s\n' "$contract" >&2
  exit 1
done
for contract in \
    'vm-library-test-v2' \
    'test "$test" after-all' \
    'library/test-helpers.sh' \
    '"$BUILDER_TOOL" --library-dir "$LIBRARY_DIR" node "$1" input-hash'; do
  if grep -Fq -- "$contract" "$LIBRARY_CI"; then
    continue
  fi
  printf 'Reusable-library fingerprint calculation is incomplete.\n' >&2
  printf '  missing requirement: %s\n' "$contract" >&2
  exit 1
done
for contract in \
    'library_test_task()' \
    'library_test_section_start()' \
    'library_test_section_pass()' \
    'library_test_section_fail()' \
    'validate_library_image_layers()' \
    'elapsed seconds:' \
    'wait_for_guest_service()' \
    'timeout --foreground --kill-after=5s' \
    'systemctl status "$unit"' \
    'journalctl --boot --unit "$unit"'; do
  if grep -Fq -- "$contract" "$LIBRARY_TEST_HELPERS"; then
    continue
  fi
  printf 'Library test readiness helpers are incomplete.\n' >&2
  printf '  missing requirement: %s\n' "$contract" >&2
  exit 1
done
for contract in \
    "library_test_task 'start library test power daemon'" \
    "library_test_task 'start library test daemon'" \
    "library_test_task 'resolve required library test images'" \
    'library_test_task "prepare library test image: $image"' \
    "library_test_section_start 'prepare library test case inputs'" \
    "library_test_task 'validate library test stack'" \
    "library_test_task 'build and start library test stack'" \
    "library_test_task 'capture library test failure diagnostics'" \
    "library_test_task 'stop and remove library test stack'" \
    "library_test_task 'stop library test daemon'"; do
  if grep -Fq -- "$contract" "$LIBRARY_TEST_RUNNER"; then
    continue
  fi
  printf 'Library test orchestration section coverage is incomplete.\n' >&2
  printf '  missing requirement: %s\n' "$contract" >&2
  exit 1
done
while IFS= read -r test_script; do
  if ! grep -Fq -- 'library_test_task' "$test_script"; then
    printf 'Library test has no named task sections: %s\n' "$test_script" >&2
    exit 1
  fi
  if grep -Eq 'layer_output=\$\(vm image layers ' "$test_script"; then
    printf 'Library test image inspection is outside a named task section: %s\n' \
      "$test_script" >&2
    exit 1
  fi
done < <(find "$REPOSITORY_DIR/library" -path '*/tests/*/test.sh' -type f -print | sort)
for specification in \
    "$BMC_TEST|local timeout_seconds=300|validate BMC image layers|report BMC test stack status|validate Redfish power state|capture target boot ID|request Redfish ForceRestart|wait for target reboot" \
    "$NETWORK_STACK_TEST|report composed network stack status|stop composed network stack|restart composed network stack"; do
  IFS='|' read -r source first second third fourth fifth sixth seventh <<<"$specification"
  for contract in "$first" "$second" "$third" \
      ${fourth:+"$fourth"} ${fifth:+"$fifth"} ${sixth:+"$sixth"} \
      ${seventh:+"$seventh"}; do
    if grep -Fq -- "$contract" "$source"; then
      continue
    fi
    printf 'Library test case section coverage is incomplete.\n' >&2
    printf '  test script: %s\n' "$source" >&2
    printf '  missing requirement: %s\n' "$contract" >&2
    exit 1
  done
done
for contract in \
    'capture_failure_diagnostics "$status"' \
    '"$RUNTIME_DIR/test.log"' \
    '"$DIAGNOSTICS_DIR/stack-ps.log"' \
    'export VM_LIBRARY_TEST_HELPERS='; do
  if grep -Fq -- "$contract" "$LIBRARY_TEST_RUNNER"; then
    continue
  fi
  printf 'Library test failure artifact capture is incomplete.\n' >&2
  printf '  missing requirement: %s\n' "$contract" >&2
  exit 1
done
for specification in \
    "$LIBRARY_BUILDER_HASH|vm-library-image-v2|Kind: \"parent\"|InputHash" \
    "$LIBRARY_BUILDER_PLAN|vm_input_paths" \
    "$LIBRARY_BUILDER_MAIN|case \"inputs\"|case \"resolve\"|input_hash|remote_reference" \
    "$LIBRARY_BUILDER_CLIENT|docker|buildx|imagetools|inspect|ResolveArtifact"; do
  IFS='|' read -r source first second third fourth fifth <<<"$specification"
  for contract in "$first" ${second:+"$second"} ${third:+"$third"} ${fourth:+"$fourth"} ${fifth:+"$fifth"}; do
    if grep -Fq -- "$contract" "$source"; then
      continue
    fi
    printf 'Reusable-library planner does not own input hashing and remote resolution.\n' >&2
    printf '  source: %s\n' "$source" >&2
    printf '  missing requirement: %s\n' "$contract" >&2
    exit 1
  done
done
if rg_matches -n 'registry-digest|vm-library-image-v1|append_production_go_files|parent_fingerprint' "$LIBRARY_CI"; then
  printf 'Reusable-library shell orchestration retains obsolete image hashing or registry resolution.\n' >&2
  printf '  hint: keep image input hashes and remote build decisions in the Go planner\n' >&2
  exit 1
fi

# shellcheck source=../integration/scripts/library-reference.sh
. "$LIBRARY_REFERENCE"
reference_mapping=$(mktemp)
readonly reference_mapping
cleanup_reference_mapping() {
  rm -f -- "$reference_mapping"
}
trap cleanup_reference_mapping EXIT
reference_digest="sha256:$(printf 'b%.0s' {1..64})"
printf 'library/dhcp\t%s\n' "$reference_digest" >"$reference_mapping"
reference=$(NVCR_REPOSITORY=nvcr.io/example-org/example-team \
  VM_INTEGRATION_LIBRARY_DIGESTS_FILE="$reference_mapping" \
  remote_library_reference library/dhcp)
expected_reference="nvcr.io/example-org/example-team/library-dhcp@$reference_digest"
if [[ "$reference" != "$expected_reference" ]]; then
  printf 'Reusable-library digest mapping resolved the wrong reference.\n' >&2
  printf '  expected reference: %s\n' "$expected_reference" >&2
  printf '  actual reference: %s\n' "$reference" >&2
  exit 1
fi
nested_reference=$(NVCR_REPOSITORY=nvcr.io/example-org/example-team \
  VM_INTEGRATION_LIBRARY_TAG=immutable \
  remote_library_tag_reference library/network/dhcp)
if [[ "$nested_reference" != "nvcr.io/example-org/example-team/library-network--dhcp:immutable" ]]; then
  printf 'Nested reusable-library registry encoding is ambiguous.\n' >&2
  printf '  actual reference: %s\n' "$nested_reference" >&2
  exit 1
fi
if NVCR_REPOSITORY=nvcr.io/example-org/example-team \
    VM_INTEGRATION_LIBRARY_DIGESTS_FILE="$reference_mapping" \
    remote_library_reference library/nat >/dev/null 2>&1; then
  printf 'Reusable-library digest mapping permits a mutable fallback.\n' >&2
  exit 1
fi
printf 'library/dhcp\t%s\n' "$reference_digest" >>"$reference_mapping"
if NVCR_REPOSITORY=nvcr.io/example-org/example-team \
    VM_INTEGRATION_LIBRARY_DIGESTS_FILE="$reference_mapping" \
    remote_library_reference library/dhcp >/dev/null 2>&1; then
  printf 'Reusable-library digest mapping permits duplicate image entries.\n' >&2
  exit 1
fi
  for contract in \
      'manifest_digest=$("$VM_BINARY"' \
      'readonly MANIFEST_DIGEST_FILE="$STATE_DIR/$TARGET_SLUG.manifest-digest"' \
      'remote_library_tag_reference "$LOCAL_TAG"' \
      'printf '\''%s\n'\'' "$manifest_digest" >"$MANIFEST_DIGEST_FILE"'; do
  if grep -Fq -- "$contract" "$LIBRARY_BUILD_SCRIPT"; then
    continue
  fi
  printf 'Library publisher does not retain its immutable manifest digest.\n' >&2
  printf '  missing requirement: %s\n' "$contract" >&2
  exit 1
done

for contract in \
    'readonly SOURCE_DIR="$("$CATALOG_TOOL"' \
    'prepare_host_build_inputs' \
    'if [[ "$ACTION" != build && "$ACTION" != build-push ]]; then' \
    'build_inputs_script="$(dirname -- "$SOURCE_DIR")/build-inputs.sh"' \
    '"$build_inputs_script"'; do
  if grep -Fq -- "$contract" "$LIBRARY_BUILD_SCRIPT"; then
    continue
  fi
  printf 'Library build does not prepare its compiled guest inputs on the host.\n' >&2
  printf '  missing requirement: %s\n' "$contract" >&2
  printf '  hint: cross-compile BMC and DPU shims before entering the launcher\n' >&2
  exit 1
done
if rg_matches -n 'shims/build-(amd64|arm64)|output/shims|vm-bmc-virsh|nico-hardware-shim|nico-flint' \
    "$LIBRARY_BUILD_SCRIPT"; then
  printf 'Shared library orchestration owns image-specific build behavior.\n' >&2
  printf '  hint: keep compiled-input commands and validation in each image directory\n' >&2
  exit 1
fi
for specification in \
    "$BMC_BUILD_INPUTS|shims/build-amd64.sh|vm-bmc-virsh" \
    "$DPU_BUILD_INPUTS|shims/build-arm64.sh|nico-hardware-shim|nico-flint"; do
  IFS='|' read -r script build_command first_output second_output <<<"$specification"
  for contract in "$build_command" "$first_output" ${second_output:+"$second_output"}; do
    if grep -Fq -- "$contract" "$script"; then
      continue
    fi
    printf 'Library image does not own its compiled build inputs.\n' >&2
    printf '  image script: %s\n' "$script" >&2
    printf '  missing requirement: %s\n' "$contract" >&2
    exit 1
  done
done
if rg_matches -n 'provisioner "shell-local"' "$BMC_TEMPLATE" "$DPU_TEMPLATE"; then
  printf 'Library image templates compile guest inputs inside the launcher.\n' >&2
  printf '  hint: consume the host-built shim binaries as file inputs\n' >&2
  exit 1
fi

for contract in \
    'ensure_vm_identity "$state_dir"' \
    'ssh_authorized_key=$(tr -d '\''\n'\'' <"$state_dir/ssh/identity.pub")'; do
  if grep -Fq -- "$contract" "$L0_RUNNER"; then
    continue
  fi
  printf 'L0 acceptance does not prepare a managed SSH identity.\n' >&2
  printf '  missing requirement: %s\n' "$contract" >&2
  exit 1
done
key_handoff_count=$(grep -Fc \
  'VM_INTEGRATION_SSH_AUTHORIZED_KEY="$ssh_authorized_key"' "$L0_RUNNER" || true)
if [[ "$key_handoff_count" != 3 ]]; then
  printf 'L0 acceptance does not supply its SSH key to every test phase.\n' >&2
  printf '  expected handoffs: 3\n' >&2
  printf '  actual handoffs: %s\n' "$key_handoff_count" >&2
  printf '  hint: pass the managed public key to setup, validation, and destruction\n' >&2
  exit 1
fi

if rg_matches -n 'install-host-dependencies' "$LIBRARY_WORKFLOW" "$L0_WORKFLOW" "$L1_WORKFLOW"; then
  printf 'VM acceptance workflow configures obsolete preparation behavior\n' >&2
  printf '  hint: use the shared preparation action without dependency-installation inputs\n' >&2
  exit 1
fi

if rg_matches -n 'run: just setup-dev' "$LIBRARY_WORKFLOW" "$L0_WORKFLOW" "$L1_WORKFLOW"; then
  printf 'VM acceptance workflow bypasses shared environment preparation\n' >&2
  printf '  hint: replace direct setup-dev calls with ./.github/actions/prep-environment\n' >&2
  exit 1
fi

if rg_matches -n 'test-integration' "$L0_WORKFLOW" "$L1_WORKFLOW"; then
  printf 'VM acceptance workflows retain obsolete nested execution.\n' >&2
  printf '  hint: keep complex acceptance directly on L0 hosts and L1 limited to compatibility\n' >&2
  exit 1
fi

for contract in \
    'for device in /dev/vhost-vsock /dev/net/tun; do' \
    'L0 acceptance will use QEMU TCG.'; do
  if grep -Fq -- "$contract" "$L0_WORKFLOW"; then
    continue
  fi
  printf 'L0 workflow does not preserve its TCG fallback contract.\n' >&2
  printf '  missing requirement: %s\n' "$contract" >&2
  printf '  hint: require the host devices used by acceptance without requiring KVM\n' >&2
  exit 1
done
if rg_matches -n 'TCG is not accepted|requires read-write access to /dev/kvm|for device in /dev/kvm' \
    "$L0_WORKFLOW"; then
  printf 'L0 workflow incorrectly requires KVM acceleration.\n' >&2
  printf '  hint: let vm use QEMU TCG when the L0 host has no usable KVM device\n' >&2
  exit 1
fi

for contract in \
    'for device in /dev/vhost-vsock /dev/net/tun; do' \
    'L1 compatibility will use QEMU TCG.'; do
  if grep -Fq -- "$contract" "$L1_WORKFLOW"; then
    continue
  fi
  printf 'L1 workflow does not preserve its TCG fallback contract.\n' >&2
  printf '  missing requirement: %s\n' "$contract" >&2
  printf '  hint: require the host devices used by compatibility without requiring KVM\n' >&2
  exit 1
done
if rg_matches -n -- 'Require KVM|requires (read-write access to )?/dev/kvm|for device in /dev/kvm|! -[crw] /dev/kvm' \
    "$PREP_ACTION" "$L0_WORKFLOW" "$L1_WORKFLOW"; then
  printf 'VM acceptance CI incorrectly requires KVM acceleration.\n' >&2
  printf '  hint: use KVM when it is usable and otherwise allow QEMU TCG\n' >&2
  exit 1
fi

printf 'Library publication, L0 functional, and L1 compatibility workflow contracts are valid.\n'
