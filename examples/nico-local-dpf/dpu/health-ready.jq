# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Slurped inputs: DPF DPUs, tenant Nodes, tenant DaemonSets.
def all_current:
  length == $count and ([.[].metadata.name] | unique | length) == $count and
  all(.[]; .metadata.deletionTimestamp == null);
.[0].items as $dpus | .[1].items as $nodes |
[.[2].items[] | select(.metadata.deletionTimestamp == null) |
  select(any(.spec.template.spec.containers[]?; .image == $image))] as $ovs |
($dpus | all_current and all(.[];
  .status.phase == "Ready" and .status.observedGeneration == .metadata.generation and
  any(.status.operationalConditions[]?; .type == "OperationalReady" and .status == "True") and
  any(.status.operationalConditions[]?; .type == "NodeProblemsReady" and .status == "True") and
  all(.status.operationalConditions[]?; .status == "True"))) and
($nodes | all_current and all(.[];
  (.status.nodeInfo.bootID // "" | length) > 0 and
  any(.status.conditions[]?; .type == "Ready" and .status == "True"))) and
($ovs | length == 1 and all(.[];
  .status.observedGeneration == .metadata.generation and
  .status.desiredNumberScheduled == $count and .status.updatedNumberScheduled == $count and
  .status.numberReady == $count and .status.numberAvailable == $count and
  (.status.numberUnavailable // 0) == 0 and (.status.numberMisscheduled // 0) == 0))
