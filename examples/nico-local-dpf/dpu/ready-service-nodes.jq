# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# --arg image: exact image suffix selected by the example's service registry.
[.items[] |
  select(.metadata.deletionTimestamp == null) |
  select(any(.spec.containers[]?; .image | endswith($image))) |
  select(.status.phase == "Running") |
  select(any(.status.conditions[]?; .type == "Ready" and .status == "True")) |
  .status.containerStatuses as $statuses |
  select(all(.spec.containers[]; .name as $name |
    any($statuses[]?; .name == $name and .ready == true))) |
  .spec.nodeName | select(. != null and . != "")
] | unique | length == $count
