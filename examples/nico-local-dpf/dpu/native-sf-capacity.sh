#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -eu
inventory=$(devlink -j dev show)
parent=$(printf '%s' "$inventory" | jq -er '
  [.dev | keys[] | select(startswith("pci/"))] |
  if length == 1 then .[0] else error("expected one native mlx5 PCI parent") end')
inventory=$(devlink -j resource show "$parent")
printf '%s' "$inventory" | jq -er '
  [.resources[][] | select(.name == "max_local_SFs") | .size] |
  if length == 1 and (.[0] | type == "number" and . > 0) then .[0]
  else error("expected one positive native SF capacity") end'
