#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -eq 0 ]] || {
  echo "usage: $0" >&2
  exit 2
}

# This is an image-build finalizer: all publishers must have finished first.
microk8s=${VM_NICO_MICROK8S_COMMAND:-/snap/bin/microk8s}
wait_registry=${VM_NICO_WAIT_REGISTRY_COMMAND:-/usr/local/libexec/vm-nico-wait-registry}
job=nico-build-registry-cleanup
kubectl() {
  "$microk8s" kubectl -n container-registry "$@"
}

deployment=$(kubectl get deployment registry -o json)
if ! jq -e '
  .spec.replicas == 1 and
  .spec.selector.matchLabels == {app: "registry"} and
  (.spec.template.spec | . as $pod |
    (.containers | length) == 1 and
    .containers[0].name == "registry" and
    any(.containers[0].env[]?;
      .name == "REGISTRY_STORAGE_FILESYSTEM_ROOTDIRECTORY" and .value == "/var/lib/registry") and
    any(.containers[0].volumeMounts[]?;
      .name as $name |
      .mountPath == "/var/lib/registry" and .readOnly != true and
      any($pod.volumes[]?;
        .name == $name and .persistentVolumeClaim.claimName == "registry-claim")))
' <<<"$deployment" >/dev/null; then
  printf 'NICo build registry has an unsupported deployment\n  expected deployment: container-registry/registry with one replica and registry-claim storage\n' >&2
  exit 1
fi
existing_job=$(kubectl get job "$job" --ignore-not-found -o name)
if [[ -n "$existing_job" ]]; then
  printf 'NICo registry cleanup is already present\n  job: container-registry/%s\n  hint: inspect the existing job before retrying the image build\n' "$job" >&2
  exit 1
fi

collector=$(cat <<'SCRIPT'
set -eu
root=${REGISTRY_STORAGE_FILESYSTEM_ROOTDIRECTORY:?}
repositories=$root/docker/registry/v2/repositories
test -d "$repositories/nico/nvmetal-carbide/_manifests"
# Remove all builder revisions, including untagged revisions left by retries.
# Shared blobs belong to the registry collector, never to this removal.
rm -rf -- "$repositories/nico/nico-buildcontainer"
# Keep untagged manifests: image indexes reference their platform manifests
# and attestations by digest, and Helm charts also live in this registry.
registry garbage-collect /etc/docker/registry/config.yml
SCRIPT
)
job_document=$(jq --arg job "$job" --arg collector "$collector" '
  {
    apiVersion: "batch/v1", kind: "Job",
    metadata: {name: $job, namespace: "container-registry"},
    spec: {
      backoffLimit: 0, activeDeadlineSeconds: 600,
      template: {
        metadata: {labels: {app: $job}},
        spec: (.spec.template.spec |
          .restartPolicy = "Never" |
          .containers[0].command = ["/bin/sh", "-c", $collector] |
          .containers[0].args = [] |
          del(.containers[0].livenessProbe, .containers[0].readinessProbe,
              .containers[0].startupProbe))
      }
    }
  }
' <<<"$deployment")

registry_stopped=false
job_created=false
finish() {
  local status=$? collector_stopped=true
  trap - EXIT
  if [[ "$job_created" == true ]]; then
    if ! kubectl logs "job/$job"; then
      echo 'warning: could not read NICo registry cleanup logs' >&2
    fi
    # Even a disconnected create/wait may have left the collector running.
    # Foreground deletion must finish before any registry writer can restart.
    if ! kubectl delete job "$job" --ignore-not-found \
        --cascade=foreground --wait=true --timeout=180s; then
      collector_stopped=false
      status=1
      printf 'NICo registry cleanup could not be stopped\n  job: container-registry/%s\n  hint: keep the registry stopped until the cleanup job and its pods have terminated\n' "$job" >&2
    fi
  fi
  if [[ "$registry_stopped" == true && "$collector_stopped" == true ]]; then
    if ! kubectl scale deployment registry --replicas=1 ||
       ! kubectl rollout status deployment/registry --timeout=180s ||
       ! "$wait_registry"; then
      status=1
      printf 'NICo registry could not be restored after cleanup\n  deployment: container-registry/registry\n' >&2
    fi
  fi
  exit "$status"
}
trap finish EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

# Record ownership before requests: an interrupted response does not prove that
# the server rejected the mutation. The exit handler restores either outcome.
registry_stopped=true
kubectl scale deployment registry --replicas=0
kubectl wait --for=delete pod -l app=registry --timeout=180s
job_created=true
kubectl create -f - <<<"$job_document"

for attempt in {1..330}; do
  result=$(kubectl get job "$job" -o json)
  state=$(jq -r '
    if any(.status.conditions[]?; .type == "Complete" and .status == "True") then "complete"
    elif any(.status.conditions[]?; .type == "Failed" and .status == "True") then "failed"
    else "running" end
  ' <<<"$result")
  case "$state" in
    complete) exit 0 ;;
    failed)
      printf 'NICo registry garbage collection failed\n  job: container-registry/%s\n' "$job" >&2
      exit 1
      ;;
  esac
  sleep 2
done
printf 'NICo registry garbage collection timed out\n  job: container-registry/%s\n' "$job" >&2
exit 1
