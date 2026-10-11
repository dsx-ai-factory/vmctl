#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# A subshell keeps timing state and the EXIT trap local to this stage.
nico_timed_stage() (
  set -e
  stage=$1
  shift
  started=$(date +%s)
  printf 'TIMING time=%s stage=%s event=start\n' "$(date -u +%FT%TZ)" "$stage"
  trap 'status=$?; trap - EXIT; printf "TIMING time=%s stage=%s event=finish elapsed_seconds=%s exit=%s\n" "$(date -u +%FT%TZ)" "$stage" "$(( $(date +%s) - started ))" "$status"; exit "$status"' EXIT
  "$@"
)

# Observe both DPUs concurrently, including while the provisioning script is
# waiting for chart rollouts. Condition timestamps retain earlier milestones.
# run.sh already backgrounds this function. Do not introduce another subshell:
# its cleanup must signal and wait for the actual observer, not a wrapper PID.
nico_watch_onboarding() {
  trap 'exit 0' INT TERM
  previous=
  started=$(date +%s)
  while :; do
    if snapshot=$(timeout --kill-after=1s 30s "$example_dir/guest-kubectl.sh" \
        --request-timeout=20s get dpus -n "${NICO_LOCAL_DPF_NAMESPACE:-dpf-operator-system}" -o json |
      jq -er '.items | sort_by(.metadata.name) | map(
        "dpu=\(.metadata.name) phase=\(.status.phase // "Unknown")" +
        ([.status.conditions[]? | select(.status == "True") |
          select(.type == "Initialized" or .type == "BFBPrepared" or
            .type == "OSInstalled" or .type == "DPUClusterReady" or .type == "Ready") |
          " \(.type)=\(.lastTransitionTime)"] | join(""))) | join("\n")'); then
      if [ "$snapshot" != "$previous" ]; then
        printf 'ONBOARD time=%s elapsed_seconds=%s\n%s\n' \
          "$(date -u +%FT%TZ)" "$(( $(date +%s) - started ))" "$snapshot"
        previous=$snapshot
      fi
    else
      echo 'warning: onboarding progress snapshot unavailable; observer will retry' >&2
    fi
    sleep 30
  done
}
