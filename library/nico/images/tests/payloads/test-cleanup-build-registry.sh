#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
script=$test_dir/../../build/cleanup-build-registry.sh
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
export VM_NICO_CLEANUP_FIXTURE=$fixture
export VM_NICO_MICROK8S_COMMAND=$fixture/microk8s
export VM_NICO_WAIT_REGISTRY_COMMAND=$fixture/wait-registry
export PATH="$fixture:$PATH"

cat >"$fixture/deployment.json" <<'JSON'
{"spec":{"replicas":1,"selector":{"matchLabels":{"app":"registry"}},"template":{"spec":{
  "containers":[{"name":"registry","image":"registry:fixture","env":[
    {"name":"REGISTRY_STORAGE_FILESYSTEM_ROOTDIRECTORY","value":"/var/lib/registry"}],
    "volumeMounts":[{"name":"registry-data","mountPath":"/var/lib/registry"}]}],
  "volumes":[{"name":"registry-data","persistentVolumeClaim":{"claimName":"registry-claim"}}]
}}}}
JSON
cat >"$fixture/microk8s" <<'SCRIPT'
#!/usr/bin/env bash
set -euo pipefail
fixture=$VM_NICO_CLEANUP_FIXTURE
printf '%s\n' "$*" >>"$fixture/calls"
[[ "$1 $2 $3" == 'kubectl -n container-registry' ]]
shift 3
case "$*" in
  'get deployment registry -o json')
    if [[ ${CASE:-} == unsupported ]]; then
      jq '.spec.template.spec.volumes[0].persistentVolumeClaim.claimName = "other-data"' "$fixture/deployment.json"
    else
      cat "$fixture/deployment.json"
    fi
    ;;
  'get job nico-build-registry-cleanup --ignore-not-found -o name')
    if [[ ${CASE:-} == existing ]]; then echo job/nico-build-registry-cleanup; fi ;;
  'scale deployment registry --replicas=0') touch "$fixture/stopped" ;;
  'wait --for=delete pod -l app=registry --timeout=180s')
    test -e "$fixture/stopped"
    if [[ ${CASE:-} == stop-failed ]]; then exit 1; fi
    touch "$fixture/quiet"
    ;;
  'create -f -')
    test -e "$fixture/quiet"
    cat >"$fixture/job.json"
    jq -e '
      .spec.backoffLimit == 0 and .spec.activeDeadlineSeconds == 600 and
      .spec.template.metadata.labels.app != "registry" and
      .spec.template.spec.restartPolicy == "Never" and
      .spec.template.spec.containers[0].image == "registry:fixture" and
      .spec.template.spec.volumes[0].persistentVolumeClaim.claimName == "registry-claim"
    ' "$fixture/job.json" >/dev/null
    jq -r '.spec.template.spec.containers[0].command[2]' "$fixture/job.json" >"$fixture/collect.sh"
    touch "$fixture/collector-running"
    # Simulate a lost response after Kubernetes accepted the Job.
    if [[ ${CASE:-} == create-failed ]]; then exit 1; fi
    REGISTRY_STORAGE_FILESYSTEM_ROOTDIRECTORY="$fixture/storage" sh "$fixture/collect.sh"
    ;;
  'get job nico-build-registry-cleanup -o json')
    condition=Complete
    if [[ ${CASE:-} == collect-failed ]]; then condition=Failed; fi
    printf '{"status":{"conditions":[{"type":"%s","status":"True"}]}}\n' "$condition"
    ;;
  'logs job/nico-build-registry-cleanup') printf 'collector log\n' ;;
  'delete job nico-build-registry-cleanup --ignore-not-found --cascade=foreground --wait=true --timeout=180s')
    if [[ ${CASE:-} == delete-failed ]]; then exit 1; fi
    rm -f "$fixture/collector-running"
    ;;
  'scale deployment registry --replicas=1')
    test ! -e "$fixture/collector-running"
    if [[ ${CASE:-} == restore-failed ]]; then exit 1; fi
    rm "$fixture/stopped"
    ;;
  'rollout status deployment/registry --timeout=180s') test ! -e "$fixture/stopped" ;;
  *) printf 'unexpected kubectl call: %s\n' "$*" >&2; exit 2 ;;
esac
SCRIPT
cat >"$fixture/registry" <<'SCRIPT'
#!/bin/sh
set -eu
test "$*" = 'garbage-collect /etc/docker/registry/config.yml'
test -e "$VM_NICO_CLEANUP_FIXTURE/quiet"
test -e "$VM_NICO_CLEANUP_FIXTURE/stopped"
printf 'collector invoked\n' >>"$VM_NICO_CLEANUP_FIXTURE/calls"
SCRIPT
cat >"$fixture/wait-registry" <<'SCRIPT'
#!/bin/sh
set -eu
test ! -e "$VM_NICO_CLEANUP_FIXTURE/stopped"
test ! -e "$VM_NICO_CLEANUP_FIXTURE/collector-running"
printf 'registry ready\n' >>"$VM_NICO_CLEANUP_FIXTURE/calls"
SCRIPT
chmod 0755 "$fixture/microk8s" "$fixture/registry" "$fixture/wait-registry"

repositories=$fixture/storage/docker/registry/v2/repositories
for CASE in success unsupported existing stop-failed create-failed collect-failed delete-failed restore-failed; do
  export CASE
  rm -rf "$fixture/storage"
  rm -f "$fixture/stopped" "$fixture/quiet" "$fixture/collector-running" "$fixture/job.json"
  : >"$fixture/calls"
  mkdir -p "$repositories/nico/nico-buildcontainer/_manifests/revisions" \
    "$repositories/nico/nvmetal-carbide/_manifests/revisions" \
    "$repositories/nico/nico-fmds/_manifests/revisions" \
    "$fixture/storage/docker/registry/v2/blobs"
  printf 'builder revision\n' >"$repositories/nico/nico-buildcontainer/_manifests/revisions/old"
  printf 'runtime index child\n' >"$repositories/nico/nvmetal-carbide/_manifests/revisions/child"
  printf 'chart revision\n' >"$repositories/nico/nico-fmds/_manifests/revisions/chart"
  printf 'shared layer\n' >"$fixture/storage/docker/registry/v2/blobs/shared"
  sha256sum "$repositories/nico/nvmetal-carbide/_manifests/revisions/child" \
    "$repositories/nico/nico-fmds/_manifests/revisions/chart" \
    "$fixture/storage/docker/registry/v2/blobs/shared" >"$fixture/retained.sha256"

  status=0
  bash "$script" >"$fixture/output" 2>&1 || status=$?
  if [[ "$CASE" == success ]]; then
    test "$status" -eq 0
    test ! -e "$repositories/nico/nico-buildcontainer"
    grep -Fxq 'collector invoked' "$fixture/calls"
  else
    test "$status" -ne 0
  fi
  sha256sum --check --strict "$fixture/retained.sha256" >/dev/null
  case "$CASE" in
    unsupported)
      test ! -e "$fixture/stopped"
      test ! -e "$fixture/job.json"
      printf 'NICo build registry has an unsupported deployment\n  expected deployment: container-registry/registry with one replica and registry-claim storage\n' >"$fixture/expected"
      cmp "$fixture/expected" "$fixture/output"
      ;;
    existing)
      test ! -e "$fixture/stopped"
      test ! -e "$fixture/job.json"
      printf 'NICo registry cleanup is already present\n  job: container-registry/nico-build-registry-cleanup\n  hint: inspect the existing job before retrying the image build\n' >"$fixture/expected"
      cmp "$fixture/expected" "$fixture/output"
      ;;
    stop-failed) test ! -e "$fixture/job.json" ;;
    delete-failed)
      test -e "$fixture/stopped"
      test -e "$fixture/collector-running"
      printf 'collector log\nNICo registry cleanup could not be stopped\n  job: container-registry/nico-build-registry-cleanup\n  hint: keep the registry stopped until the cleanup job and its pods have terminated\n' >"$fixture/expected"
      cmp "$fixture/expected" "$fixture/output"
      ;;
    collect-failed)
      printf 'NICo registry garbage collection failed\n  job: container-registry/nico-build-registry-cleanup\ncollector log\n' >"$fixture/expected"
      cmp "$fixture/expected" "$fixture/output"
      ;;
    restore-failed)
      test -e "$fixture/stopped"
      test ! -e "$fixture/collector-running"
      printf 'collector log\nNICo registry could not be restored after cleanup\n  deployment: container-registry/registry\n' >"$fixture/expected"
      cmp "$fixture/expected" "$fixture/output"
      ;;
  esac
  if [[ "$CASE" != unsupported && "$CASE" != existing && "$CASE" != delete-failed && "$CASE" != restore-failed ]]; then
    test ! -e "$fixture/stopped"
    test ! -e "$fixture/collector-running"
    test "$(tail -n 1 "$fixture/calls")" = 'registry ready'
  fi
  if [[ "$CASE" == success ]]; then
    # A completed image finalizer may be retried with no builder repository.
    bash "$script" >"$fixture/output" 2>&1
    test ! -e "$repositories/nico/nico-buildcontainer"
    sha256sum --check --strict "$fixture/retained.sha256" >/dev/null
  fi
done
printf 'NICo registry cleanup preserves retained repositories and restores the serving registry safely.\n'
