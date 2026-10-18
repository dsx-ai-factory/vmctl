# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Slurped inputs: DPF DPUs, tenant Nodes, tenant DaemonSets, DPUDevices.
# Expected serials come from the rendered topology, not workload counts.
def all_current:
  length > 0 and
  all(.[]; .metadata.deletionTimestamp == null);
.[0].items as $dpus | .[1].items as $nodes | .[3].items as $devices |

[.[2].items[] | select(.metadata.deletionTimestamp == null) |
  select(any(.spec.template.spec.containers[]?; .image == $image))] as $ovs |
($expected | length > 0 and all(.[];
  . as $serial |
  [$devices[] | select(.metadata.deletionTimestamp == null and .spec.serialNumber == $serial)] as $matches |
  ($matches | length == 1) and
  ([$dpus[] | select(.spec.dpuDeviceName == $matches[0].metadata.name)] as $allocated |
    ($allocated | length == 1) and
    any($nodes[]; .metadata.name == $allocated[0].metadata.name)))) and
($dpus | all_current and all(.[];
  .status.phase == "Ready" and .status.observedGeneration == .metadata.generation and
  any(.status.operationalConditions[]?; .type == "OperationalReady" and .status == "True") and
  any(.status.operationalConditions[]?; .type == "NodeProblemsReady" and .status == "True") and
  all(.status.operationalConditions[]?; .status == "True"))) and
($nodes | all_current and all(.[];
  (.status.nodeInfo.bootID // "" | length) > 0 and
  any(.status.conditions[]?; .type == "Ready" and .status == "True"))) and
($ovs | length > 0 and all(.[];
  .status.observedGeneration == .metadata.generation and
  .status.desiredNumberScheduled > 0 and
  .status.updatedNumberScheduled == .status.desiredNumberScheduled and
  .status.numberReady == .status.desiredNumberScheduled and
  .status.numberAvailable == .status.desiredNumberScheduled and
  (.status.numberUnavailable // 0) == 0 and (.status.numberMisscheduled // 0) == 0))
